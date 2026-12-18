# 2.4.7
- dashboard: pass raw bytes with Grafana's IEC `bytes` unit in the container
  memory timeseries, which divided working-set bytes by 1024³ and then
  formatted the result as decimal GB, understating memory by about 6.87%.
- dashboard: retitle the OVN DB and Host / OVS panels built on
  `unixctl_received` and `unixctl_replied`, which count ovsdb-server
  control-socket commands rather than OVSDB client RPCs, and correct three
  further panel descriptions on the Host / OVS dashboard.

The `dashboard` subchart moves to 2.4.5 for those fixes. The `alert-rule`
subchart is unchanged and stays at 2.4.5.

# 2.4.6
- helm: carry this chart's version with the distribution's, so that a tree
  checked out at `v2.4.6` holds the observability chart of the same number
  and the documentation can name one version for both. The rendered chart is
  unchanged from 2.4.5, and the `alert-rule` and `dashboard` subcharts stay
  at 2.4.5 and 2.4.4 since neither has anything new.

# 2.4.5
- alert-rule: measure database and log file growth with `delta` rather than
  `rate`, so a rotation or truncation that shrinks the file is no longer read
  as a counter reset and no longer suppresses or distorts the alert. Affects
  `OvnNBDBDbSize`, `OvnSBDBDbSize`, `OvsDBdbSize`, and
  `OvnKubeControllerLogFileGrowingTooFast`, whose window and hold are also
  shortened so growth is caught between typical rotations.
- alert-rule: cover growth, recovery, and shrinkage for those four rules with
  component-specific rule tests.

The `dashboard` subchart is unchanged and stays at 2.4.4.

# 2.4.4
- observability: remove invalid ofctrl seqno update panels

# 2.4.3
- alert-rule, dashboard: add `global.clusterLabel`, defaulting to `cluster`,
  and include it in the aggregation and join clauses of the 16 alert rules
  that previously merged series from different clusters when several clusters
  forward metrics to one store. `OvnKubeClusterManagerNotRunning` no longer
  uses `absent()` and `OvnControllerGeneveTunnelCountIsLow` compares each node
  against its own cluster's node count. A shared helper fails the render on an
  empty or invalid label name.
- dashboard: flatten `dashboard.clusterLabel.discoveryMetric` to
  `dashboard.clusterDiscoveryMetric`, and regenerate the dashboard JSON.
- alert-rule: fix the comparison order of
  `OvnKubeIncreaseInPodCreationLatencyP100` so a rising latency fires it, and
  reduce its pending duration below the comparison window.
- dashboard: correct the `ovsdb-server` CPU panel unit and the NOT READY and
  UNAVAILABLE colours.
- helm: select the subcharts with conditions, and add
  `monitoring.metricsPortName`.
- alert-rule: declare `rules.ovsNoOffloadIntraNodeBytes.filter` in
  `values.yaml`, which the template requires when the rule is enabled but
  neither the values nor the README documented.
- docs: use a `<VERSION>` placeholder in the packaging example rather than
  rendering the chart version, which went stale on every bump.
- chore: bump the `obs-as-code` Go modules for the Go 1.26.10 and 1.26.11
  toolchain CVEs, `go-jose`, `golang.org/x/net`, and `klauspost/compress`.
  These affect only the tooling that generates the alert rules and dashboards.

# 2.4.2
- chore: bump the `obs-as-code` Go modules to resolve a CVE, and tidy the module
  files afterwards. The rendered chart is unchanged in this release; the bump
  affects only the tooling that generates the alert rules and dashboards.

# 2.4.1
- chore: bump the crypto modules of the `obs-as-code` generator to resolve a
  CVE. The rendered chart is unchanged in this release; the bump affects the
  tooling that generates the alert rules and dashboards.

# 2.4.0
- Initial release of Helm Chart tracking ovn-kubernetes@release-2.4 branch
