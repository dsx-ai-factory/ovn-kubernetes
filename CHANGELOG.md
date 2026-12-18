# Changelog

This changelog summarizes major changes in this repository compared with
[upstream OVN-Kubernetes](https://github.com/ovn-kubernetes/ovn-kubernetes).
Each release identifies the upstream branch, release tag, and commit used as
its comparison baseline. Small fixes and internal refactoring are omitted.
Downstream releases are numbered `2.MINOR.PATCH`, where `MINOR` tracks the
upstream minor release the drop is based on.

## [2.4.7]

Changes since 2.4.6 on `release-2.4`. The upstream baseline is unchanged at
`release-1.4` at commit
[`e76d1e4168015d150bd0eb78e64bb0652396ce32`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/e76d1e4168015d150bd0eb78e64bb0652396ce32),
which carries no upstream tag. No upstream merge landed in this window, so
everything below was written directly on `release-2.4`.

### Networking and IP management

- **DHCP-advertised routes never reaching the pod:** The DHCP IPAM plugin
  asked only for the subnet mask and the router, so a server that answers only
  what was requested — dnsmasq among them — never sent option 121, and the pod
  came up without its classless static routes. Both the plugin configuration
  and the one-shot exchange that reports routes for KubeVirt VMs now request
  the option. On-link routes are installed before routes through a gateway,
  because the kernel rejects a route whose gateway it cannot reach yet and
  option 121 imposes no ordering of its own, and a destination that already
  has a route is no longer logged as freshly applied.
- **Pod network entries lost on a DPU-host update:** The DPU-host CNI
  re-encoded every entry of `k8s.ovn.org/pod-networks` when updating a
  secondary DHCP attachment, dropping fields that a newer ovnkube-controller
  on the DPU had written into the default network entry — which the DPU-host
  webhook then rejected, since a host may not modify that entry. Only the
  entry for the attachment being updated is rewritten now, and the original
  JSON of every other entry is preserved.
- **Headless Services back off the EndpointSlice watch:** EndpointSlices for
  headless Services are filtered at the API server again, which cuts watch
  traffic on a cluster running many of them. The filter had been dropped
  entirely when network segmentation was enabled, so that mirrored slices
  stayed eligible; in that case it now excludes the headless label alone.

### Security and hardening

- **DPU hosts restricted to their own health Lease:** A shared Role let one
  DPU host create or update another host's heartbeat Lease in the OVN
  namespace. With node identity enabled, a ValidatingAdmissionPolicy now ties
  the Lease name to the username on the host certificate. Enforcing it in the
  API server rather than the webhook means a host can still initialize its own
  Lease while the DPU webhook is down.

### Observability

- **Memory panels understating usage:** The container memory timeseries
  divided working-set bytes by 1024³ and then formatted the result as decimal
  GB, reporting roughly 6.87% less memory than the pod was using. The panels
  now pass raw bytes with Grafana's IEC unit.
- **unixctl counters labelled as OVSDB RPCs:** `unixctl_received` and
  `unixctl_replied` count control-socket commands served by `ovsdb-server`,
  such as `ovn-appctl`, not client RPCs against the database. Their help
  strings and the OVN DB and Host / OVS panels that chart them now say so,
  along with three further panel descriptions on the Host / OVS dashboard that
  described the wrong metric or target.

### Deployment and images

- **ovnkube-node restarted before CNI was ready:** On a large cluster, a node
  can take longer to initialize CNI than the liveness probe tolerates, so
  kubelet restarted the container mid-startup. A startup probe now gates both
  liveness and readiness in the single-node-zone and DPU-host DaemonSets,
  allowing about 30 minutes before a restart, and the CNI socket check is
  given eight seconds to answer within a ten-second probe.
- **DPUService values lost in an embedded install:** Helm passes nothing but
  `global` down to a dependency, so the `serviceDaemonSet` values DPF writes
  at the root of the chart it installs reached the DPU DaemonSet only when a
  DPUService installed this chart directly. An umbrella chart embedding it is
  the DPUService root instead, and the DaemonSet lost the node selector, the
  update strategy, the resources, and the DPF pod labels — including the
  `svc.dpu.nvidia.com/service` label the DPUService controller matches on for
  privileged pod enforcement. The merge moved into an
  `ovn-kubernetes.dpuServiceDaemonSet` helper that any ancestor can call, with
  the DaemonSet still rendered exactly once.

## [2.4.6]

Changes since 2.4.5 on `release-2.4`. The upstream baseline moves from
`release-1.4` at commit
[`de1098a8d5e9b0a66f9b99fa954e84bdd98827d3`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/de1098a8d5e9b0a66f9b99fa954e84bdd98827d3)
to `release-1.4` at commit
[`e76d1e4168015d150bd0eb78e64bb0652396ce32`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/e76d1e4168015d150bd0eb78e64bb0652396ce32),
which carries no upstream tag. The three commits in that window carry the node
chassis ownership work below, written for this distribution and taken upstream
first, so it reaches this tree in its upstream form.

### Removals

- **The DPU management representor keeps its native name:** In DPU mode the
  cluster default network renamed its management VF representor to
  `ovn-k8s-mp0` before attaching it to the integration bridge. That name is
  already the host-side management netdevice's, and it collides outright with
  another OVN-Kubernetes instance sharing the same OVS database. The
  representor now keeps its discovered name and is tied to the host interface
  through external IDs, as UDN management representors already were. A node
  upgrading from an earlier release has the rename undone: the native name is
  recovered from the saved external ID, or from the link alias when the OVS
  row is already gone, and setup fails rather than reattaching a colliding
  name.
- **Node chassis cleanup is no longer deferred:** Node teardown again removes
  the node-owned chassis and its template variables, as upstream does, instead
  of leaving them to periodic cleanup. The deferral existed for a DPU
  deployment that no longer uses them.

### Networking and IP management

- **Two OVN-Kubernetes stacks on one Open vSwitch:** A stack named with
  `OVN_INSTANCE_ID` can now share a node's `Open_vSwitch` database with
  another OVN stack. Its chassis name is derived as
  `<instance-id>-<node-name>`, its OVN external IDs are scoped to that
  chassis, and it takes a per-instance integration bridge and conntrack zone
  range. Run, log, and local database files are isolated per chassis, as are
  the readiness and `appctl` socket paths, and the encapsulation IP can be
  derived from a configured VTEP interface. The unnamed instance keeps the
  legacy names and directories.
- **Gateway bridges claimed by owner:** Two gateway devices can resolve to the
  same OVS bridge, letting one instance overwrite the other's configuration
  and OpenFlow flows. A bridge now carries an `ovn-k8s-gateway-owner` external
  ID, and a claim is rejected when another chassis owns the bridge, when
  another instance's bridge mapping names it, or when the bridge shows OVN
  patch ports but no ownership evidence. Validation and the claim happen in
  one OVSDB transaction, so a rejected claim leaves nothing behind, and an
  upgrade adopts an unmarked bridge that the instance's own mappings name.
- **OVS port cleanup reaching other instances' ports:** Management-port
  synchronization and the stale-port health check searched the whole shared
  OVS database, so either could delete a port belonging to another stack. Both
  are now scoped to the configured integration bridge. The sweep also
  recognises a primary UDN management port, by canonical name for an internal
  interface and by management-port external ID for a representor, which it
  previously deleted when the interface reported `ofport=-1`.
- **Uplink discovery resolving a peer's bridge:** A DPU sharing OVS with a
  second OVN instance could find a host representor on the peer's integration
  bridge and, if that bridge also had a candidate physical uplink, report it as
  resolved. Discovery now reads the local integration bridge assignments once
  per attempt, excludes those bridges, and reconciles existing UplinkStates
  when the assignments change.
- **Conntrack zones overlapping the gateway block:** An explicit
  `--ct-zone-range` could overlap the zones the gateway OpenFlow rules use,
  from the conntrack zone through the reassembly zone at base + 5. Both
  ovnkube configuration loading and the `ovn-controller` entrypoint now reject
  such a range, naming the conflicting block, and reject a gateway block that
  runs past the 16-bit zone space.

### Security and hardening

- **Duplicate chassis IDs overwriting an established chassis:** A node could
  claim a chassis ID already in use and take over its encapsulation endpoints,
  breaking traffic to the original node. First assignments on `nodes/status`
  are now checked for an empty or duplicate ID, reconciliation honours the
  owner recorded in the Southbound DB rather than the informer index, and
  inserts, updates, and deletes are guarded so a concurrent write cannot
  invalidate the check. Adopting a chassis verifies the local OVS system ID,
  and a renamed node confirms through the API that the previous owner is gone.
- **DPU hosts given their own node certificates:** The host agent now
  authenticates as `system:ovn-node-dpu-host:<node>` in the
  `system:ovn-node-dpu-hosts` group, bootstrapping with the kubelet and
  renewing with its own certificate. Its writes are limited to the host-side
  annotations and primary MAC label of its own Node, connection details on
  pods scheduled there, and its own UplinkStates; connection status stays
  reserved for the DPU.
- **A DPU bound to its host by hardware serial:** The host publishes the
  serial of its attached DPU, read once at startup from the PCI Vital Product
  Data of its gateway interface, as `k8s.ovn.org/dpu-serial` on its own Node.
  Only that host's certificate may set, replace, or remove it, enforced by a
  ValidatingAdmissionPolicy as well as the webhook, so `--extra-allowed-user`
  does not grant it. Publication is off by default, behind
  `ovnkube-node-dpu-host.publishDPUSerial`.
- **Remote DPU workloads restricted to the host they are attached to:** A DPU
  in the configured `global.dpuWorkloadGroup` must present exactly one
  authenticated `k8s.ovn.org/dpu-serial` matching the serial published on the
  Node it writes to — the stored Node for a Node update, the Node its pod is
  scheduled on for a pod update, and the named host for an UplinkState or a
  health Lease. Each resource has its own fail-closed `/dpu/...` webhook
  route, so a request the API server cannot deliver is rejected rather than
  admitted, and each DPU is held to its gateway, chassis, and networking
  annotations, pod connection status, and the network entries it owns.
- **DPU and DPU-host service accounts split:** The DPU agent runs as
  `ovn-node-dpu` in the DPU cluster and the host agent stays
  `ovn-node-dpu-host`, with their roles separated accordingly. The DPU agent
  talks to the host API server, so the automatic mount of its local
  service-account token is disabled and the host credentials are used for
  cleanup too. DPU-host read access to NetworkAttachmentDefinitions is now
  granted only to deployments that enable network segmentation, route
  advertisements, or no-overlay managed routing.
- **Unsupported features recorded:** `SECURITY.md` now lists the features this
  distribution does not support, so a vulnerability report against one is
  handled as such rather than as a release blocker.

### Observability

- **Log growth alerts firing on shrinking files:** The log file size alerts
  were written as a `rate` over a gauge, so a rotation that shrank the file
  read as a counter reset. They now use `delta`, with rule tests covering
  growth, recovery, and shrinkage.
- **Repeated namespace-wide qdisc dumps:** Older kernels dump every device
  even when the request names one link, so one dump per OVS interface was
  expensive on a busy node. Ingress qdiscs are counted once per collection and
  each eligible interface is looked up in that snapshot; an incomplete dump or
  an unresolvable link still reports an unknown value.
- **Default log volume:** The chart now runs the controller at `V4`, and the
  per-pod UDN lifecycle messages move to `V6`.

### Deployment and images

- **Chart values for a shared OVS node:** `ovnInstanceID`, `ovnBridgeName`,
  `ovnDatapathType`, `ctZoneRange`, and `ovnVtepIface` configure a named
  instance in the single-node-zone chart, with `ctZoneRange` required at
  render time once `ovnInstanceID` is set. `global.conntrackZone` exposes the
  base zone for the gateway OpenFlow rules, which is distinct from the
  ovn-controller allocation range that `ctZoneRange` governs.
- **HTTP/2 can be turned off:** `global.disableHTTP2` disables HTTP/2 in the
  ovnkube-cluster-manager and ovnkube-controller Kubernetes clients.
- **Shared OVS operations documented:** The developer documentation now covers
  the DPU-first upgrade order, how to verify representor migration before
  adding the named full-mode stack, the features that have to stay disabled on
  each stack, and how to find and correct a bridge mapping that conflicts with
  a peer gateway bridge.

## [2.4.5]

Changes since 2.4.4 on `release-2.4`. The upstream baseline moves from
`release-1.4` at commit
[`0ae378849bed8dc1265168e26925f8522221fc75`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/0ae378849bed8dc1265168e26925f8522221fc75)
to `release-1.4` at commit
[`de1098a8d5e9b0a66f9b99fa954e84bdd98827d3`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/de1098a8d5e9b0a66f9b99fa954e84bdd98827d3),
which carries no upstream tag. Of the 42 commits in that window, some are
NVIDIA changes this tree already carried and upstream has since taken; the
rest arrive here for the first time and are described below alongside the
changes made directly on `release-2.4`.

### Removals

- **KubeVirt live migration handling, now off by default:** A live migration
  is recognised from pod labels and annotations alone, so anyone able to
  create pods in a namespace can present a pod as the migration target of a
  VM in that namespace. The new `--disable-kubevirt-live-migration` turns
  that handling off on every network, and both it and the chart value
  `global.disableKubevirtLiveMigration` now default to on. KubeVirt still
  migrates VMs; their pods are handled as ordinary pods, so they do not keep
  connectivity across a migration and keep their addresses only when those
  come from an IPAMClaim.
- **DC-wide SNAT exemptions on the cluster default network:** The configured
  DC-wide overlay subnets are now exempted from SNAT only on primary layer3
  CUDNs that use no-overlay transport with outbound SNAT enabled. The cluster
  default network no longer takes them, and stays SNATed when its own
  outbound SNAT is on.
- **Secrets read access in the node roles:** `ovn-node-specific-roles` and
  `ovn-node-dpu-host-specific-roles` let node credentials get, list, and
  watch every Secret in the namespace. With `ovnkube-identity` enabled the
  first is bound to `system:ovn-nodes`, so one compromised node could read
  the webhook private key and the image pull secret and work around the
  per-node restrictions the webhook exists to enforce. The grant was there
  for the NetworkProbe controller, which no longer runs on the node, and
  nothing on the node reads Secrets through the API any more. The removal
  also applies to the groups in `global.ovnNodeExtraGroups`.

### Networking and IP management

- **Pod IP reservations lost across cleanup retries:** Track IP ownership
  through allocation, startup recovery, and release, keying an ordinary pod's
  reservation by network attachment and pod UID, so a cleanup that retries
  cannot release an address another pod has taken in the meantime. Shared
  ownership is kept for live-migratable VMs and persistent IP claims.
- **NetworkQoS rules OVN refused:** A classifier with ports but no
  destination produced the match `<source> &&  && tcp`, and an `ipBlock`
  whose `cidr` was a single IPv6 address was matched on `ip4.dst`. OVN
  rejects both, so the rule went unenforced while the NetworkQoS reported
  ready.
- **NetworkQoS status hid a failing zone:** The summary shown by
  `kubectl get networkqoses` was derived from the text of the zone conditions
  and looked for a message no zone writes, so an object a zone could not
  program kept reporting `NetworkQoS Destinations applied`. It now reports
  `NetworkQoS Destinations not correctly applied` while any `Ready-In-Zone`
  condition is false.
- **Overlapping-subnet check panic:** `SubnetOverlapCheck` removed entries
  from the list it was iterating over, which could panic the process.

### Security and hardening

- **Node transit switch port address spoofing:** Anyone with Node write
  access, a kubelet on its own Node included, could point
  `k8s.ovn.org/node-transit-switch-port-ifaddr` at another node's address,
  and other zones would then program it for both nodes and misdeliver the
  traffic. Only cluster-manager allocates the annotation, so only
  cluster-manager may now change it, as for the node ID it derives from.
- **Hand-written NADs claiming reserved network names:** A new NAD admission
  webhook, enabled by `global.secureNADNames`, rejects a hand-written
  NetworkAttachmentDefinition whose network name starts with `cluster_udn_`
  or is of the form `<namespace>_<name>` for a namespace other than its own,
  so a NAD can no longer attach to someone else's UDN. Cluster-manager writes
  skip the webhook, as do configurations that cannot be ovn-kubernetes'.
- **CUDN ownership checked by name, not just owner reference:** The
  RouteAdvertisements controller trusted the owner reference on a NAD, which
  can be forged. It now also requires the NAD name to match the CUDN, which
  together with the NAD webhook admits only cluster-manager-written NADs. A
  RouteAdvertisements reconcile missed on a network name annotation change is
  fixed along with it.
- **`pod-networks` unchecked on layer2 and localnet UDNs:** Pod admission
  predates UDNs and validated the annotation only for the default network, so
  a compromised node could take the addresses of pods on a layer2 or localnet
  UDN. The owner check now covers those topologies too.
- **Identity webhook bootstrap skip widened by a label:** The
  `skip-ovnkube-identity-self-pods` match condition recognised identity pods
  by a label, which a compromised node can set. It now matches on the service
  account, which cannot be changed on an existing pod, and never skips
  requests from `system:ovn-node` credentials.
- **`open-default-ports` null entry crashed every node:** A null list item in
  `k8s.ovn.org/open-default-ports`, as in `[null]`, decoded to a nil port that
  validation then dereferenced, so anyone able to annotate a primary UDN pod
  could panic `ovnkube-controller` on every node and keep it crashing across
  restarts. Such an entry is now a parse error, handled like any other invalid
  value of the annotation.
- **CRD validation of values copied into OVN matches:** The NetworkQoS port
  protocol and `ipBlock`, and the EgressFirewall rule type and protocol, were
  guarded by patterns loose enough to admit values such as `TCP || ip4`. They
  are now enums, and `ipBlock.cidr` and its exceptions must be a CIDR or an IP
  address, with a classifier bounded to 100 destinations and an `ipBlock` to
  25 exceptions. Stored objects are untouched: CRD validation ratcheting keeps
  admitting updates that leave their egress rules unchanged.
- **Trust boundary documentation:** `SECURITY.md` and the infrastructure
  security controls documentation now state that this release ships with
  `ovnkube-identity` disabled, give the Helm settings that enable it on
  non-DPU deployments, treat DPU-only credentials as part of the trusted DPU
  domain, and record that managed deployments reserve NAD and CUDN writes for
  cluster administrators.

### Deployment and images

- **`ovnkube-init` built a program out of node-written values:** The DPU
  gateway subnet and next hop were computed by Python source assembled from
  the `host-cidrs` annotation and the node's `InternalIP`, both written by
  that node. Both are now passed as arguments to a fixed program, and the
  expansions around it are quoted. Valid input gives the same result; input
  that does not parse still exits 1, now without a Python traceback.

## [2.4.4]

Changes since 2.4.3 on `release-2.4`. The upstream baseline moves from
`release-1.4` at commit
[`d6fb77aaf7f643e5c7b8ae6b1ba595645def1b08`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/d6fb77aaf7f643e5c7b8ae6b1ba595645def1b08)
to `release-1.4` at commit
[`0ae378849bed8dc1265168e26925f8522221fc75`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/0ae378849bed8dc1265168e26925f8522221fc75),
which carries no upstream tag. All 17 commits in that window are NVIDIA changes
this tree already carried and upstream has since taken, so the only content the
merge adds here is the Uplink readiness fix below.

### Networking and IP management

- **UDN gateway programmed before its subnet was allocated:** Read the current
  Node from the informer cache while programming a UDN gateway, rather than
  holding the Node the attempt started with, so a setup that ran ahead of
  subnet allocation sees the assignment on retry instead of retrying forever
  against a Node that has none. The allocation read at the start of an attempt
  is reused throughout it, so one attempt cannot straddle two allocations.
- **Uplink and CUDN readiness lost to cache lag:** An interface change
  publishes `Ready=False` on the Uplink and `UplinksReady=False` on its CUDNs,
  and the resolved `UplinkState` can arrive before the informer sees that
  write. Reconciliation then read the stale `True` still in cache and skipped
  restoring it in the API, and the delayed `False` event was discarded as
  status-only, leaving both not ready indefinitely even though gateway
  programming and egress worked. Changes to those two conditions now trigger
  another readiness evaluation; conditions owned by other controllers are still
  ignored.

### Security and hardening

- **Network policy handlers outliving their controller:** Stopping a UDN
  network controller left the local pod handler of every network policy
  running. Those handlers kept editing the default deny port groups, which the
  next controller for the same network recreates under the same names, so a pod
  could end up outside ingress deny while a policy still selected it. Stop now
  marks every policy deleted and removes its handlers, after waiting for policy
  adds and deletes already in flight, across layer3, layer2, and localnet, and
  on a failed `Start`.

### Observability

- **ovn-controller dashboard:** Remove the ofctrl seqno update panels. They
  were added by mistake and query metrics that do not exist, so they only ever
  rendered empty.

## [2.4.3]

Changes since 2.4.2 on `release-2.4`. The upstream baseline moves for the first
time in this series, from `release-1.4` at tag `v1.4.0` to `release-1.4` at
commit
[`d6fb77aaf7f643e5c7b8ae6b1ba595645def1b08`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/d6fb77aaf7f643e5c7b8ae6b1ba595645def1b08),
which carries no upstream tag. That merge brings the 69 commits made on
`release-1.4` after `v1.4.0`; the entries below describe the NVIDIA changes
only.

### Removals

- **Pod-controlled skip-IPAM:** Remove the remaining pod-driven skip-IPAM
  support, completing the removal of the pod-writable port security surface
  that took `k8s.ovn.org/port-security-info` and
  `k8s.ovn.org/skip-spoofchk-on-networks` in 2.4.1.
- **`ovnkube` pod `update` permission:** Drop the `update` verb on pods from
  the `ovnkube` RBAC. The NVIDIA-specific `k8s.ovn.org/nodeName` label is
  written through the `pods/status` subresource instead, and the admission
  policy is relaxed so a node may still set that label on its own pods.
- **`NET_ADMIN` on the OVN database containers:** `nb-ovsdb` and `sb-ovsdb`
  serve only unix sockets, so the `securityContext` granting them `NET_ADMIN`
  is dropped from the `ovnkube-single-node-zone` and
  `ovnkube-single-node-zone-dpu` charts. The containers still run as root,
  which `ovnkube.sh` needs for the `setpriv` call that hands `ovsdb-server` to
  the `ovs` user.

### Networking and IP management

- **Uplink bridge deleted under an active CUDN:** An admin deleting an Uplink
  OVS bridge no longer restarts `ovnkube-node` on every node running a CUDN on
  it. The periodic port check skips a bridge gone from OVSDB, network cleanup
  treats a vanished bridge as already cleaned up and deregisters it, masquerade
  neighbour cleanup tolerates the missing link, and discovery now re-runs on
  OVSDB bridge additions and deletions so `UplinkState` stops reporting a
  bridge that no longer exists.
- **Uplink default gateway changes:** Update the next hops and managed default
  routes of the families that changed instead of tearing down and rebuilding
  the whole gateway. The rebuild released the gateway interface from the
  network VRF and enslaved it again, which under VRF-Lite dropped the BGP
  session running over it and looped at the pace of the BGP reconnect.
- **Uplink VF recovery:** Recover the downstream uplink VF before resolving
  `UplinkState`, so a CUDN teardown that took the VF down no longer leaves
  gateway resolution failing ahead of the helper that raises it.
- **Stale `UplinkState`s of deleted nodes:** Cluster-manager deletes them on
  the Node delete event rather than only during its initial sync. Their owner
  is the Uplink rather than the Node, so garbage collection does not remove
  them and they used to accumulate until the next restart.
- **Stale localnet port:** Remove any other localnet port on the external
  switch in the same transaction that creates the current one, so a changed
  interface ID no longer leaves two.
- **Localnet bridge mappings:** Clear `ovn-bridge-mappings` when the last
  mapping is removed, by deleting the `external_ids` key rather than setting an
  empty map, which `ovs-vsctl` rejects. Cleanup previously reported success
  while `ovn-controller` kept a patch port for a network that was gone.
  Mappings are also preserved across node shutdown.
- **Localnet pod ports across restart:** The startup pod sync no longer deletes
  the port of every local pod on a localnet network with subnets or DHCP, where
  the annotation is written by the cluster manager or the CNI rather than by
  the sync itself. Those pods lost their datapath until the recreated port was
  bound.
- **VRF route tracking:** Replace a tracked route carrying the same
  destination, table, and metric instead of appending to the VRF cache. A
  default route via a new gateway used to leave the old one tracked, so each
  sync re-applied both and flipped the kernel default.
- **EVPN VTEP reconcile:** A fast CUDN create-then-delete no longer loses the
  VTEP reconcile to workqueue coalescing, which could leave a VTEP stuck in its
  last condition or blocked on its finalizer. The racy side cache is replaced
  by an optional `OnDelete` hook on the shared controller framework, which
  delivers the deleted object itself.
- **RouteAdvertisements partial failures:** Isolate per-node and per-template
  failures so one failing node no longer withdraws the advertisements of
  healthy ones, and publish `Accepted` and `Degraded` through the existing
  condition gauge.
- **Managed BGP self-peer filtering:** Filter self-peers out of the managed
  full-mesh template using node `InternalIP`s, the same addresses used to
  populate its neighbors, and reconcile node address changes. Missing
  `InternalIP`s now return a retryable error that preserves the existing
  configuration instead of entering pending cleanup.
- **RouteAdvertisements reconcile scope:** Index NADs by the advertisements
  they reference so an event reconciles only the networks that can be affected
  by it, rather than re-evaluating every running network. The node NAD informer
  is also initialised whenever route advertisements are enabled, which the node
  previously dereferenced as nil when segmentation and DPU mode were both off.
- **CUDN NAD tracking and deletion:** Track a NAD as soon as it is created, and
  record its namespace before the create request is sent, so a CUDN deleted
  after a partially failed or timed-out sync still releases its NADs and drops
  its finalizer instead of leaving the network controller running. Deletions
  blocked on a network still in use are paced by the controller's exponential
  limiter rather than retried about ten times a second.
- **NetworkQoS event handling:** Skip pod and namespace events while no policy
  exists and skip host-network pods, seed the label and IP caches when the
  first policy appears, handle deletion tombstones and namespaces that vanish
  before a queued pod event is processed, version the cached history across
  policy lifetimes so a stale snapshot cannot be trusted, and release informer
  handlers on controller shutdown.
- **Gateway MTU support change:** Resync the cluster router port as well as the
  gateway router when `k8s.ovn.org/gateway-mtu-support` changes. The stale
  `options:gateway_mtu` left behind broke hardware offload.
- **VFIO DHCP:** Address the temporary netdev by ifindex rather than by name
  throughout the localnet VFIO DHCP exchange, since udev can rename it mid-way
  and fail the CNI ADD. A failed rebind to `vfio-pci` no longer leaves a host
  interface up on the VM's network.
- **DPU host node lifecycle:** `ovnkube-node` in DPU mode exits when the Node
  object it manages is deleted, rather than continuing to serve a node that no
  longer exists, and `ovnkube.sh` re-resolves the DPU's host node on container
  restart so a host reprovisioned under a new name is picked up instead of the
  stale one cached by the init container.
- **No-overlay DC-wide SNAT exemptions:** Preserve source addresses for
  configured DC-wide overlay subnets in DPU no-overlay deployments, kept in
  step with the LaunchLayer subnet configuration.

### Security and hardening

- **VTEP advertisement validation:** Validate VTEP addresses and detect
  conflicting claims across RouteAdvertisements sharing an underlay, so a
  malformed or conflicting node annotation can no longer advertise incorrect
  reachability and blackhole traffic meant for another node. A unique
  established advertiser is preserved, rejected node configurations are
  withdrawn, and unmanaged annotations are repaired regardless of field
  manager.
- **Management port security:** Pass `OVNKUBE_SECURE_MGMT_PORT` to
  `ovnkube-node`, enabled by default.
- **Leader election identity:** Key the lease on the pod UID rather than the
  node name. client-go treats a lease whose holder matches its own identity as
  already won, so a replacement pod scheduled onto the same node inherited a
  lease the outgoing process still held and both ran as leader until the old
  renew deadline expired.
- **Dependency and toolchain CVEs:** Build with Go 1.26.10 and then 1.26.11,
  for the `crypto/x509` fix for CVE-2026-111943 and the standard library fix
  for CVE-2026-97043. Raise `go-jose/v4` to v4.1.6 (CVE-2026-116585,
  CVE-2026-116586, CVE-2026-116587), `golang.org/x/net` to v0.62.0
  (CVE-2026-78661, CVE-2026-97045), and `klauspost/compress` to v1.20.4.

### Observability

- **Per-cluster alert isolation:** Add `global.clusterLabel`, defaulting to
  `cluster`, and include it in the aggregation and join clauses of the 16 alert
  rules that previously merged series from different clusters when several
  clusters forward metrics to one store. `OvnKubeClusterManagerNotRunning` no
  longer uses `absent()`, which only fired when no cluster had a cluster
  manager, and `OvnControllerGeneveTunnelCountIsLow` compares each node against
  its own cluster's node count. The dashboards take the same label, and
  `dashboard.clusterLabel.discoveryMetric` is flattened to
  `dashboard.clusterDiscoveryMetric`.
- **Pod creation latency alert:** Correct the comparison order of
  `OvnKubeIncreaseInPodCreationLatencyP100` so a rising latency fires it, and
  reduce the pending duration below the comparison window.
- **Dashboards and rule configuration:** Fix the `ovsdb-server` CPU panel unit
  and the NOT READY and UNAVAILABLE colours, and declare
  `rules.ovsNoOffloadIntraNodeBytes.filter` in `values.yaml`, which the
  template requires but neither the values nor the README documented.
- **Interconnect log volume:** Move the six loudest interconnect log sites to
  `V(6)`.

### Deployment and images

- **Readiness and liveness probes:** Bound every check in the `ovnkube-node`
  readiness script so a blackholed API VIP or resolver is reported by name
  instead of as a generic `command timed out`, honour `METRICS_IP` the way
  `ovnkube.sh` does when choosing the metrics address, and fix the IPv6
  bracketing that `ncat` and `curl` want in opposite forms, which made the
  probe unpassable on an IPv6 cluster. `timeoutSeconds` rises to 15 in the two
  charts that run the script, and the liveness script's CNI socket check gains
  a 3s limit.
- **OVN database persistence:** Mount the shared OVN DB volume at
  `/var/lib/ovn` for the NB and SB containers, so the database files survive
  container restarts and stay visible to `ovnkube-controller`.
- **DPU chart namespace:** Set `OVN_KUBERNETES_NAMESPACE` on the
  `ovnkube-node-dpu-host` and `ovnkube-node-dpu` charts. Neither did, so
  installing the host cluster into any namespace other than `ovn-kubernetes`
  left `ovnkube` writing its lease where its service account has no
  permissions — fatal on the host side, and a silent renewal failure on the
  DPU side that drove the node `NotReady`. Both default to `ovn-kubernetes`, so
  existing deployments are unaffected.
- **Subchart selection:** Select each component with `condition: tags.<name>`
  rather than the `dependencies[].tags` field, which Helm resolves only against
  the release-root `tags` map. The value names and defaults are unchanged and
  standalone installs are unaffected, but an umbrella chart passing root-level
  tags has to move them under the `ovn-kubernetes` key. Every tag is now
  required by `values.schema.json`, since an absent condition path leaves a
  dependency enabled.
- **Image digests:** Set all fourteen `image.sha256` entries to the digest the
  registry reports for the tag the chart ships. The 2.4.0, 2.4.1, and 2.4.2
  cuts each repointed `image.tag` and left the digest untouched, so installs
  setting `global.useImageDigest` pulled a digest belonging to another tag.
- **Chart package contents:** Drop `SECURITY.md`, the internal security triage
  metadata, and maintainer scripts from the packaged chart, and remove the
  dangling OVS D-Bus mount no container used.
- **Node initialisation:** Install `python3`, which `ovnkube-init.sh` needs to
  compute DPU network and gateway addresses, and derive a `/31` gateway from
  the node IP rather than from the network address, which is the gateway only
  when the node holds the odd address of the pair.
- **Generated chart files:** Bring `values.schema.json` back in step with its
  generator, teaching it to carry element types for lists whose default is
  empty, and regenerate `README-deployment.md`.

## [2.4.2]

Changes since 2.4.1 on `release-2.4`. The upstream baseline is unchanged —
`release-1.4` at tag `v1.4.0`, commit
[`d6a3812d1bc1c36bf24c7eda0e86e9b13d84907d`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/d6a3812d1bc1c36bf24c7eda0e86e9b13d84907d).

### Networking and IP management

- **Opt-in pod `hostPort` support:** Watch local pods in `ovnkube-node` and
  reconcile native nftables `hostPort` rules for the default primary network,
  on full nodes running a shared gateway. The feature is disabled by default so
  that ownership of the rules, between the container runtime and the CNI plugin,
  stays an explicit operator choice. Includes lifecycle and UDP conntrack
  cleanup, and is wired through configuration, Helm, and node startup.

### Security and hardening

- **Node subnet annotation ownership:** Ship a `ValidatingAdmissionPolicy` that
  restricts `k8s.ovn.org/node-subnets` to the `ovnkube-cluster-manager` service
  account, so a node credential able to write its own annotations can no longer
  reassign the pod subnet the cluster manager allocated to it.
- **Hybrid overlay subnet annotation ownership:** Extend that policy to
  `k8s.ovn.org/hybrid-overlay-node-subnet` when hybrid overlay is enabled.
  `global.hybridOverlaySubnetWriters` grants additional writers for deployments
  where another controller owns the annotation.
- **Restored subnet size validation:** Accept a restored node subnet only when
  its prefix length matches the fixed size the allocator manages, rather than
  only checking that the address falls inside the cluster subnet. A subnet
  annotation carrying a wider or narrower prefix is now ignored instead of
  being marked allocated.
- **Cross-network IPAMClaim reuse:** Prevent a pod from using an `IPAMClaim`
  that belongs to a different network, which could otherwise produce duplicate
  IP assignments and the connectivity failures that follow.
- **Cross-namespace IPAMClaim reuse:** Prevent a pod from using another
  namespace's `IPAMClaim`, even when both namespaces attach to the same
  network, keeping persistent IP allocations inside a namespace boundary.
- **Observability dependency CVEs:** Bump the `obs-as-code` Go modules.

### Deployment and images

- **Configurable ovnkube-control-plane resources:** Replace the hardcoded 100m
  CPU and 300Mi memory requests on the `ovnkube-cluster-manager` container with
  an `ovnkubeControlPlane.resources` value, defaulted to those same requests.
  Note that the container now also carries 2 CPU and 3Gi limits it previously
  ran without.

## [2.4.1]

Changes since 2.4.0 on `release-2.4`. The upstream baseline is unchanged —
`release-1.4` at tag `v1.4.0`, commit
[`d6a3812d1bc1c36bf24c7eda0e86e9b13d84907d`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/d6a3812d1bc1c36bf24c7eda0e86e9b13d84907d).

### Removals

- **`k8s.ovn.org/port-security-info` annotation:** Remove the annotation that
  let a pod write arbitrary extra IPs into the `port_security` column of its
  own logical switch port, which allowed any workload able to edit its own
  annotations to widen the source addresses OVN accepted from it. Skip-IPAM
  ports keep MAC-only port security.
- **`k8s.ovn.org/skip-spoofchk-on-networks` annotation:** Remove the annotation
  that let a pod disable port security outright on its own logical switch
  ports. Port security is now set unconditionally on pod LSPs.
- **firewalld support:** Stop reconciling endpoint slices to configure host
  firewall rules through `firewall-cmd`.

### Security and hardening

- **RouteAdvertisements network values:** Validate the route targets, VNIs, and
  VRF names of selected networks before writing them into generated
  `FRRConfiguration`s, so a value carrying a newline or extra tokens can no
  longer inject FRR configuration lines onto nodes.
- **RouteAdvertisements neighbor keys:** Validate each neighbor address or
  interface name read from the source `FRRConfiguration`, rejecting the whole
  RouteAdvertisements when one fails.
- **RouteAdvertisements target VRF:** Validate the target VRF once before any
  router is matched, requiring a Linux interface name when set and not `auto`.
- **Stale FRR config on rejected input:** Delete `FRRConfiguration`s generated
  before input validation existed when validation now fails, so a rejected
  value cannot keep advertising networks after an upgrade.
- **CNI device info file:** Accept `runtimeConfig.CNIDeviceInfoFile` only as a
  regular file under `/var/run/k8s.cni.cncf.io/devinfo`, and stop returning the
  JSON parse error, which could surface file content in pod events.
- **Bearer token redaction:** Redact the Kubernetes token from the parsed
  config logged at default verbosity, which previously printed a token set
  inline in the config file verbatim.
- **Seccomp profile:** Set `RuntimeDefault` at the pod `securityContext` level
  for `ovnkube-control-plane` and `ovnkube-single-node-zone`.
- **Kubernetes APT key verification:** Check the downloaded key against the
  expected fingerprint before creating the trusted keyring in NVIDIA image
  builds, rejecting mismatched keys before adding the repository.
- **Dependency CVEs:** Raise `golang.org/x/net` to v0.60.0 and build with Go
  1.26.9, addressing the HTTP/2 flow-control double refund (CVE-2026-78663)
  and the `net/http` CONNECT fix (CVE-2026-94439). Bump the observability
  chart's crypto modules for the same class of finding.

### Networking and IP management

- **NetworkQoS ipBlock:** Build the OVN QoS match from parsed `cidr` and
  `except` values rather than splicing them in verbatim, and mark the
  NetworkQoS `NotReady` when a value is not an IP or CIDR.

### Deployment and images

- **Configurable ovnkube-node resources:** Replace the hardcoded 100m CPU and
  300Mi memory requests on each container of the `ovnkube-single-node-zone`
  daemonset with per-container `resources` values, defaulted to each
  container's own footprint. Note that the containers now also carry CPU and
  memory limits they previously ran without.
- **DOCA release pinning:** Pin the DOCA repository to 3.5.0 rather than
  following `latest`, and default the OVS packages to revision 3.5.0052-1
  while still honouring `OVS_VER`.
- **Third-party licenses in the NVIDIA image:** Copy the checked-in notices
  into the final runtime stage, matching the standard Ubuntu image.

## [2.4.0]

Changes in downstream `release-2.4` compared with upstream `release-1.4` at
tag `v1.4.0`, commit
[`d6a3812d1bc1c36bf24c7eda0e86e9b13d84907d`](https://github.com/ovn-kubernetes/ovn-kubernetes/commit/d6a3812d1bc1c36bf24c7eda0e86e9b13d84907d).

### Networking and IP management

- **AdminPBR:** Add the `AdminPolicyBasedRoute` API to control routing on
  Layer3 networks using node, namespace, and pod selectors, including support
  for interconnect deployments.
- **IP reservation:** Add the `IPReservation` API to reserve a requested
  number of IPv4 or IPv6 addresses from Layer2 or localnet networks and report
  the reserved addresses in resource status.
- **Variable-size node subnets:** Select IPv4 node subnets from configured
  ranges according to the node's requested pod capacity.
- **Uplink and VRF-Lite extensions:** Discover default gateways from VRF
  routing tables and multipath routes, retry discovery while gateways are
  missing, and preserve eligible interface routes across VRF attachment and
  release. Reconcile active network gateways when Uplink configuration
  changes and report programming results through `UplinkState` conditions.
- **Custom SNAT:** Allow destination-based selection of IPv4 source NAT
  addresses through custom gateway SNAT rules.
- **Local-first service routing:** Add the
  `k8s.ovn.org/prefer-local-with-fallback` service annotation to prefer selected
  local endpoints, such as node-local DNS, and use fallback endpoints when
  matching local endpoints are unavailable.
- **Istio Ambient integration:** Add routing policies for kubelet health
  checks using configurable Istio Ambient SNAT addresses.
- **Localnet bridge mappings:** Manage per-network OVS bridge mappings from
  node-local configuration, including network-name prefix matching and
  compatibility with downstream bridge naming.
- **VM network metadata:** Include network MTU in pod annotations and retain
  directly connected route information for localnet networks, allowing VM
  sidecars to configure guest networking.

### Security, DPU, and runtime integration

- **Management-port protection:** Add optional ingress ACLs that restrict
  direct access to management ports while allowing configured EgressIP
  health checks.
- **DPU device lifecycle:** Reconfigure management ports when host device
  assignments change and resolve VF representors using the host PF's MAC
  address.
- **DPU authentication:** Extend deployment support for token-file
  authentication, including externally issued SPIFFE/SPIRE tokens. Add an
  explicit option to disable Kubernetes API certificate verification for
  deployments without the API server's CA certificate.
- **Kata Containers:** Generate Directly Attachable Network (DAN)
  configuration for VFIO devices, including MAC and IP addresses, MTU, and
  routes.

### Observability

- **OpenTelemetry tracing:** Add optional tracing for pod networking, CNI,
  controller operations, and DPU connection annotations, with OTLP export
  and configurable sampling.
- **Native OVS metrics:** Support collecting native OVS metrics through
  `metrics/show` in interconnect deployments.
- **Observability chart:** Package ServiceMonitors, Prometheus alert rules,
  and Grafana dashboards in a separate `ovn-k8s-observability` Helm chart.

### Deployment

- **Ubuntu image:** Add an Ubuntu-based container image with NVIDIA OVN and
  OVS packages.
- **Helm packaging:** Replace the legacy Helm tree with downstream charts
  under `charts/`, including deployment support for DPU and DPU-host modes.
