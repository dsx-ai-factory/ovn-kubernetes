{{- /*
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
*/ -}}
{{/*
Render the ovnkube-single-node-zone-dpu DaemonSet with the DPUService serviceDaemonSet
values applied over the subchart's own defaults.

DPF writes the values it derives from DPUService.spec.serviceDaemonSet at the root of
whichever chart the DPUService installs, and Helm passes nothing but global down to a
dependency. The subchart therefore cannot read them, so it only defines the DaemonSet as a
named template and an ancestor renders it through this helper. Whichever chart is the
DPUService root has to be the one that calls this, because that is the only place DPF's
values exist: ovn-kubernetes itself when a DPUService installs it directly, or the umbrella
chart when ovn-kubernetes is embedded in one.

Arguments:
  context   the calling chart's own context, for Release and Capabilities.
  subchart  the ovnkube-single-node-zone-dpu entry. .Subcharts holds immediate
            dependencies alone, so ovn-kubernetes finds it in its own .Subcharts while an
            umbrella chart reaches one level further, through the .Subcharts of its
            ovn-kubernetes entry. An umbrella caller has to confirm that entry exists
            first: index yields nil for a missing key, and reading a field of nil fails
            the render.
  overrides a list of serviceDaemonSet maps applied over the subchart defaults in order,
            outermost chart last, so the map DPF wrote at the release root always wins.
*/}}
{{- define "ovn-kubernetes.dpuServiceDaemonSet" -}}
{{- $context := .context -}}
{{- $subchart := .subchart -}}
{{- $values := deepCopy $subchart.Values -}}
{{- $serviceDaemonSet := deepCopy ($values.serviceDaemonSet | default dict) -}}
{{- /*
Replace whole keys rather than merging into them: deep merging updateStrategy would, for
example, leave the default rollingUpdate block in place under type: OnDelete, which the
API server rejects.
*/ -}}
{{- range $override := .overrides -}}
{{- range $key, $value := ($override | default dict) -}}
{{- $_ := set $serviceDaemonSet $key (deepCopy $value) -}}
{{- end -}}
{{- end -}}
{{- $_ := set $values "serviceDaemonSet" $serviceDaemonSet -}}
{{- include "ovnkube-single-node-zone-dpu.daemonset" (dict "Values" $values "Release" $context.Release "Chart" $subchart.Chart "Capabilities" $context.Capabilities "Template" $subchart.Template "Files" $subchart.Files) -}}
{{- end -}}
