{{- define "forest.labels" -}}
app.kubernetes.io/name: forest
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{- define "forest.security" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: ["ALL"]
{{- end }}

{{- define "forest.image" -}}
{{ .Values.image.repository }}:{{ .Values.image.tag }}
{{- end }}
