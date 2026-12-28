{{/* The name of everything the chart makes: that of the release, with the chart's when it is not in it. */}}
{{- define "spoondrive.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 52 | trimSuffix "-" -}}
{{- else -}}
{{- $name := default .Chart.Name .Values.nameOverride -}}
{{- if contains $name .Release.Name -}}
{{- .Release.Name | trunc 52 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name $name | trunc 52 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{- define "spoondrive.selectorLabels" -}}
app.kubernetes.io/name: {{ default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" | quote }}
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end -}}

{{- define "spoondrive.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "spoondrive.selectorLabels" . }}
app.kubernetes.io/version: {{ .Values.image.tag | default .Chart.AppVersion | trunc 63 | trimSuffix "-" | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{- define "spoondrive.image" -}}
{{- if .Values.image.digest -}}
{{- printf "%s@%s" .Values.image.repository .Values.image.digest -}}
{{- else -}}
{{- printf "%s:%s" .Values.image.repository (.Values.image.tag | default .Chart.AppVersion) -}}
{{- end -}}
{{- end -}}

{{- define "spoondrive.serviceAccountName" -}}
{{- if .Values.serviceAccount.create -}}
{{- default (include "spoondrive.fullname" .) .Values.serviceAccount.name -}}
{{- else -}}
{{- default "default" .Values.serviceAccount.name -}}
{{- end -}}
{{- end -}}

{{/* The name of the volume for a namespace, from a list of the full name and the namespace. A name
that is cut ends with a sum of all of it, so that no two are the same. */}}
{{- define "spoondrive.volume" -}}
{{- $all := join "-" . -}}
{{- if gt (len $all) 63 -}}
{{- $all = printf "%s-%s" ($all | trunc 54 | trimSuffix "-") (sha256sum $all | trunc 8) -}}
{{- end -}}
{{- $all | quote -}}
{{- end -}}

{{/* The number of who may save, or nothing. Helm reads numbers as floating-point ones, and writes large ones as 1e+09. */}}
{{- define "spoondrive.owner" -}}
{{- if kindIs "string" .Values.owner }}{{ .Values.owner }}{{ else }}{{ int64 .Values.owner }}{{ end -}}
{{- end -}}
