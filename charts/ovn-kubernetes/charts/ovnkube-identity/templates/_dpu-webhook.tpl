{{- /*
SPDX-FileCopyrightText: Copyright The OVN-Kubernetes Contributors
SPDX-License-Identifier: Apache-2.0
*/ -}}
{{- define "ovnkube-identity.dpuGroupMatch" -}}
{{- with .Values.global.dpuWorkloadGroup -}}
has(request.userInfo.groups) && {{ . | mustToJson }} in request.userInfo.groups
{{- else -}}
false
{{- end -}}
{{- end -}}

{{/* Keep the ordinary and bound routes in the same webhook configuration so
their match conditions change together on an upgrade. */}}
{{- define "ovnkube-identity.boundDPUWebhook" -}}
- name: dpu-{{ .path }}.ovnkube-identity.k8s.io
  clientConfig:
    url: https://localhost:9443/dpu/{{ .path }}
    caBundle: {{ .ca | b64enc | quote }}
  admissionReviewVersions: ["v1"]
  sideEffects: None
  failurePolicy: Fail
  matchConditions:
    - name: bound-dpu-workload
      expression: {{ .match | quote }}
  rules:
    - apiGroups: [{{ .apiGroup | quote }}]
      apiVersions: [{{ .version | quote }}]
      operations: {{ .operations | toJson }}
      resources: {{ .resources | toJson }}
{{- end }}
