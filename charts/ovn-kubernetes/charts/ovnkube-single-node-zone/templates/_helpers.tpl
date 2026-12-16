{{- /*
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
*/ -}}
{{/*
Expand the name of the chart.
*/}}
{{- define "ovnkube-node.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "ovnkube-node.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Create chart name and version as used by the chart label.
*/}}
{{- define "ovnkube-node.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "ovnkube-node.labels" -}}
helm.sh/chart: {{ include "ovnkube-node.chart" . }}
{{ include "ovnkube-node.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "ovnkube-node.selectorLabels" -}}
app.kubernetes.io/name: {{ include "ovnkube-node.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Match ovnkube.sh's runtime directory derivation. In particular, OVS can override
K8S_NODE with the host node served by this stack. OVN_CHASSIS_NAME is not an input
to ovnkube.sh; OVN_INSTANCE_ID is the only supported instance identity input.
*/}}
{{- define "ovnkube-single-node-zone.readinessCommand" -}}
{{- if .Values.ovnInstanceID -}}
- /bin/bash
- -ec
- |
  sanitize_ovn_node_name() { printf '%s\n' "$1" | sed -E 's/[^A-Za-z0-9_.-]+/-/g; s/^-+//; s/-+$//'; }
  k8s_node=${K8S_NODE:-$(hostname)}
  if [[ ${OVNKUBE_NODE_MODE:-full} == "dpu" ]]; then
    host_node=$(ovs-vsctl --if-exists get Open_vSwitch . external_ids:host-k8s-nodename | tr -d '\"')
    k8s_node=${host_node:-${k8s_node}}
  fi
  chassis_name="${OVN_INSTANCE_ID}-$(sanitize_ovn_node_name "${k8s_node}")"
  exec /usr/bin/ovn-kube-util readiness-probe -t {{ .target }} --ovn-run-dir "/var/run/ovn/${chassis_name}"{{ if eq .target "ovn-controller" }} --ovs-run-dir /var/run/openvswitch{{ end }}
{{- else -}}
- /usr/bin/ovn-kube-util
- readiness-probe
- -t
- {{ .target }}
{{- end -}}
{{- end }}
