# 2.4.7
- node: request classless static routes (DHCP option 121) for DHCP IPAM, on
  both the plugin configuration and the one-shot exchange used for KubeVirt
  VMs, and install on-link routes before routes through a gateway.
- node: preserve the other `k8s.ovn.org/pod-networks` entries when the
  DPU-host CNI updates a secondary DHCP attachment, instead of re-encoding
  them and losing fields the DPU's ovnkube-controller wrote.
- ovn: filter EndpointSlices for headless services at the API server again,
  excluding only the headless label when network segmentation is enabled so
  mirrored slices stay eligible.
- ovn: describe the `unixctl_received` and `unixctl_replied` counters as
  ovsdb-server control-socket commands rather than OVSDB client RPCs.
- helm: gate liveness and readiness on a startup probe in the
  single-node-zone and DPU-host DaemonSets, so a node that is slow to
  initialize CNI is not restarted mid-startup. The CNI socket check is
  allowed eight seconds, which needs this release's node image.
- helm: enforce DPU host ownership of the health Lease with a
  ValidatingAdmissionPolicy when node identity is enabled, so one host cannot
  write another's heartbeat and a host can initialize its Lease while the DPU
  webhook is down.
- helm: let an umbrella chart that embeds this one forward the DPUService `serviceDaemonSet`
  values to the DPU DaemonSet, through the new `ovn-kubernetes.dpuServiceDaemonSet`
  helper. Previously those values reached the DaemonSet only when a DPUService installed
  this chart directly, so an embedded install silently lost the node selector, the
  update strategy, the resources, and the DPF pod labels and annotations.

# 2.4.6
- node: keep the native device name of the DPU cluster default network's
  management representor instead of renaming it to `ovn-k8s-mp0`, and move a
  node upgrading from an earlier release back to that name.
- node: run a named OVN-Kubernetes stack beside another OVN stack on one Open
  vSwitch, with its own chassis name, integration bridge, conntrack zone
  range, and runtime files.
- node: claim a gateway bridge with an owner external ID and reject one
  another chassis owns or maps, so two instances cannot overwrite each
  other's gateway configuration and flows.
- node: scope management-port synchronization and the stale-port sweep to the
  configured integration bridge, and stop the sweep removing a primary UDN
  management port that reports `ofport=-1`.
- node: exclude a peer instance's integration bridges from uplink discovery,
  which could otherwise resolve an uplink on the wrong bridge.
- node: reject an OVN conntrack zone range that overlaps the zones the
  gateway OpenFlow rules use.
- ovn: reject an empty or duplicate node chassis ID on first assignment, and
  honour the owner recorded in the Southbound DB when reconciling, so one
  node cannot take over another's chassis and encapsulation endpoints.
- ovn: remove the node-owned chassis and its template variables during node
  teardown again, rather than leaving them to periodic cleanup.
- ovn: count ingress qdiscs once per metrics collection rather than dumping
  per port, which on older kernels dumped the whole namespace each time.
- helm: issue DPU hosts their own `system:ovn-node-dpu-host:<node>`
  certificates, limited to the host-side annotations and primary MAC label of
  their own Node, connection details on pods scheduled there, and their own
  UplinkStates.
- helm: bind a remote DPU to the host it is attached to by hardware serial.
  The host publishes `k8s.ovn.org/dpu-serial` on its own Node, behind
  `ovnkube-node-dpu-host.publishDPUSerial`, and a DPU in
  `global.dpuWorkloadGroup` must present a matching authenticated serial on
  its own fail-closed `/dpu/...` webhook route for every protected write.
- helm: run the DPU agent as `ovn-node-dpu` and keep `ovn-node-dpu-host` for
  the host agent, with separate RBAC. The DPU agent uses host API credentials
  and no longer mounts a local service-account token, and DPU-host read
  access to NetworkAttachmentDefinitions is granted only where network
  segmentation, route advertisements, or no-overlay managed routing need it.
- helm: add `ovnInstanceID`, `ovnBridgeName`, `ovnDatapathType`,
  `ctZoneRange`, and `ovnVtepIface` to the single-node-zone chart for an
  instance sharing OVS; `ctZoneRange` is required once `ovnInstanceID` is
  set. `global.conntrackZone` sets the base zone for the gateway OpenFlow
  rules, separate from the ovn-controller allocation range.
- helm: add `global.disableHTTP2`, which disables HTTP/2 in the
  ovnkube-cluster-manager and ovnkube-controller Kubernetes clients.
- helm: run the controller at `V4` by default, and move the per-pod UDN
  lifecycle messages to `V6`.

# 2.4.5
- ovn: track IP ownership through allocation, startup recovery, and release,
  so a pod cleanup that retries cannot release an address another pod has
  taken in the meantime.
- ovn: reject a null entry in the `k8s.ovn.org/open-default-ports` pod
  annotation, which used to panic `ovnkube-controller` on every node.
- ovn: exempt the configured DC-wide overlay subnets from SNAT only on
  primary layer3 CUDNs using no-overlay transport with outbound SNAT, no
  longer on the cluster default network.
- ovn: build the NetworkQoS match correctly for a classifier without
  destinations and for an `ipBlock` holding a single IPv6 address, both of
  which OVN refused.
- clustermanager: report `NetworkQoS Destinations not correctly applied`
  while any `Ready-In-Zone` condition is false, instead of always claiming
  the destinations were applied.
- clustermanager: check that a CUDN's NAD name matches the CUDN rather than
  trusting its owner reference, which can be forged.
- node: validate the `k8s.ovn.org/pod-networks` annotation of layer2 and
  localnet UDNs in pod admission, not only that of the default network.
- helm: disable OVN-Kubernetes handling of KubeVirt live migration by
  default, through the new `global.disableKubevirtLiveMigration`. VMs still
  migrate, but their pods are handled as ordinary pods and keep their
  addresses only when those come from an IPAMClaim.
- helm: drop `get`, `list`, and `watch` on Secrets from
  `ovn-node-specific-roles` and `ovn-node-dpu-host-specific-roles`, and so
  from `global.ovnNodeExtraGroups`. Nothing on the node reads Secrets through
  the API since the NetworkProbe controller was removed.
- helm: add a NAD admission webhook, enabled by the new
  `global.secureNADNames`, that rejects a hand-written
  NetworkAttachmentDefinition claiming a network name reserved for a CUDN or
  for a UDN of another namespace. `ovnkube-identity` gains read access to
  NetworkAttachmentDefinitions for it.
- helm: restrict `k8s.ovn.org/node-transit-switch-port-ifaddr` to
  cluster-manager in the node annotation ownership policy, and
  `k8s.ovn.org/network-name` to cluster-manager in the NAD one.
- helm: match the identity webhook self-pod skip on the service account
  rather than on a label a compromised node can set, and never skip requests
  made with `system:ovn-node` credentials.
- helm: tighten the shipped EgressFirewall and NetworkQoS CRDs — enums for
  the rule type and the port protocols, and a CIDR or IP address for
  `ipBlock.cidr` and its exceptions. Validation ratcheting leaves stored
  objects admissible.

# 2.4.4
- ovn: stop the pod handlers of every network policy when a UDN network
  controller stops. They kept editing the default deny port groups that the
  next controller for the network recreates by name, so a pod could leave
  ingress deny while a policy still selected it.
- node: read the current Node when programming a UDN gateway, so a gateway set
  up before its subnet was allocated picks the allocation up on retry.
- clustermanager: reconcile the Uplink `Ready` and CUDN `UplinksReady`
  conditions on status events, so an interface change whose status write lands
  after the resolved `UplinkState` no longer leaves either stuck not ready.
- helm: leave every `image.tag` and `image.sha256` empty, and set `appVersion`
  to `2026-10.commitID` on this chart and its subcharts. The release pipeline
  builds the image from the release tag and substitutes all three, so the chart
  no longer carries an image reference resolved by hand. Installing straight
  from the tree needs `global.image` or a per-component `image.tag`, and
  rendering without one now fails saying so rather than on the invalid image
  reference an empty tag produced.

# 2.4.3
- helm: scope subchart selection with `condition: tags.<name>` instead of the
  `dependencies[].tags` field, which Helm resolves only against the
  release-root `tags` map. Value names and defaults are unchanged, so
  standalone installs are unaffected, but an umbrella chart passing root-level
  tags has to move them under the `ovn-kubernetes` key. Every tag is now
  required by `values.schema.json`, and a `NOTES.txt` lists the components a
  release rendered.
- helm: drop `NET_ADMIN` from the `nb-ovsdb` and `sb-ovsdb` containers of the
  `ovnkube-single-node-zone` and `ovnkube-single-node-zone-dpu` charts. They
  serve only unix sockets; the containers still run as root.
- helm: remove the `update` verb on pods from the `ovnkube` RBAC, now that the
  `k8s.ovn.org/nodeName` label is written through `pods/status`, and allow a
  node to update that label on its own pods in the admission policy.
- helm: set `OVN_KUBERNETES_NAMESPACE` on the `ovnkube-node-dpu-host` and
  `ovnkube-node-dpu` charts, so installing into a namespace other than
  `ovn-kubernetes` no longer leaves `ovnkube` writing its lease where its
  service account has no permissions. Both default to `ovn-kubernetes`.
- helm: persist the OVN databases by mounting the shared volume at
  `/var/lib/ovn` for the NB and SB containers.
- helm: add `global.secureMgmtPort`, passed to `ovnkube-node` as
  `OVNKUBE_SECURE_MGMT_PORT` and enabled by default.
- helm: raise the `ovnkube-node` readiness probe `timeoutSeconds` to 15 in the
  two charts that run the script, which now bounds every check it makes.
- helm: remove the dangling OVS D-Bus mount that no container used.
- helm: drop `SECURITY.md`, the internal security triage metadata, and
  maintainer scripts from the packaged chart.
- helm: pin every `image.sha256` to the digest of the tag this chart ships.
  The 2.4.0, 2.4.1, and 2.4.2 cuts each repointed `image.tag` and left the
  digest behind.
- helm: regenerate `values.schema.json` and `README-deployment.md`, and teach
  the schema generator to carry element types for lists whose default is empty.

# 2.4.2
- helm: protect node subnet ownership — add a `ValidatingAdmissionPolicy` and
  binding to `ovnkube-control-plane` that restrict `k8s.ovn.org/node-subnets`
  to the `ovnkube-cluster-manager` service account.
- helm: protect hybrid overlay subnet ownership — extend that policy to
  `k8s.ovn.org/hybrid-overlay-node-subnet` when `global.enableHybridOverlay` is
  set, and add `global.hybridOverlaySubnetWriters` to grant additional writers.
- helm: make ovnkube-control-plane resources configurable — replace the
  hardcoded 100m CPU and 300Mi memory requests on the `ovnkube-cluster-manager`
  container with an `ovnkubeControlPlane.resources` value. The container now
  also carries 2 CPU and 3Gi limits it previously ran without.
- node: add opt-in pod hostPort support — wire the feature flag through
  `global.enablePodHostPort`, the `ovnkube-single-node-zone` daemonset, and
  `values.schema.json`. Disabled by default; CRI-O/CNI port mapping must be
  turned off before enabling it.

# 2.4.1
- node: revert firewalld support — drop the firewalld containers, values, and
  `values.schema.json` entries from the control-plane, node-dpu-host,
  single-node-zone, and ovs-node templates.
- helm: make ovnkube-node container resources configurable — replace the
  hardcoded 100m CPU and 300Mi memory requests on each `ovnkube-single-node-zone`
  container with per-container `resources` values. The containers now also carry
  limits they previously ran without.
- helm: set seccomp profile in template spec — set `RuntimeDefault` at the pod
  `securityContext` level for `ovnkube-control-plane` and
  `ovnkube-single-node-zone`.

# 2.4.0
- Initial release of Helm Chart tracking ovn-kubernetes@release-2.4 branch
