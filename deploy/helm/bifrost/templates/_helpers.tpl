{{/* Stable names preserve callback ownership. Install one release per namespace. */}}
{{- define "bifrost.labels" -}}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/name: {{ .name }}
{{- end }}

{{/* Each invocation opens a single, non-overlapping workload down to PodSpec. */}}
{{- define "bifrost.deployment" -}}
apiVersion: apps/v1
kind: Deployment
metadata:
  name: {{ .name }}
spec:
  replicas: 1
  strategy: {type: Recreate}
  selector:
    matchLabels:
      {{- include "bifrost.labels" . | nindent 6 }}
  template:
    metadata:
      labels:
        {{- include "bifrost.labels" . | nindent 8 }}
    spec:
      automountServiceAccountToken: false
      enableServiceLinks: false
      terminationGracePeriodSeconds: {{ .grace | default 60 }}
{{- end }}

{{- define "bifrost.secretEnv" -}}
{{- range $name, $key := .keys }}
- name: {{ $name }}
  valueFrom:
    secretKeyRef:
      name: {{ $.root.Values.existingSecret | quote }}
      key: {{ $key }}
{{- end }}
{{- end }}

{{- define "bifrost.telegramService" -}}
{{- $suffix := .Values.telegramCallbackSuffix | default "" -}}
{{- if $suffix -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]{0,53}[a-z0-9])?$" $suffix) -}}
{{- fail "telegramCallbackSuffix must be a DNS label up to 55 characters" -}}
{{- end -}}
bifrost-{{ $suffix }}
{{- else -}}
bifrost
{{- end -}}
{{- end -}}
