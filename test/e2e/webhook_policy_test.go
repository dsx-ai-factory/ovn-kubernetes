// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/cel-go/cel"
	"github.com/google/cel-go/common/types"

	admissionv1 "k8s.io/api/admissionregistration/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/yaml"
)

// A DPU must reach the serial check even when a Node update changes no
// annotations or the target Pod qualifies for the bootstrap exemption.
// Render the chart so Helm quoting and the two routes are tested together.
func TestDPUWebhookRouting(t *testing.T) {
	helm, err := exec.LookPath("helm")
	if err != nil {
		t.Skip("helm is required to render webhook routes")
	}
	const group = `ovn:DPUs, "rack $(HOSTNAME)"`
	quoted, err := json.Marshal(group)
	if err != nil {
		t.Fatalf("encode DPU workload group as JSON: %v", err)
	}
	args := []string{"template", "test", "../../charts/ovn-kubernetes",
		"--set", "tags.ovnkube-identity=true,tags.ovnkube-node-dpu-host=true,global.enableOvnKubeIdentity=true",
		"--set", "global.image.repository=example.test/ovn,global.image.tag=test,global.corednsClusterIP=10.96.0.10,k8sAPIServer=https://example.test:6443,podNetwork=10.128.0.0/14/23",
		"--show-only", "charts/ovnkube-identity/templates/webhook.yaml",
	}
	for _, group := range []string{
		"system:nodes",
		"system:ovn-nodes",
		"system:ovn-node-dpu-hosts",
		"system:authenticated",
		"system:serviceaccounts",
	} {
		t.Run(group, func(t *testing.T) {
			output, err := exec.Command(helm, append(args, "--set-string", "global.dpuWorkloadGroup="+group)...).CombinedOutput()
			if err == nil {
				t.Fatalf("Helm accepted reserved DPU workload group %q", group)
			}
			if !bytes.Contains(output, []byte("dpuWorkloadGroup")) {
				t.Fatalf("expected a validation error for global.dpuWorkloadGroup, got %v: %s", err, output)
			}
		})
	}
	cmd := exec.Command(helm, append(args, "--set-json", "global.dpuWorkloadGroup="+string(quoted))...)
	cmd.Stderr = os.Stderr
	rendered, err := cmd.Output()
	if err != nil {
		t.Fatalf("render DPU webhook configuration with Helm: %v", err)
	}
	env, err := cel.NewEnv(cel.Variable("request", cel.DynType))
	if err != nil {
		t.Fatalf("create CEL environment for webhook match conditions: %v", err)
	}
	decoder := yaml.NewYAMLOrJSONDecoder(bytes.NewReader(rendered), 4096)
	type dpuRule struct {
		group, version string
		resources      []string
		operations     []admissionv1.OperationType
	}
	createUpdate := []admissionv1.OperationType{admissionv1.Create, admissionv1.Update}
	expected := map[string]dpuRule{
		"lease":       {"coordination.k8s.io", "v1", []string{"leases"}, createUpdate},
		"node":        {"", "v1", []string{"nodes", "nodes/status"}, createUpdate},
		"pod":         {"", "v1", []string{"pods", "pods/status"}, createUpdate},
		"uplinkstate": {"k8s.ovn.org", "v1alpha1", []string{"uplinkstates"}, []admissionv1.OperationType{admissionv1.Create, admissionv1.Update, admissionv1.Delete}},
	}
	for {
		var config admissionv1.ValidatingWebhookConfiguration
		if err := decoder.Decode(&config); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("decode rendered webhook YAML: %v", err)
		}
		resource := strings.TrimPrefix(config.Name, "ovn-kubernetes-admission-webhook-")
		want, ok := expected[resource]
		if !ok {
			continue
		}
		delete(expected, resource)
		wantHooks := 2
		if resource == "lease" {
			wantHooks = 1 // The API server checks DPU-host Leases in-process.
		}
		if len(config.Webhooks) != wantHooks {
			t.Fatalf("%s: expected %d webhooks", resource, wantHooks)
		}
		for i, hook := range config.Webhooks {
			bound := resource == "lease" || i == 1
			if bound && (hook.ClientConfig.URL == nil || *hook.ClientConfig.URL != "https://localhost:9443/dpu/"+resource ||
				hook.FailurePolicy == nil || *hook.FailurePolicy != admissionv1.Fail || len(hook.MatchConditions) != 1) {
				t.Fatalf("%s: expected a fail-closed DPU route", hook.Name)
			}
			if bound {
				if len(hook.Rules) != 1 {
					t.Fatalf("%s: expected one DPU rule, got %v", hook.Name, hook.Rules)
				}
				rule := hook.Rules[0]
				if !sets.New(rule.APIGroups...).Equal(sets.New(want.group)) ||
					!sets.New(rule.APIVersions...).Equal(sets.New(want.version)) ||
					!sets.New(rule.Resources...).Equal(sets.New(want.resources...)) ||
					!sets.New(rule.Operations...).Equal(sets.New(want.operations...)) {
					t.Fatalf("%s: got rule %+v, want %+v", hook.Name, rule, want)
				}
			}
			if len(hook.MatchConditions) == 0 {
				t.Fatalf("%s: missing group condition", hook.Name)
			}
			ast, issues := env.Compile(hook.MatchConditions[0].Expression)
			if issues.Err() != nil {
				t.Fatalf("compile CEL match condition for %s: %v", hook.Name, issues.Err())
			}
			program, err := env.Program(ast)
			if err != nil {
				t.Fatalf("build CEL match program for %s: %v", hook.Name, err)
			}
			for _, candidate := range []string{group, "ovn:DPUs", group + " "} {
				request := map[string]any{"namespace": "ovn-kubernetes", "userInfo": map[string]any{"groups": []string{"system:authenticated", candidate}}}
				result, _, err := program.Eval(map[string]any{"request": request})
				if err != nil || result != types.Bool((candidate == group) == bound) {
					t.Fatalf("%s: group %q matched %v: %v", hook.Name, candidate, result, err)
				}
				if resource == "lease" {
					request["namespace"] = "kube-node-lease"
					result, _, err = program.Eval(map[string]any{"request": request})
					if err != nil || result != types.False {
						t.Fatalf("%s: matched outside the OVN namespace: %v, %v", hook.Name, result, err)
					}
				}
			}
		}
	}
	if len(expected) != 0 {
		t.Fatalf("missing webhook configurations: %v", expected)
	}
}

// Exercise the deployed exclusion as well as the validator: only identity pods,
// recognized by their service account, skip admission, and never for
// ovnkube-node callers or when protected metadata is involved.
func TestPodWebhookSelfExclusion(t *testing.T) {
	template, err := os.ReadFile(filepath.Join("..", "..", "charts", "ovn-kubernetes", "charts", "ovnkube-identity", "templates", "webhook.yaml"))
	if err != nil {
		t.Fatalf("read Helm template for pod webhook match condition: %v", err)
	}
	_, podWebhook, found := strings.Cut(string(template), "name: ovn-kubernetes-admission-webhook-pod\n")
	if !found {
		t.Fatal("missing pod webhook")
	}
	_, expression, found := strings.Cut(podWebhook, "expression: >-")
	if !found {
		t.Fatal("missing match condition")
	}
	expression, _, _ = strings.Cut(expression, "\n    rules:")
	env, err := cel.NewEnv(cel.Variable("object", cel.DynType), cel.Variable("oldObject", cel.DynType), cel.Variable("request", cel.DynType))
	if err != nil {
		t.Fatalf("create CEL environment for pod webhook match condition: %v", err)
	}
	expression = strings.ReplaceAll(expression, "{{ .Values.global.namespace }}", "ovn-kubernetes")
	ast, issues := env.Compile(strings.TrimSpace(expression))
	if issues.Err() != nil {
		t.Fatalf("compile pod webhook match condition: %v", issues.Err())
	}
	program, err := env.Program(ast)
	if err != nil {
		t.Fatalf("create CEL program for pod webhook match condition: %v", err)
	}
	pod := func(serviceAccount string, labels, annotations map[string]string) map[string]any {
		metadata := map[string]any{}
		if labels != nil {
			metadata["labels"] = labels
		}
		if annotations != nil {
			metadata["annotations"] = annotations
		}
		spec := map[string]any{}
		if serviceAccount != "" {
			spec["serviceAccountName"] = serviceAccount
		}
		return map[string]any{"metadata": metadata, "spec": spec}
	}
	const (
		self     = "ovn-identity"
		kubelet  = "system:node:node1"
		ovnkNode = "system:ovn-node:node1"
	)
	evaluateAs := func(t *testing.T, username string, current, old any, invoke bool) {
		t.Helper()
		request := map[string]any{"namespace": "ovn-kubernetes", "userInfo": map[string]any{"username": username}}
		result, _, err := program.Eval(map[string]any{"request": request, "object": current, "oldObject": old})
		if err != nil {
			t.Fatalf("evaluate pod webhook match condition: %v", err)
		}
		if result != types.Bool(invoke) {
			t.Fatalf("invoke = %v, want %v", result, invoke)
		}
	}
	evaluate := func(t *testing.T, current, old any, invoke bool) {
		t.Helper()
		evaluateAs(t, kubelet, current, old, invoke)
	}
	t.Run("bootstrap self pod", func(t *testing.T) { evaluate(t, pod(self, nil, nil), nil, false) })
	t.Run("ordinary pod", func(t *testing.T) { evaluate(t, pod("", nil, nil), nil, true) })
	t.Run("spoofed self pod label", func(t *testing.T) {
		evaluate(t, pod("other", map[string]string{"name": self}, nil), nil, true)
	})
	t.Run("ovnkube-node caller on self pod", func(t *testing.T) {
		evaluateAs(t, ovnkNode, pod(self, nil, nil), pod(self, nil, nil), true)
	})
	t.Run("DPU-host caller on self pod", func(t *testing.T) {
		// The bootstrap exemption lets the identity Pod recover when the webhook
		// is down. A DPU-host certificate still needs admission to enforce which
		// Pod fields the host may change, even on the webhook's own Pod.
		evaluateAs(t, "system:ovn-node-dpu-host:node1", pod(self, nil, nil), pod(self, nil, nil), true)
	})
	for _, key := range []string{"k8s.ovn.org/pod-networks", "k8s.ovn.org/dpu.connection-details", "k8s.ovn.org/dpu.connection-status"} {
		t.Run(key, func(t *testing.T) {
			annotated := pod(self, nil, map[string]string{key: ""})
			evaluate(t, annotated, nil, true)
			evaluate(t, annotated, annotated, true)
			evaluate(t, pod(self, nil, nil), annotated, true)
		})
	}
}

// TestDefaultNetworkAnnotationPolicy checks that missing annotation maps do not
// reject unrelated updates while the selected default network stays immutable.
func TestDefaultNetworkAnnotationPolicy(t *testing.T) {
	template, err := os.ReadFile(filepath.Join("..", "..", "charts", "ovn-kubernetes", "charts", "ovnkube-control-plane", "templates", "rbac-ovnkube-cluster-manager.yaml"))
	if err != nil {
		t.Fatalf("read Helm template for default-network annotation policy: %v", err)
	}
	_, policy, found := strings.Cut(string(template), "name: default-network-annotation\n")
	if !found {
		t.Fatal("missing default-network annotation policy")
	}
	_, expression, found := strings.Cut(policy, "- expression: >\n")
	if !found {
		t.Fatal("missing validation expression")
	}
	expression, _, _ = strings.Cut(expression, "\n      message:")
	env, err := cel.NewEnv(cel.Variable("object", cel.DynType), cel.Variable("oldObject", cel.DynType))
	if err != nil {
		t.Fatalf("create CEL environment for default-network annotation policy: %v", err)
	}
	ast, issues := env.Compile(strings.TrimSpace(expression))
	if issues.Err() != nil {
		t.Fatalf("compile default-network annotation policy: %v", issues.Err())
	}
	program, err := env.Program(ast)
	if err != nil {
		t.Fatalf("create CEL program for default-network annotation policy: %v", err)
	}
	pod := func(annotations map[string]string) map[string]any {
		metadata := map[string]any{}
		if annotations != nil {
			metadata["annotations"] = annotations
		}
		return map[string]any{"metadata": metadata}
	}
	const key = "v1.multus-cni.io/default-network"
	for _, tc := range []struct {
		name     string
		old, new map[string]string
		allowed  bool
	}{
		{name: "both maps absent", allowed: true},
		{name: "empty maps", old: map[string]string{}, new: map[string]string{}, allowed: true},
		{name: "add unrelated annotation", new: map[string]string{"example.com/note": "value"}, allowed: true},
		{name: "remove unrelated annotation", old: map[string]string{"example.com/note": "value"}, allowed: true},
		{name: "retain network", old: map[string]string{key: "blue"}, new: map[string]string{key: "blue", "example.com/note": "value"}, allowed: true},
		{name: "add network", new: map[string]string{key: "blue"}},
		{name: "add empty network", new: map[string]string{key: ""}},
		{name: "change network", old: map[string]string{key: "blue"}, new: map[string]string{key: "red"}},
		{name: "remove network", old: map[string]string{key: "blue"}, new: map[string]string{"example.com/note": "value"}},
		{name: "remove entire map", old: map[string]string{key: "blue"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			result, _, err := program.Eval(map[string]any{"object": pod(tc.new), "oldObject": pod(tc.old)})
			if err != nil {
				t.Fatalf("evaluate default-network annotation policy: %v", err)
			}
			if result != types.Bool(tc.allowed) {
				t.Fatalf("allowed = %v, want %v", result, tc.allowed)
			}
		})
	}
}
