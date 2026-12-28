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

{{/* Commands run via kubectl exec do not inherit ovnkube.sh's exports. */}}
{{- define "ovnkube-single-node-zone.instanceEnv" -}}
- name: OVN_INSTANCE_ID
  value: {{ default "" .Values.ovnInstanceID | quote }}
{{- with .Values.ovnInstanceID }}
- name: OVN_RUNDIR
  value: /var/run/ovn/{{ . }}
{{- end }}
{{- end }}

{{/* Use explicit OVN sockets so ovs-appctl cannot select a peer via OVS_RUNDIR. */}}
{{- define "ovnkube-single-node-zone.readinessCommand" -}}
- /usr/bin/ovn-kube-util
- readiness-probe
- -t
- {{ .target }}
{{- if .Values.ovnInstanceID }}
- --ovn-run-dir
- /var/run/ovn/{{ .Values.ovnInstanceID }}
{{- if eq .target "ovn-controller" }}
- --ovs-run-dir
- /var/run/openvswitch
{{- end }}
{{- end }}
{{- end }}
