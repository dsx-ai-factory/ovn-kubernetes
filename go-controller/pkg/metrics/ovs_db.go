// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package metrics

import (
	"os"

	"github.com/prometheus/client_golang/prometheus"

	"k8s.io/klog/v2"

	"github.com/ovn-kubernetes/ovn-kubernetes/go-controller/pkg/types"
)

// ovs local db coverage/show metrics
var ovsDbCoverageShowMetricsMap = map[string]*metricDetails{
	"hmap_pathological": {
		help: "Registering how many hash map resize calls has been " +
			"made that resulted in copying buckets with 6+ nodes (collision factor)",
	},
	"hmap_expand": {
		help: "Registering how many hash map resizes so far has been made",
	},
	"lockfile_lock": {
		help: "Registering how many expensive file locking has been made",
	},
	"poll_create_node": {
		help: "How many scheduled events to wake up blocking poller (event loop busy factor)",
	},
	"poll_zero_timeout": {
		help: "How many scheduled events were processed without timeout (event loop effectiveness)",
	},
	"seq_change": {
		help: "Registering intensity of new objects creations",
	},
	"pstream_open": {
		help: "Specifies the number of time passive connections " +
			"were opened for the remote peer to connect.",
	},
	"stream_open": {
		help: "Specifies the number of attempts to connect " +
			"to a remote peer (active connection).",
	},
	"unixctl_received": {
		help: "Number of control requests received by ovsdb-server on the unixctl " +
			"control socket (.ctl, e.g. ovs-appctl), not OVSDB client RPCs.",
	},
	"unixctl_replied": {
		help: "Number of control replies sent by ovsdb-server on the unixctl " +
			"control socket (.ctl, e.g. ovs-appctl), not OVSDB client RPCs.",
	},
	"util_xalloc": {
		help: "Registering intensity of memory allocations in OVSDB server",
	},
}

var metricOvsDbSize = prometheus.NewGauge(prometheus.GaugeOpts{
	Namespace: types.MetricOvsNamespace,
	Subsystem: types.MetricOvsSubsystemOvsDB,
	Name:      "db_size",
	Help:      "The size of the database file associated with the OVS DB on each node.",
})

// updateOvsDbSizeMetric updates the OVS DB size metric
func updateOvsDbSizeMetric() {
	dbFile := "/etc/openvswitch/conf.db"
	// container case, /host mountPath
	fileInfo, err := os.Stat("/host/" + dbFile)
	if err != nil {
		// host case
		fileInfo, err = os.Stat(dbFile)
	}
	if err != nil {
		klog.Errorf("Failed to get the OVS DB size :(%v)", err)
	} else {
		metricOvsDbSize.Set(float64(fileInfo.Size()))
	}
}

func RegisterOvsDBMetrics(registry prometheus.Registerer) {
	registry.MustRegister(metricOvsDbSize)
	// Register OVSDB coverage/show metrics with prometheus
	componentCoverageShowMetricsMap[ovsDB] = ovsDbCoverageShowMetricsMap
	registerCoverageShowMetrics(registry, ovsDB, types.MetricOvsNamespace, types.MetricOvsSubsystemOvsDB)
}
