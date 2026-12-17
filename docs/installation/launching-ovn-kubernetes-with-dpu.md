# Launching OVN-Kubernetes in DPU-Accelerated environment in interconnect mode

## OVN K8s cluster setup

OVN K8s CNI in a DPU-Accelerated environment is deployed using two Kubernetes clusters, one for the hosts and other for the DPUs.

DPUs in the DPU cluster will watch DPU Host cluster for K8s resources such as Pods, Namespaces, NetworkAttachmentDefinitions, Services, and Endpoints and act on updates to those resources. Hence they require credentials to access DPU host cluster. Each DPU will have a setting denoting the DPU host to which it is associated.

Refer [DPU support](../features/hardware-offload/dpu-support.md) for more details on the setup.

## DPU simulation

The SR-IOV, OVS offload, and bridge examples below assume **hardware** DPUs and DPU hosts with switchdev-capable DPU NICs. For **simulated** DPU topologies (for example KinD/VM cluster used in development and CI), the same two-cluster layout and Helm charts apply, but you should enable **`global.simulateDpu: true`** on the DPU and DPU-host ovnkube workloads so the containers pass **`--simulate-dpu`**. That selects the simulated DPU operations backend (representor naming, device IDs, and discovery) instead of real SR-IOV/switchdev metadata.

For a full description of the flag and when it applies, see the **Simulated DPU (`simulate-dpu`)** subsection in [DPU support](../features/hardware-offload/dpu-support.md). On the DPU host, if the host-gateway representor is not auto-discovered, set **`global.dpuHostGatewayRepresentorInterface`** as documented under [DPU host gateway representor interface](../features/hardware-offload/dpu-gateway-interface.md#dpu-host-gateway-representor-interface).

## SR-IOV settings on DPU Host

Follow [OVS Acceleration with Kernel datapath](../features/hardware-offload/ovs-kernel.md) or [OVS Acceleration with DOCA datapath](../features/hardware-offload/ovs-doca.md) to enable Open vSwitch hardware offloading feature on DPU hosts.

A single VF net-device or a group of VF net-devices (configured as SR-IOV device plugin resource pool) need to be setup separately to create management port(s).

## K8s Settings on DPU Host

The following node label must be set on the DPU Host prior to installing OVN K8s CNI

```yaml
k8s.ovn.org/dpu-host=
```

## Launching OVN K8s DPU Host cluster using helm
OVN-Kubernetes CNI can be deployed using helm charts provided under [OVN-Kubernetes Helm Charts](https://github.com/dsx-ai-factory/ovn-kubernetes/tree/release-2.4/charts/ovn-kubernetes). Refer [Launching OVN-Kubernetes using Helm Charts](launching-ovn-kubernetes-with-helm.md) for general instructions on using helm charts and explanation of common values used in various subcharts.

For DPU Hosts cluster use values-single-node-zone.yaml by setting the following fields as specified. The other fields in the file can be set as needed.

```yaml
tags:
  ovnkube-node-dpu-host: true      # Removing this line will also enable applying ovnkube-node-dpu-host subchart
  ovs-node: false                  # Disable ovs-node subchart, as OVS is already provided by the corresponding DPU
global:
  enableOvnKubeIdentity: false     # Service-account deployment
```

ovn-kubernetes image to be used in the containers should be provided in the image section
```yaml
global:
  image:
    repository: ghcr.io/ovn-kubernetes/ovn-kubernetes/ovn-kube-fedora
    tag: master
```

Management port netdevice information should be provided in values.yaml file under helm/ovn-kubernetes/charts/ovnkube-node-dpu-host. For example,
```yaml
nodeMgmtPortNetdev: "enp1s0f0v0"         # Single VF net-device to be used for management port or
mgmtPortVFResourceName: "mgmtport_vfs"   # SR-IOV device plugin resource pool from which VF net-device(s) can be selected.
mgmtPortVFsCount: 2                      # If using UDNs, the number of VFs required to handle management ports, which depends on the number of primary UDNs needed should be specified.
```

mgmtPortVFResourceName will be prioritized over nodeMgmtPortNetdev if both are specified.
If using UDNs, mgmtPortVFResourceName and mgmtPortVFsCount should be specified.

Launch OVN-Kubernetes using
```
helm install ovn-kubernetes . -f values-single-node-zone.yaml
```

The `ovnkube-node-dpu-host` DaemonSet runs the CNI server on the Kubernetes
host. Its startup probe waits for that server before liveness and readiness
begin. See [Node startup and health probes](launching-ovn-kubernetes-with-helm.md#node-startup-and-health-probes)
for the probe timings.

## Generating credentials for accessing this cluster from DPU

### Per-DPU workload credentials

When migrating a running cluster from the shared service account, schedule a
maintenance window. Once the identity webhook runs, it can reject protected
writes by the shared account even while that account still has its RBAC binding.

1. Enable host certificates and publish the hardware serials with these host
   chart values.

   ```yaml
   tags:
     ovnkube-identity: true
     ovnkube-node-dpu-host: true
   global:
     enableOvnKubeIdentity: true
   ovnkube-node-dpu-host:
     publishDPUSerial: true
   ```

2. Verify each host has the serial of its attached DPU and each serial
   identifies a single host.

   ```sh
   kubectl get nodes -l k8s.ovn.org/dpu-host -o 'custom-columns=HOST:.metadata.name,SERIAL:.metadata.annotations.k8s\.ovn\.org/dpu-serial'
   ```

3. Set `global.dpuWorkloadGroup` to `"ovn:dpu"` in the host values. Installing
   this change transfers the remote DPU role bindings from the service account
   to the group. Wait for the identity DaemonSet and the
   DPU webhook configurations on all host API servers before assigning the
   group to workloads.
4. Configure host API authentication to map the verified OVN workload to
   that group and its hardware serial. Supply the corresponding host API
   token to each DPU (for example, a unique SPIFFE token for each DPU's
   OVN workload). With an injector, set
   `ovnkube-single-node-zone-dpu.spiffeDerivedK8sToken.enabled` and
   `k8sTokenFile` under the same section. Make the token file available to
   both the init container and the controller before startup. Using each DPU's
   credential, check the group and serial with `kubectl auth whoami -o yaml`.
   For rollback, remove the group from authenticated workloads before removing
   its validating webhooks. See [DPU serial binding](../features/infrastructure-security-controls/node-identity.md#dpu-serial-binding).

### Shared service-account credentials

With service-account authentication, the DPU agent uses a token for
`ovn-node-dpu` in the **host cluster**. The host chart binds this account to the
DPU ClusterRole and the namespace Role for DPU health leases. When upgrading
from the shared `ovn-node` account, replace the token supplied to the DPU
deployment with one issued for `ovn-node-dpu`.

After deploying the host chart, create the token Secret in the host cluster.

```yaml
apiVersion: v1
kind: Secret
metadata:
 name: ovn-node-dpu-sa-token
 namespace: ovn-kubernetes
 annotations:
   kubernetes.io/service-account.name: ovn-node-dpu
type: kubernetes.io/service-account-token
```

Get the value of ca.crt and token, which will be used in the DPU cluster. The token should be base64 decoded, but the encoded ca.crt should be used as is.

The DPU DaemonSet uses the `ovn-node-dpu` account in the **DPU cluster** for
image pulls. It authenticates to the host API with `K8S_TOKEN` or
`K8S_TOKEN_FILE`, with local service-account token automounting disabled.

## K8s Settings on DPU

The following node label is required on DPUs prior to installing OVN K8s CNI
```yaml
k8s.ovn.org/dpu=
```

## OVS settings on DPU
Some OVS settings are required on the DPU to enable hardware offloads, connect to the right DPU-host in the DPU-host cluster and correctly steer traffic flows.

Consider an example with ovs bridge configuration on DPU and network settings on DPU and DPU Host as below.

```
ovs-vsctl show
    Bridge brp0
        fail_mode: standalone
        Port pf0hpf
            tag: 3
            Interface pf0hpf
                type: system
        Port p0
            Interface p0
                type: system
        Port vtep0
            tag: 2
            Interface vtep0
                type: internal
        Port brp0
            Interface brp0
                type: internal
```

```
$ ip addr show dev brp0
4: brp0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc noqueue state UP group default qlen 1000
    link/ether 52:54:00:a1:b2:c3 brd ff:ff:ff:ff:ff:ff
    inet 192.0.2.10/24 brd 192.0.2.255 scope global brp0
       valid_lft forever preferred_lft forever

$ ip addr show dev vtep0
5: vtep0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1450 qdisc noqueue state UNKNOWN group default qlen 1000
    link/ether 52:54:00:d4:e5:f6 brd ff:ff:ff:ff:ff:ff
    inet 198.51.100.10/24 brd 198.51.100.255 scope global vtep0
       valid_lft forever preferred_lft forever
```

On the DPU host with node name dpu-host, the IP address is set as

```
$ ip addr show dev enp1s0f0
2: enp1s0f0: <BROADCAST,MULTICAST,UP,LOWER_UP> mtu 1500 qdisc fq_codel state UP group default qlen 1000
    link/ether 52:54:00:12:34:56 brd ff:ff:ff:ff:ff:ff
    inet 203.0.113.10/24 brd 203.0.113.255 scope global eth0
       valid_lft forever preferred_lft forever

$ ip route show default
default via 203.0.113.1 dev enp1s0f0 proto static
```

Router subnet is 203.0.113.0/24

The required OVS settings are as below. The values provided are taken from the above example.

```
other_config:hw-offload=true                        - enable hardware offloading
external_ids:host-k8s-nodename="dpu-host"           - name of DPU-Host node
external_ids:hostname="dpu"                         - OVN Chassis hostname of the DPU
external_ids:ovn-encap-ip="198.51.100.10"           - encapsulation IP of the DPU
external_ids:ovn-encap-type="geneve"                - supported encapsulation type
external_ids:ovn-gw-interface="brp0"                - interface on the DPU that serves as gateway interface
external_ids:ovn-gw-nexthop="203.0.113.1"           - default gateway address for the DPU-Host network
external_ids:ovn-gw-router-subnet="203.0.113.0/24"  - subnet to be used for the gateway router if DPU is in a different subnet than DPU-Host network
external_ids:ovn-gw-vlanid="3"                      - optional setting if VLAN id of gateway is not on native VLAN
```

## Launching OVN K8s DPU cluster

Once the DPU-host cluster is deployed, the credentials to access that cluster is needed for DPU cluster deployment. It also requires additional information regarding OVN K8s configuration.

Use values-single-node-zone-dpu.yaml for deploying the DPU cluster. Only the ovnkube-single-node-zone-dpu chart has to be installed and is enabled by default. The rest of the charts are disabled by setting them to false under the tags section and it should not be changed.

Set the following field as specified.
```yaml
global:
  enableOvnKubeIdentity: false    # The host cluster runs the identity webhook
```

The following DPU Host cluster related information must be provided.
```yaml
k8sAPIServer: "https://172.25.0.2:6443"
# Use the decoded ovn-node-dpu service-account token for shared credentials.
# If the host sets global.dpuWorkloadGroup, use a per-DPU token that the host
# API server maps to that group and this DPU's hardware serial.
# Leave k8sToken empty when an injector supplies the token through k8sTokenFile.
k8sToken: ""
k8sCACertData: ""  # Base64-encoded CA certificate for the host API server
podNetwork: "10.244.0.0/16/24"
serviceNetwork: "10.96.0.0/16"
mtu: 1400
```

ovn-kubernetes image to be used in the containers should be provided in the dpuImage section. It should be built for arm64 architecture.
```yaml
global:
  dpuImage:
    repository: ghcr.io/ovn-kubernetes/ovn-kubernetes/ovn-kube-ubuntu
    tag: master
```

The rest of the fields can be set as needed.

Launch OVN-Kubernetes using
```
helm install ovn-kubernetes . -f values-single-node-zone-dpu.yaml
```

## Installing the DPU cluster chart as a DPUService

DOCA Platform Foundation (DPF) can install the chart for you instead, through a
`DPUService` resource. DPF turns that resource's `spec.serviceDaemonSet` into a
`serviceDaemonSet` values map and writes it at the **root of whichever chart the
DPUService names**, which is how it pins the `ovnkube-node-dpu` DaemonSet to the nodes the
DPUService selected and labels its pods.

Each key replaces the chart default outright rather than merging into it, so a key DPF
omits keeps the default from
`charts/ovn-kubernetes/charts/ovnkube-single-node-zone-dpu/values.yaml`:

| Key | Rendered as | Default |
| --- | --- | --- |
| `nodeSelector` | `nodeAffinity.requiredDuringSchedulingIgnoredDuringExecution` | `kubernetes.io/arch In [arm64]` |
| `updateStrategy` | the DaemonSet's `updateStrategy` | `RollingUpdate`, `maxUnavailable: 25%` |
| `resources` | a flat map merged over the `ovnkube-controller` requests and limits | empty |
| `labels`, `annotations` | pod labels and annotations | empty |

Leave `labels` alone unless you are adding to it. DPF puts
`svc.dpu.nvidia.com/service` there, and the DPUService controller matches on that label to
enforce privileged pods.

### Forwarding the values from an umbrella chart

Helm passes nothing but `global` from a chart down to its dependencies, so a chart cannot
read values written at an ancestor's root. When a DPUService installs an umbrella chart
that embeds `ovn-kubernetes` rather than `ovn-kubernetes` itself, DPF's map lands at the
umbrella's root, two levels above the DaemonSet, and nothing carries it down.

The DaemonSet is therefore only *defined* by the `ovnkube-single-node-zone-dpu` subchart;
whichever chart is the release root *renders* it, through the
`ovn-kubernetes.dpuServiceDaemonSet` helper. Helm named templates are global across a
chart tree, so an embedder can call the helper even though it is defined in a dependency.
The `ovn-kubernetes` chart renders the DaemonSet itself only when it is the release root,
which keeps it emitted exactly once either way.

An umbrella chart forwards the values with a template of its own. `.Subcharts` lists
immediate dependencies alone, so it reaches the DPU subchart one level further down, and
guards each hop because `index` yields nil for a missing key:

```gotemplate
{{- $ovn := index .Subcharts "ovn-kubernetes" -}}
{{- if $ovn -}}
{{- $dpu := index $ovn.Subcharts "ovnkube-single-node-zone-dpu" -}}
{{- if $dpu -}}
{{- include "ovn-kubernetes.dpuServiceDaemonSet" (dict "context" . "subchart" $dpu
      "overrides" (list $ovn.Values.serviceDaemonSet .Values.serviceDaemonSet)) -}}
{{- end -}}
{{- end -}}
```

`overrides` is applied in order, outermost last, so a `serviceDaemonSet` scoped to
`ovn-kubernetes` still works and the map DPF wrote at the release root wins any key the
two both set.
