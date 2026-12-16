# OVN-Kubernetes Node Identity

## Introduction

The OVN-Kubernetes node identity feature introduces a per-node client certificate for ovnkube-node pods,
together with a [validating admission webhook](https://kubernetes.io/docs/reference/access-authn-authz/admission-controllers/#validatingadmissionwebhook), 
enabling granular permission enforcement specific to ovn-kubernetes.
Previously, all `ovnkube-node` pods shared a common service account, 
with their API permissions managed only through Kubernetes [RBAC](https://kubernetes.io/docs/reference/access-authn-authz/rbac/) rules.\
The goal of this feature is to limit `ovnkube-node` permissions to the minimum required for networking management on a specific Kubernetes node.
We will mimic the [approach used by kubelet](https://kubernetes.io/docs/reference/access-authn-authz/kubelet-tls-bootstrapping/) in which every node has a unique identity, 
and its API write requests are verified using a [NodeRestriction](https://github.com/kubernetes/kubernetes/blob/9e0569f2ed3934060fabe51be4e15232bbea3877/plugin/pkg/admission/noderestriction/admission.go) validating admission webhook.

Always check the dependencies on the [Requirements page](../requirements.md)

## Per-node client certificates

This process mimics the [bootstrap initialization](https://kubernetes.io/docs/reference/access-authn-authz/kubelet-tls-bootstrapping/#bootstrap-initialization) in kubelet.
When the `ovnkube-node` starts for the first time, it uses the host's `kubeconfig` to create a [CertificateSigningRequest](https://kubernetes.io/docs/reference/access-authn-authz/certificate-signing-requests/)
for its node. Full-mode agents request `system:ovn-node:<nodeName>` in the
`system:ovn-nodes` group. DPU-host agents request `system:ovn-node-dpu-host:<nodeName>`
in `system:ovn-node-dpu-hosts`.
This request is then signed by the [kubernetes.io/kube-apiserver-client](https://kubernetes.io/docs/reference/access-authn-authz/certificate-signing-requests/#kubernetes-signers) signer.

For the certificate to be signed, it must first be approved.
The newly introduced `OVNKubeCSRController` component approves or denies `CertificateSigningRequests` created for users with the `system:ovn-node` prefix.
The `OVNKubeCSRController` performs several checks to validate the requested certificate, including:
- Ensuring that the node name extracted from the request matches the node name of the user that sent it.
- Verifying that the requested organization matches the certificate prefix.
- Checking that the certificate expiration does not exceed the maximum allowed duration.

Once the certificate is approved and signed, `ovnkube-node` uses it to communicate with the API server and request a new certificate upon expiration.
The kubelet credential is trusted to bootstrap either mode for its own node.
The approver verifies the node name but has no independent record of the node's
mode. An issued agent certificate can renew only its own identity. A node
changing mode uses the kubelet credential again. The DPU-host group is bound
to the host ClusterRole and health-lease Role. Full-mode bindings use the
`system:ovn-nodes` group, for example:
```yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
    name: ovnkube-node
roleRef:
    name: ovnkube-node
    kind: ClusterRole
    apiGroup: rbac.authorization.k8s.io
subjects:
    - kind: Group
      name: system:ovn-nodes
      apiGroup: rbac.authorization.k8s.io
```
The rules do not include Secrets. In the namespace where OVN-Kubernetes runs, node
credentials can read ConfigMaps but cannot get, list or watch Secrets, so a compromised
node cannot read the `ovnkube-identity` webhook private key or an image pull secret. The
same holds for the extra groups that the Helm chart binds to the node Roles through
`global.ovnNodeExtraGroups`.

Note: By default, the generated certificates have a brief lifetime set (10min).
This is intentional as it helps ensure that the certificate rotation works seamlessly, but it might be adjusted in production environments.

## DPU serial binding

The DPU-host certificate identifies the Kubernetes host. The host Node's
`k8s.ovn.org/dpu-serial` annotation records the attached DPU's hardware
serial as one or more lowercase ASCII letters or digits. Only
`system:ovn-node-dpu-host:<node>` may add, replace, or remove the serial on
that existing Node. A Node must be registered without the annotation. The
control-plane admission policy enforces these rules on `nodes` and
`nodes/status` even when node identity is disabled, as it is by default in
the split DPU Helm values.

If Helm manages `ovnkube-identity`, set `tags.ovnkube-identity: true` on
the host cluster to deploy it.
To publish the binding, enable `global.enableOvnKubeIdentity` and
`ovnkube-node-dpu-host.publishDPUSerial`. At startup, the host agent reads
the serial from the gateway interface's PCI Vital Product Data (VPD). For a
virtual function, it reads the parent physical function's VPD. The agent
patches its Node through `nodes/status` only when the binding needs to change.
Startup errors before hardware serial discovery leave the binding in place.
If the agent cannot read the serial from the selected gateway device, it
attempts to clear the binding. If publishing the discovered serial fails,
the agent re-reads the Node and attempts to clear any serial that differs
from the one it discovered. It reports the original error in either case.

If the Node object is recreated while the agent is running, restart the agent
to republish the binding.

### Replacing or reusing a DPU

**Before reusing DPU A on another host in the same cluster, verify that
Host A's Node no longer names DPU A in `k8s.ovn.org/dpu-serial`.** The
annotation persists while Host A is powered off. As long as it names DPU A,
admission can still authorize DPU A's workload to write to Host A's resources.

1. Shut down Host A, remove DPU A, and keep DPU A offline.
2. If Host A receives a replacement, start Host A so its agent can publish
   the new serial. If Host A stays offline and you keep its Node without a
   replacement, remove the stale serial from the host cluster. For a Node
   named `host-a`, the following command requires permission to read the Node
   and to impersonate the DPU-host user and group shown. With
   `global.enableOvnKubeIdentity` enabled, the chart grants that group
   permission to patch `nodes/status`.

   ```sh
   kubectl get node host-a -o json | kubectl patch -f - --subresource=status \
     --as=system:ovn-node-dpu-host:host-a --as-group=system:ovn-node-dpu-hosts \
     --type=merge -p '{"metadata":{"annotations":{"k8s.ovn.org/dpu-serial":null}}}'
   ```

3. Read Host A's Node from the Kubernetes API. For example, for a Node named
   `host-a`, run the following command.

   ```sh
   kubectl get node host-a -o 'custom-columns=NODE:.metadata.name,SERIAL:.metadata.annotations.k8s\.ovn\.org/dpu-serial'
   ```

   Verify that the command succeeds and shows either `<none>` or the
   replacement card's serial before installing DPU A elsewhere. Before
   returning Host A to service with a replacement, verify that the displayed
   serial matches that card.

### Authenticating the DPU workload

Set `global.dpuWorkloadGroup` on the host cluster to one exact Kubernetes
group, for example `ovn:dpu`. This selects the group as the subject of the
remote DPU's RBAC bindings and sets the identity webhook's
`--extra-allowed-dpu-group`. Each member must authenticate with exactly one
`k8s.ovn.org/dpu-serial` value in `userInfo.extra`. Use a group dedicated to
this workload. Helm rejects `system:nodes`, `system:ovn-nodes`,
`system:ovn-node-dpu-hosts`, `system:authenticated`, and `system:serviceaccounts`.
These groups would route writes from kubelets, full-mode OVN node agents,
DPU-host agents, or service accounts to the DPU webhook.
`global.ovnNodeExtraGroups` grants separate node-role permissions.

Helm installs the matching RBAC bindings, webhook rules, and UplinkState
admission policy. If you deploy `ovnkube-identity` without Helm, include those
resources in your manifests when enabling `--extra-allowed-dpu-group`.
The chart routes group requests to `/dpu/node`, `/dpu/pod`, `/dpu/uplinkstate` and `/dpu/lease` with
`failurePolicy: Fail`, including status-only writes to identity Pods.

The host API server must derive the group and serial from credentials issued
to the OVN workload on that physical DPU. For example, the following JWT
authenticator accepts an attested subject of the form
`spiffe://example.test/dpu/<serial>/ovnkube-node`. Substitute the issuer,
audience and workload path used by your deployment. The issuer must bind each
serial to the corresponding DPU.

```yaml
apiVersion: apiserver.config.k8s.io/v1
kind: AuthenticationConfiguration
jwt:
  - issuer:
      url: https://issuer.example.test
      audiences: ["ovn-host-api"]
    claimValidationRules:
      - expression: "claims.sub.matches('^spiffe://example[.]test/dpu/[a-zA-Z0-9]+/ovnkube-node$')"
        message: "expected an OVN DPU workload subject"
    claimMappings:
      username:
        expression: "claims.sub"
      groups:
        expression: "['ovn:dpu']"
      extra:
        - key: k8s.ovn.org/dpu-serial
          valueExpression: "claims.sub.split('/')[4].lowerAscii()"
```

For a Node update, admission reads the serial from the stored Node. For a
Pod update, it looks up the Node named in the stored Pod's `spec.nodeName`.
For an UplinkState it looks up `spec.nodeName` and requires the canonical
object name. A missing host or a missing, malformed or mismatched serial
denies the write. The DPU can publish its gateway and chassis annotations,
Pod connection status and node-name label, and the Pod network entries it
owns. The host retains ownership of the binding (the `k8s.ovn.org/dpu-serial`
annotation it writes on its own Node to identify the attached DPU) and
localnet DHCP entries.

## DPU health Lease ownership

With `global.enableOvnKubeIdentity` enabled, the DPU-host chart installs a
`ValidatingAdmissionPolicy` alongside the host's Lease Role. In the OVN
namespace, `system:ovn-node-dpu-host:<node>` can create or update only
`ovn-dpu-<node>`. The API server checks the request name against the
certificate username, so the host can initialize its Lease even when the
identity webhook is down. This check works without `global.dpuWorkloadGroup`.
With node identity disabled, hosts share a service account and the policy
cannot distinguish them.

In the host cluster's OVN namespace, the DPU workload group can create or
update only a health Lease named `ovn-dpu-<host-node-name>`. On each write,
admission reads that host Node and requires its published serial to match
the DPU's authenticated serial. The DPU-host agent uses its own credentials
to initialize and monitor the Lease. If the webhook is unavailable, DPU
renewals fail. Once the Lease expires, the host CNI reports the DPU as
unavailable on `ADD` and `STATUS`.

## UplinkState Ownership

When node identity is enabled, a full-mode or DPU-host certificate may create
or update an `UplinkState` whose `spec.nodeName` matches its node name.
A `ValidatingAdmissionPolicy` enforces update ownership and unchanged finalizers
inside the API server. The CRD makes both spec identity fields immutable.
The policy also preserves owner references, allowing only the owning node to
set `blockOwnerDeletion` to `false` on existing references.

For example, when a full-mode or DPU-host agent updates `blue.host-a` using
its node certificate, the API server compares the node name in the authenticated
username with the stored UplinkState's `spec.nodeName` (`host-a`). These
certificate-based updates, including patches and server-side apply, avoid the
identity webhook. When a remote DPU in the configured workload group updates
the same object, the API server also calls `/dpu/uplinkstate`. The webhook
reads the `host-a` Node and requires its `k8s.ovn.org/dpu-serial` annotation
to match the DPU's authenticated serial.

The webhook validates the caller's node identity and the canonical object name,
including hashed names, on creation. It does not look up Uplinks or validate
owner references. It looks up a Node only when the caller is in the configured
DPU workload group, to match the caller's authenticated serial against
`k8s.ovn.org/dpu-serial` on the Node named by `spec.nodeName`.
Nodes cannot set finalizers at creation.
Administrators and `--extra-allowed-user` identities have no create or update
exemption.

The existing naming scheme can generate the same object name for different
Uplink/node pairs containing dots. Admission does not resolve those collisions;
both pairs still compete for one object name.

Nodes manage their own states. The admission policy rejects deletion of another
node's state using the existing object's identity. Other RBAC-authorized callers
can delete states, including cluster-manager when a Node is deleted and garbage
collection when an Uplink is deleted. Only callers in the configured DPU group
require the identity webhook for updates and deletes.

## Validating Admission Webhook

The `/node` and `/pod` webhooks validate Node and Pod creation and updates,
including status updates. The `/uplinkstate` webhook validates UplinkState
creation.

For members of `global.dpuWorkloadGroup`, the API server uses dedicated
routes that also cover UplinkState updates and deletes, plus health Lease
creation and updates in the host cluster's OVN namespace. See
[Authenticating the DPU workload](#authenticating-the-dpu-workload) and
[DPU health Lease ownership](#dpu-health-lease-ownership).

For cluster-wide pod annotation protection, see [Security](security.md#protected-pod-annotations).

Node annotations can also be written through the main Node resource, so both paths must be checked.
An API-server match condition skips the node webhook for other callers unless
an annotation with the `k8s.ovn.org/` prefix is added, changed, or removed.
Ordinary node registration without OVN annotations and unrelated label, taint,
and status updates therefore do not depend on webhook availability. Requests
using `system:ovn-node` credentials always reach the webhook so that their
metadata and status restrictions remain enforced. Matching requests fail closed
if the webhook cannot be reached. Custom deployments must include this match
condition along with the expanded resource rules.

The webhooks include the following checks for each `ovnkube-node` pod:

- Modifying annotations on pods hosted on its own node.
- Modifying annotations on its own node.
- Modifying only allowed annotations.
- Not modifying anything other than annotations.

A DPU-host certificate can update the host gateway, management port, host CIDRs,
secondary host EgressIPs and zone annotations on its own Node. Gateway startup
also writes the primary MAC label. On Pods scheduled to that Node, the host CNI
can write DPU connection details and publish a MAC or lease for a selected
secondary localnet attachment. Admission checks the cached NAD for DHCP IPAM
and preserves controller-managed entries. The DPU owns the connection status.

The allowed annotations list contains both common and feature specific values:

 - By default, the webhook will verify common node annotations and pod/node annotations set by the ovnkube-node component.
 - When `enable-hybrid-overlay` parameter is provided the webhook will validate additional node annotations set by the ovnkube-node component for hybrid overlay.
 - When `enable-multi-network` parameter is provided the webhook will validate the user defined network entries that the ovnkube-node component writes to the pod network annotation, see [Pod network entries written by a node](security.md#pod-network-entries-written-by-a-node).

Cluster-manager's allocation annotations, including `k8s.ovn.org/node-id`,
`k8s.ovn.org/node-transit-switch-port-ifaddr` and
`k8s.ovn.org/udn-layer2-node-gateway-router-lrp-tunnel-ids`, are protected by a
separate [admission policy](index.md#controller-owned-node-annotations).
That protection remains active when NodeIdentity is disabled and authorizes
only the cluster-manager service account; `--extra-allowed-user` does not
override it. Node credentials cannot write these annotations, even on their
own node. Other users can update unrelated annotations and node status while
preserving protected annotations.

Custom deployments must update the node webhook rules to include `CREATE` and
`UPDATE` on `nodes`, and `UPDATE` on `nodes/status`. Configure all required trusted
controller identities before enabling these protections. Administrative repair
requires an identity authorized by every applicable webhook and admission
policy. Existing annotation values are not revalidated when they remain
unchanged; this protection does not repair preexisting corrupt allocations or
validate NAD/CNC resources.

When recreating a Node from saved YAML, normally omit protected OVN annotations
and let the controllers regenerate them. Replaying those annotations during
creation may be rejected even if they were valid on the original Node. See
[Controller-owned Node annotations](index.md#controller-owned-node-annotations)
for allocations protected independently of NodeIdentity.

The specific annotation values can be found in `go-controller/pkg/ovnwebhook/nodeadmission.go` and `go-controller/pkg/ovnwebhook/podadmission.go` files.

Some of the allowed annotations have additional checks; for instance, the IP addresses in [k8s.ovn.org/pod-networks](https://github.com/dsx-ai-factory/ovn-kubernetes/blob/5d56a53df520a085e629cdc71be092afed9c3f0f/go-controller/pkg/util/pod_annotation.go#L20-L51)
must match the node's [k8s.ovn.org/node-subnets](https://github.com/dsx-ai-factory/ovn-kubernetes/blob/5d56a53df520a085e629cdc71be092afed9c3f0f/go-controller/pkg/util/subnet_annotations.go#L15-L39) networks.
Entries of networks that cluster manager allocates, such as layer2 user defined networks, cannot be changed by ovnkube-node at all.


## DaemonSet

In KinD,
the feature is enabled by default and can be disabled with `--disable-ovnkube-identity` when creating the cluster.\
By default,
the webhook listens on the node's `localhost` address, so there has to be an instance running on the control-plane node:
```
kubectl get pod -lname=ovnkube-identity -n ovn-kubernetes  -o wide
NAME                                READY   STATUS    RESTARTS   AGE   IP           NODE                NOMINATED NODE   READINESS GATES
ovnkube-identity-57f9778d99-llfqz   1/1     Running   0          30m   172.18.0.3   ovn-control-plane   <none>           <none>
```
This approach allows us to collocate the webhook with the API server for better response times
and avoid relying on cluster networking.
