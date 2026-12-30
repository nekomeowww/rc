{{/*
Expand the name of the chart.
*/}}
{{- define "rc.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
We truncate at 63 chars because some Kubernetes name fields are limited to this (by the DNS naming spec).
If release name contains chart name it will be used as a full name.
*/}}
{{- define "rc.fullname" -}}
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
{{- define "rc.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels.
*/}}
{{- define "rc.labels" -}}
helm.sh/chart: {{ include "rc.chart" . }}
{{ include "rc.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Controller manager selector labels.
*/}}
{{- define "rc.selectorLabels" -}}
control-plane: controller-manager
app.kubernetes.io/name: {{ include "rc.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
Data Plane Gateway common labels.
*/}}
{{- define "rc.gatewayLabels" -}}
helm.sh/chart: {{ include "rc.chart" . }}
{{ include "rc.gatewaySelectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Data Plane Gateway selector labels.
*/}}
{{- define "rc.gatewaySelectorLabels" -}}
app.kubernetes.io/name: {{ include "rc.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: data-plane-gateway
{{- end }}

{{/*
Create the name of the controller manager ServiceAccount to use.
*/}}
{{- define "rc.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (printf "%s-controller-manager" (include "rc.fullname" .)) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Create the name of the Data Plane Gateway ServiceAccount to use.
*/}}
{{- define "rc.gatewayServiceAccountName" -}}
{{- if .Values.dataPlaneGateway.serviceAccount.create }}
{{- default (printf "%s-data-plane-gateway" (include "rc.fullname" .)) .Values.dataPlaneGateway.serviceAccount.name }}
{{- else }}
{{- default (include "rc.serviceAccountName" .) .Values.dataPlaneGateway.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Name of the hot-reloaded manager ConfigMap.
*/}}
{{- define "rc.configMapName" -}}
{{- default "rc-manager-config" .Values.managerConfig.configMapName }}
{{- end }}

{{/*
Key inside the hot-reloaded manager ConfigMap.
*/}}
{{- define "rc.configMapKey" -}}
{{- default "config.yaml" .Values.managerConfig.configMapKey }}
{{- end }}

{{/*
Controller manager container image reference.
*/}}
{{- define "rc.controllerImage" -}}
{{- $tag := default .Chart.AppVersion .Values.image.tag -}}
{{- printf "%s:%s" .Values.image.repository $tag }}
{{- end }}

{{/*
Data Plane Gateway container image reference (defaults to controller image).
*/}}
{{- define "rc.gatewayImage" -}}
{{- $repo := default .Values.image.repository .Values.dataPlaneGateway.image.repository -}}
{{- $tag := default (default .Chart.AppVersion .Values.image.tag) .Values.dataPlaneGateway.image.tag -}}
{{- printf "%s:%s" $repo $tag }}
{{- end }}

{{/*
rc-node labels.
*/}}
{{- define "rc.rcNodeLabels" -}}
helm.sh/chart: {{ include "rc.chart" . }}
{{ include "rc.rcNodeSelectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
rc-node selector labels.
*/}}
{{- define "rc.rcNodeSelectorLabels" -}}
app.kubernetes.io/name: {{ include "rc.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: rc-node
{{- end }}

{{/*
rc-node name, used for its DaemonSet, ServiceAccount, and RBAC.
*/}}
{{- define "rc.rcNodeName" -}}
{{- printf "%s-node" (include "rc.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
rc.requireRCNodeValues fails the render when the values carry no rcNode
defaults.
NOTICE: `helm upgrade --reuse-values` renders a new chart with only the values
of the old release, so after an upgrade from a release that predates rcNode
`.Values.rcNode.enabled` would fail with a nil pointer, or rc-node would
silently disappear. Templates cannot read the chart's values.yaml (Helm keeps
it out of .Files), so the defaults cannot be filled in here.
*/}}
{{- define "rc.requireRCNodeValues" -}}
{{- if not (hasKey (.Values.rcNode | default dict) "enabled") -}}
{{- fail "rcNode values are missing, usually because `helm upgrade --reuse-values` kept only the values of a release that predates rc-node. Upgrade with --reset-then-reuse-values, or pass your values file with -f, so the chart defaults apply." -}}
{{- end -}}
{{- end }}

{{/*
rc-node image: the rc-kube image unless rcNode.image.reference is set.
*/}}
{{- define "rc.rcNodeImage" -}}
{{- $runtime := (.Values.managerConfig.config | default dict).runtime | default dict -}}
{{- $fallback := printf "ghcr.io/nekomeowww/rc/rc-kube:%s" .Chart.AppVersion -}}
{{- .Values.rcNode.image.reference | default $runtime.rcKubeImage | default $fallback }}
{{- end }}
