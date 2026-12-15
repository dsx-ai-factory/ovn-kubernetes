// SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/config"
	ovntest "github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/testing"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/util"
)

func TestReadinessOVSDaemonTargets(t *testing.T) {
	defaultOVSDir := t.TempDir()
	customOVSDir := t.TempDir()
	customOVNDir := t.TempDir()
	for _, dir := range []string{defaultOVSDir, customOVSDir} {
		writeReadinessPID(t, dir, "ovsdb-server", "12345")
		writeReadinessPID(t, dir, "ovs-vswitchd", "23456")
	}
	writeReadinessPID(t, customOVNDir, "ovn-controller", "34567")

	originalOVSRunDir := config.OvsPaths.RunDir
	config.OvsPaths.RunDir = defaultOVSDir
	t.Cleanup(func() { config.OvsPaths.RunDir = originalOVSRunDir })

	tests := []struct {
		name             string
		target           string
		cfg              readinessConfig
		controllerTarget string
		ovsdbTarget      string
		vswitchdTarget   string
	}{
		{
			name:             "controller defaults use host OVS sockets",
			target:           "ovn-controller",
			controllerTarget: "ovn-controller",
			ovsdbTarget:      filepath.Join(defaultOVSDir, "ovsdb-server.12345.ctl"),
			vswitchdTarget:   filepath.Join(defaultOVSDir, "ovs-vswitchd.23456.ctl"),
		},
		{
			name:             "OVN override preserves host OVS sockets",
			target:           "ovn-controller",
			cfg:              readinessConfig{ovnRunDir: customOVNDir},
			controllerTarget: filepath.Join(customOVNDir, "ovn-controller.34567.ctl"),
			ovsdbTarget:      filepath.Join(defaultOVSDir, "ovsdb-server.12345.ctl"),
			vswitchdTarget:   filepath.Join(defaultOVSDir, "ovs-vswitchd.23456.ctl"),
		},
		{
			name:             "OVS override preserves controller default",
			target:           "ovn-controller",
			cfg:              readinessConfig{ovsRunDir: customOVSDir},
			controllerTarget: "ovn-controller",
			ovsdbTarget:      filepath.Join(customOVSDir, "ovsdb-server.12345.ctl"),
			vswitchdTarget:   filepath.Join(customOVSDir, "ovs-vswitchd.23456.ctl"),
		},
		{
			name:             "independent OVN and OVS overrides",
			target:           "ovn-controller",
			cfg:              readinessConfig{ovnRunDir: customOVNDir, ovsRunDir: customOVSDir},
			controllerTarget: filepath.Join(customOVNDir, "ovn-controller.34567.ctl"),
			ovsdbTarget:      filepath.Join(customOVSDir, "ovsdb-server.12345.ctl"),
			vswitchdTarget:   filepath.Join(customOVSDir, "ovs-vswitchd.23456.ctl"),
		},
		{
			name:           "standalone OVS defaults use daemon names",
			target:         "ovs-daemons",
			ovsdbTarget:    "ovsdb-server",
			vswitchdTarget: "ovs-vswitchd",
		},
		{
			name:           "OVN override does not affect standalone OVS",
			target:         "ovs-daemons",
			cfg:            readinessConfig{ovnRunDir: customOVNDir},
			ovsdbTarget:    "ovsdb-server",
			vswitchdTarget: "ovs-vswitchd",
		},
		{
			name:           "standalone OVS override uses sockets",
			target:         "ovs-daemons",
			cfg:            readinessConfig{ovsRunDir: customOVSDir},
			ovsdbTarget:    filepath.Join(customOVSDir, "ovsdb-server.12345.ctl"),
			vswitchdTarget: filepath.Join(customOVSDir, "ovs-vswitchd.23456.ctl"),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			exec := setupReadinessExec(t)
			if tt.target == "ovn-controller" {
				exec.AddFakeCmd(&ovntest.ExpectedCmd{
					Cmd:    fmt.Sprintf("ovs-appctl --timeout=5 -t %s connection-status", tt.controllerTarget),
					Output: "connected",
				})
				exec.AddFakeCmd(&ovntest.ExpectedCmd{
					Cmd:    fmt.Sprintf("ovs-appctl --timeout=5 -t %s coverage/read-counter lflow_run", tt.controllerTarget),
					Output: "1",
				})
			}
			exec.AddFakeCmdsNoOutputNoError([]string{
				fmt.Sprintf("ovs-appctl --timeout=5 -t %s ovsdb-server/list-dbs", tt.ovsdbTarget),
				fmt.Sprintf("ovs-appctl --timeout=5 -t %s ofproto/list", tt.vswitchdTarget),
			})
			if err := callbacks[tt.target](tt.target, tt.cfg); err != nil {
				t.Fatalf("readiness failed: %v", err)
			}
			if !exec.CalledMatchesExpected() {
				t.Fatal(exec.ErrorDesc())
			}
		})
	}
}

func setupReadinessExec(t *testing.T) *ovntest.FakeExec {
	t.Helper()
	util.ResetRunner()
	t.Cleanup(util.ResetRunner)
	exec := ovntest.NewFakeExec()
	if err := util.SetExec(exec); err != nil {
		t.Fatalf("failed to initialize exec: %v", err)
	}
	return exec
}

func writeReadinessPID(t *testing.T, runDir, daemon, pid string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(runDir, daemon+".pid"), []byte(pid+"\n"), 0o644); err != nil {
		t.Fatalf("failed to write %s pid file: %v", daemon, err)
	}
}

func TestReadinessControlSocketForPID(t *testing.T) {
	runDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(runDir, "ovn-controller.pid"), []byte("12345\n"), 0o644); err != nil {
		t.Fatalf("failed to write pid file: %v", err)
	}

	target, err := controlSocketForPID(runDir, "ovn-controller")
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	expected := filepath.Join(runDir, "ovn-controller.12345.ctl")
	if target != expected {
		t.Fatalf("expected target %q, got %q", expected, target)
	}
}

func TestReadinessControlSocketForPIDInvalidPID(t *testing.T) {
	runDir := t.TempDir()
	for _, pid := range []string{"", "0", "0123", "+123", "-123", "12a", "12\n34", "../../other"} {
		writeReadinessPID(t, runDir, "ovn-northd", pid)
		if target, err := controlSocketForPID(runDir, "ovn-northd"); err == nil || target != "" {
			t.Errorf("pid %q: got target %q and error %v, want an empty target and an error", pid, target, err)
		}
	}
}

func TestReadinessStaticSocketPaths(t *testing.T) {
	runDir := filepath.Join(string(filepath.Separator), "var", "run", "ovn", "stack-a")

	if target := controlSocket(runDir, "ovnnb_db.ctl"); target != filepath.Join(runDir, "ovnnb_db.ctl") {
		t.Fatalf("unexpected control socket path %q", target)
	}

	expectedDB := "unix:" + filepath.Join(runDir, "ovnnb_db.sock")
	if db := databaseSocketURL(runDir, "ovnnb_db.sock"); db != expectedDB {
		t.Fatalf("expected database URL %q, got %q", expectedDB, db)
	}
}

func TestCheckCNIReadinessMissingConfig(t *testing.T) {
	for _, mode := range []string{types.NodeModeFull, types.NodeModeDPUHost} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("OVNKUBE_NODE_MODE", mode)

			err := checkCNIReadiness(filepath.Join(dir, "missing.conf"), dir)
			require.ErrorIs(t, err, fs.ErrNotExist, "missing CNI config should prevent readiness")
			require.ErrorContains(t, err, "reading CNI configuration", "the error should identify the missing config")
		})
	}
}

func TestCheckCNIReadinessMissingPlugin(t *testing.T) {
	dir := t.TempDir()
	confFile := filepath.Join(dir, "cni.conf")
	t.Setenv("OVNKUBE_NODE_MODE", types.NodeModeDPUHost)

	require.NoError(t, os.WriteFile(confFile, []byte("{}"), 0o600), "failed to write CNI config")
	err := checkCNIReadiness(confFile, dir)
	require.ErrorContains(t, err, "CNI STATUS failed", "a config file alone must not make a DPU host ready")
	require.ErrorContains(t, err, "no such file or directory", "the error should identify the missing plugin")
}

func TestCheckCNIReadinessStatus(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mode       string
		response   string
		wantErrMsg string
	}{
		{name: "ready"},
		{name: "explicit full mode", mode: types.NodeModeFull},
		{name: "DPU host ready", mode: types.NodeModeDPUHost},
		{
			name:     "server not ready",
			response: "printf '%s' '{\"code\":50,\"msg\":\"DPU is not ready\"}'; exit 1",
		},
		{
			name:     "DPU host server not ready",
			mode:     types.NodeModeDPUHost,
			response: "printf '%s' '{\"code\":50,\"msg\":\"DPU is not ready\"}'; exit 1",
		},
		{
			name:       "plugin error",
			response:   "printf '%s' '{\"code\":999,\"msg\":\"CNI unavailable\"}'; exit 1",
			wantErrMsg: "CNI unavailable",
		},
		{
			name:       "DPU host connection refused",
			mode:       types.NodeModeDPUHost,
			response:   "printf '%s' '{\"code\":999,\"msg\":\"failed to send CNI request: connection refused\"}'; exit 1",
			wantErrMsg: "connection refused",
		},
		{
			name:       "invalid configuration",
			response:   "printf '%s' '{\"code\":6,\"msg\":\"error parsing configuration\"}'; exit 1",
			wantErrMsg: "error parsing configuration",
		},
		{
			name:       "DPU host timeout",
			mode:       types.NodeModeDPUHost,
			response:   "exec sleep 30",
			wantErrMsg: "CNI STATUS timed out",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OVNKUBE_NODE_MODE", tc.mode)
			dir := t.TempDir()
			confFile := filepath.Join(dir, "cni.conf")
			const conf = `{"cniVersion":"1.1.0","name":"ovn-kubernetes","type":"ovn-k8s-cni-overlay"}`
			require.NoError(t, os.WriteFile(confFile, []byte(conf), 0o600), "failed to write CNI config")

			request := filepath.Join(dir, "request")
			t.Setenv("CNI_COMMAND", "ADD")
			t.Setenv("OVN_TEST_CNI_REQUEST", request)

			plugin := `#!/bin/sh
set -eu
{ printf '%s\n' "$CNI_COMMAND" "$CNI_PATH"; cat; } > "$OVN_TEST_CNI_REQUEST"
` + tc.response + "\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "ovn-k8s-cni-overlay"), []byte(plugin), 0o700), "failed to write fake CNI plugin")

			err := checkCNIReadiness(confFile, dir)
			if tc.wantErrMsg == "" {
				require.NoError(t, err, "a responding CNI plugin should be ready")
			} else {
				require.ErrorContains(t, err, tc.wantErrMsg, "a CNI failure should prevent readiness")
			}

			got, err := os.ReadFile(request)
			require.NoError(t, err, "failed to read recorded CNI request")
			require.Equal(t, "STATUS\n"+dir+"\n"+conf, string(got), "the probe should send STATUS with the CNI config")
		})
	}
}
