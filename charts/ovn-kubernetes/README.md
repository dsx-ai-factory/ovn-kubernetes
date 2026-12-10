# ovn-kubernetes

-----------------------

![Version: 2.5.0-pr](https://img.shields.io/badge/Version-2.5.0--pr-informational?style=flat-square) ![Type: application](https://img.shields.io/badge/Type-application-informational?style=flat-square) ![AppVersion: 2026-10.latest](https://img.shields.io/badge/AppVersion-2026--10.latest-informational?style=flat-square)

**Homepage:** <https://github.com/dsx-ai-factory/ovn-kubernetes>

## Maintainers

| Name | Email | Url |
| ---- | ------ | --- |
| SDN Developers |  |  |

## Source Code

* <https://github.com/dsx-ai-factory/ovn-kubernetes>
* <https://github.com/ovn-kubernetes/ovn-kubernetes>
* <https://github.com/ovn-org/ovn>
* <https://github.com/openvswitch/ovs>
* <https://github.com/ovn-org/libovsdb>

Open Virtual Networking (OVN) Kubernetes CNI is an open source networking and
network security solution for Kubernetes workloads. It leverages distributed
OVN SDN control plane and per-node Open vSwitch (OVS) to provide network
virtualization and network connectivity to K8s Pods. It does so by creating a logical
network topology using logical constructs such as logical switches (Layer 2) and
logical routers (Layer 3). The Pod interfaces are represented by logical ports on
the logical switches. On these logical switch ports, one can specify IP network
information (IP address and MAC address), anti-spoofing rules (MAC and IP),
Security Groups, QoS configuration, and so on.

A physical port (SR-IOV VF or VETH) assigned to a Pod will be associated with
a corresponding logical port, this will result in applying all the logical port
configuration on to the physical port. The logical port becomes the API for
configuring the physical port.

In addition to providing overlay network connectivity for Pods in the K8s cluster,
OVN K8s CNI supports plethora of advanced networking features, such as

```
- Optimized and Accelerated K8s Network Policy on Pod's traffic
- Optimized and Accelerated K8s Service Implementation (aka LoadBalancers and NAT)
- Optimized and Accelerated Policy Based Routing
- Multi-Home Pods with an option for Secondary networks to be on a Layer-2
  Overlay (flat network), Layer-2 Underlay (VLAN-based) on private or public
  subnets.
- Optimized and Accelerated K8s Network Policy on Pod's secondary networks
```

Most of these services are distributed and implemented via a pipeline (series
of OpenFlow tables with OpenFlow flows) on local OVS switches. These OVS
pipelines are very amenable to offloading to NIC hardware which should result
in the best possible networking performance and CPU savings on the host.

The NVIDIA CX NICs and DPUs offload OVS pipelines and provides accelerated
networking services to tenant applications at wire speed.

This helm chart supports deploying OVN K8s CNI in myriad of K8s cluster
deployment modes. Some of which are enumerated below:

```
- single node K8s cluster either on a VM or BM or DPU
- multiple nodes K8s cluster (on KIND or BM or VM)
- single K8s Cluster with both hosts and their DPUs as nodes
- multiple K8s Clusters - DPU cluster and per-tenant K8s clusters - with shared OVN
  (managed K8s case)
```

OVN K8s CNI architecture is a layered architecture with OVS at the bottom,
followed by OVN, and finally OVN K8s CNI at the top. Each layer has several
K8s components - deployments, daemonsets, and statefulsets. Each component at
every layer is a subchart by itself.

## Sub-charts

| Chart | Version | Path |
| --- | --- | --- |
| `ovnkube-control-plane` | `2.5.0-pr` | `charts/ovnkube-control-plane` |
| `ovnkube-crds` | `2.5.0-pr` | `charts/ovnkube-crds` |
| `ovnkube-identity` | `2.5.0-pr` | `charts/ovnkube-identity` |
| `ovnkube-node-dpu-host` | `2.5.0-pr` | `charts/ovnkube-node-dpu-host` |
| `ovnkube-single-node-zone` | `2.5.0-pr` | `charts/ovnkube-single-node-zone` |
| `ovnkube-single-node-zone-dpu` | `2.5.0-pr` | `charts/ovnkube-single-node-zone-dpu` |
| `ovs-node` | `2.5.0-pr` | `charts/ovs-node` |

Install/upgrade the helm chart. `k8sAPIServer`, `podNetwork`, and
`global.imageRepositoryPrefix` have no defaults, so replace the placeholders
below with your API server endpoint, pod CIDR, and registry path. The registry
path must contain the component images and tags pinned in `values.yaml`:

```bash
helm upgrade --install ovn-kubernetes . \
  -n ovn-kubernetes --create-namespace \
  --set k8sAPIServer=https://10.0.0.1:6443 \
  --set podNetwork=10.192.0.0/16/26 \
  --set global.imageRepositoryPrefix=registry.example.com/sdn
```

`podNetwork` carries two masks: the first is the cluster-wide pod CIDR, the
second is the per-node subnet carved out of it. If the CoreDNS Service cannot
be looked up, also set `global.corednsClusterIP` to its cluster IP.

See [README-deployment.md](README-deployment.md) for the full list of
configurable values, including subcharts.

## Shared OVS instances

When multiple OVN-Kubernetes instances share an OVS database, the only
supported configuration is one DPU-mode instance and one full-mode instance.

In-place upgrades must preserve both the OVN instance ID (`ovnInstanceID`) and
the effective integration bridge name. Changing, adding, or removing the
instance ID is unsupported. For both named and unnamed instances, changing the
integration bridge is also unsupported, including removing an `ovnBridgeName`
override when that would select a different bridge.

To add a named full-mode instance for the DPU cluster alongside an existing
DPU-mode instance on the same OVS database, use the following upgrade order.

1. Use different `global.namespace` values for the DPU-mode and full-mode
   releases.
2. Plan the bridges and conntrack zones for both releases. Assign separate
   integration bridges to the two stacks. Their gateway interfaces must also
   resolve to separate OVS bridges. Each stack uses a controller
   allocation range (`ctZoneRange`) and six consecutive gateway zones starting
   at `global.conntrackZone`. All four ranges must be disjoint. Each stack
   checks its allocation range against its own gateway block.
3. Upgrade the existing DPU-mode release first, using its assigned conntrack
   zones. During startup, the upgraded stack restores the native Linux name of
   any DPU management-port representor previously renamed to `ovn-k8s-mp0`.
   Before proceeding, verify on each affected DPU that
   `ovs-vsctl port-to-br <native-representor>` returns the DPU stack's
   integration bridge.
4. Install the named full-mode release with network segmentation and EVPN
   disabled. Set both flags in that release's Helm values as shown below.

Before adding a second instance, administrators must check each stack's
bridge mappings against the other stack's gateway bridges. Inspect
`ovn-bridge-mappings` for the unnamed instance and
`ovn-bridge-mappings-<chassis>` for the named instance. Include entries set
directly in OVS and those generated from `ngn-localnet-bridge-mappings` or
`ngn-localnet-bridge-mappings-<chassis>` by the downstream localnet controller.

For example, if the DPU-mode stack owns `br-ex`, adding `tenant:br-ex` to the
named full-mode stack's mappings creates a conflict. OVS can accept the write.
When the DPU-mode stack next validates `br-ex` during gateway setup or cleanup,
`ovnkube-node` reports the bridge and the conflicting mapping key, even if no
patch ports were created for that entry. Correct the entry and its provisioning
source, if any, then retry the failed operation.

EgressIP is unsupported in DPU mode. Keep `global.enableEgressIp` set to
`false` in the DPU-mode release.

Hybrid overlay is unsupported when two OVN instances share OVS. Set
`global.enableHybridOverlay` to `false` in both releases.

Named OVN instances do not support packet sampling diagnostics with
`ovnkube-observ`.

If you manually configure custom gateway SNAT rules for a named instance,
clear them by setting the OVS external ID `custom-gwsnat-rules-<chassis>`
to an empty string (`""`). Deleting the key can leave the last applied rules
in effect.

In this example, the DPU-mode release uses zones 1–5000 for controller
allocations and 64000–64005 for its gateway.

```yaml
global:
  namespace: ovn-kubernetes
  enableHybridOverlay: false
  conntrackZone: 64000
ovnkube-single-node-zone-dpu:
  ctZoneRange: "1-5000"
```

The full-mode release uses zones 5001–10000 for controller allocations and
64010–64015 for its gateway.

```yaml
global:
  namespace: ovn-kubernetes-full
  enableHybridOverlay: false
  enableNetworkSegmentation: false
  enableEVPN: false
  conntrackZone: 64010
ovnkube-single-node-zone:
  ovnInstanceID: dpf
  ovnBridgeName: br-dpf
  ctZoneRange: "5001-10000"
  ovnVtepIface: ens1
```

`ovnInstanceID` derives a chassis name from the sanitized instance ID and node
name, and defaults the integration bridge to `br-<instance-id>`.
`ovnBridgeName` overrides that default; bridge names must contain 1–15 ASCII
letters, digits, `_`, `.`, or `-`, and cannot be `.` or `..`.
Set `ctZoneRange` whenever `ovnInstanceID` is set. An unnamed instance may
omit it when it has OVS to itself.
Both subcharts accept a decimal `min-max` range within 1–65535.
`ovnVtepIface` optionally selects the interface used to discover the IPv4 or
IPv6 encapsulation address when `OVN_ENCAP_IP` is unset.

Set `ovnDatapathType` to select the integration bridge datapath, for example
`system` for kernel OVS or `netdev` for userspace OVS. The full-mode launcher
writes `ovn-bridge-datapath-type-<chassis>` for a named instance. An unnamed
instance writes the unsuffixed key, which other controllers on the same OVSDB
can inherit. An empty value skips the write and preserves any existing key.
Configure the gateway bridge's datapath separately.

The startup script derives the database directory automatically as
`/etc/ovn/<chassis-name>`. Readiness probes use `/var/run/ovn/<chassis-name>`,
including the OVS `host-k8s-nodename` override when present. Empty instance
settings preserve the default instance's directories and readiness commands.

# Maintenance Scripts

## CRD Synchronization

The `scripts/sync-crds.sh` script synchronizes external CRDs from upstream
sources to the `charts/ovnkube-crds/crds/` directory.

**CRD Sources:**

| Source | CRDs | Upstream Repository |
|--------|------|---------------------|
| `multi-net-policy` | `k8s.cni.cncf.io_multinetworkpolicy.yaml` | `k8snetworkplumbingwg/multi-networkpolicy` |
| `net-attach-def` | `k8s.cni.cncf.io_netattachdef.yaml` | `k8snetworkplumbingwg/network-attachment-definition-client` |
| `policy` | `policy.networking.k8s.io_adminnetworkpolicies.yaml`, `policy.networking.k8s.io_baselineadminnetworkpolicies.yaml` | `kubernetes-sigs/network-policy-api` |

`OVN_K_PATH` selects the repository whose `go-controller/go.mod` supplies
the external CRD versions. It defaults to this repository's root.

To update OVN-Kubernetes CRDs, run `make codegen` from `go-controller/`.

**Usage:**
```bash
# Run from charts/ovn-kubernetes
./scripts/sync-crds.sh

# Or sync a specific external source
./scripts/sync-crds.sh policy
```

The default sync includes Network Attachment Definition and Admin Network
Policy CRDs. Use `multi-net-policy` explicitly to sync Multi-NetworkPolicy.

The external sources are pinned to the versions in `go-controller/go.mod`.
The script cleans up temporary files after completion. Review changes with
`git diff` before committing.
