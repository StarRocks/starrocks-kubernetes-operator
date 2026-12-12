{{/*
The default service account name to use for the operator.
*/}}
{{- define "operator.serviceAccountName" -}}
{{- default "starrocks" .Values.global.rbac.serviceAccount.name }}
{{- end }}

{{- define "operator.namespace" -}}
{{- default .Release.Namespace .Values.starrocksOperator.namespaceOverride }}
{{- end }}

{{- define "operator.name" -}}
{{- default .Chart.Name .Values.nameOverride -}}
{{- end }}

{{/*
The namespaces watched by the operator, as a comma-separated string. Empty means all namespaces.
starrocksOperator.watchNamespaces is the canonical value, starrocksOperator.watchNamespace is kept for backward
compatibility. Both accept a string, a comma-separated string, or a list.
*/}}
{{- define "operator.watchNamespaces" -}}
{{- $operator := .Values.starrocksOperator -}}
{{- if and $operator.watchNamespaces $operator.watchNamespace -}}
{{- fail "set only one of starrocksOperator.watchNamespaces and starrocksOperator.watchNamespace" -}}
{{- end -}}
{{- $raw := $operator.watchNamespaces | default $operator.watchNamespace -}}
{{- if kindIs "string" $raw -}}
{{- $raw = splitList "," $raw -}}
{{- end -}}
{{- $namespaces := list -}}
{{- range $raw -}}
{{- $ns := . | toString | trim -}}
{{- if and $ns (not (has $ns $namespaces)) -}}
{{- $namespaces = append $namespaces $ns -}}
{{- end -}}
{{- end -}}
{{- join "," $namespaces -}}
{{- end }}
