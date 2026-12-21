{{- define "k8s-access-platform.image" -}}
{{- printf "%s:%s" .Values.image.repository (default .Chart.Version .Values.image.tag) }}
{{- end }}

{{- define "k8s-access-platform.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "k8s-access-platform.fullname" -}}
{{- if .Values.fullnameOverride }}{{ .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}{{ .Release.Name | trunc 63 | trimSuffix "-" }}{{ end }}
{{- end }}

{{- define "k8s-access-platform.portalName" -}}
{{- printf "%s-portal" (include "k8s-access-platform.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "k8s-access-platform.gatewayName" -}}
{{- printf "%s-gateway" (include "k8s-access-platform.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "k8s-access-platform.defaultAdminSecretName" -}}
{{- default (printf "%s-default-admin" (include "k8s-access-platform.fullname" .)) .Values.defaultAdmin.existingSecret }}
{{- end }}

{{- define "k8s-access-platform.localRolePrefix" -}}
{{- printf "%s-local:" (include "k8s-access-platform.fullname" .) }}
{{- end }}

{{- define "k8s-access-platform.localBindingPrefix" -}}
{{- printf "%s-local-" (include "k8s-access-platform.fullname" .) }}
{{- end }}

{{- define "k8s-access-platform.localLogReaderRole" -}}
{{- printf "%s-local:log-reader" (include "k8s-access-platform.fullname" .) }}
{{- end }}

{{- define "k8s-access-platform.publicURL" -}}
{{- trimSuffix "/" .Values.publicURL }}
{{- end }}

{{- define "k8s-access-platform.postgresqlFullname" -}}
{{- $global := default dict .Values.global -}}
{{- $full := dig "postgresql" "fullnameOverride" "" $global -}}
{{- $local := dig "fullnameOverride" "" (default dict .Values.postgresql) -}}
{{- if $full }}{{ $full }}
{{- else if $local }}{{ $local }}
{{- else }}
{{- $name := default "postgresql" (dig "nameOverride" "" (default dict .Values.postgresql)) -}}
{{- $release := regexReplaceAll "(-?[^a-z\\d\\-])+-?" (lower .Release.Name) "-" -}}
{{- if contains $name $release }}{{ $release | trunc 63 | trimSuffix "-" }}
{{- else }}{{ printf "%s-%s" $release $name | trunc 63 | trimSuffix "-" }}{{ end }}
{{- end }}
{{- end }}

{{- define "k8s-access-platform.postgresqlSecretName" -}}
{{- $global := default dict .Values.global -}}
{{- $full := dig "postgresql" "auth" "existingSecret" "" $global -}}
{{- $local := dig "auth" "existingSecret" "" (default dict .Values.postgresql) -}}
{{- if $full }}{{ $full }}
{{- else if $local }}{{ $local }}
{{- else }}{{ include "k8s-access-platform.postgresqlFullname" . }}{{ end }}
{{- end }}

{{- define "k8s-access-platform.postgresqlUsername" -}}
{{- $global := default dict .Values.global -}}
{{- $globalUser := dig "postgresql" "auth" "username" "" $global -}}
{{- $localUser := dig "auth" "username" "" (default dict .Values.postgresql) -}}
{{- default "postgres" (default $globalUser $localUser) -}}
{{- end }}

{{- define "k8s-access-platform.postgresqlDatabase" -}}
{{- $global := default dict .Values.global -}}
{{- $globalDB := dig "postgresql" "auth" "database" "" $global -}}
{{- $localDB := dig "auth" "database" "" (default dict .Values.postgresql) -}}
{{- default "postgres" (default $globalDB $localDB) -}}
{{- end }}

{{- define "k8s-access-platform.postgresqlPort" -}}
{{- $global := default dict .Values.global -}}
{{- $globalPort := dig "postgresql" "service" "ports" "postgresql" 0 $global -}}
{{- $localPort := dig "service" "ports" "postgresql" 0 (default dict .Values.postgresql) -}}
{{- default 5432 (default $globalPort $localPort) -}}
{{- end }}

{{- define "k8s-access-platform.postgresqlPasswordKey" -}}
{{- $user := include "k8s-access-platform.postgresqlUsername" . -}}
{{- $global := default dict .Values.global -}}
{{- $local := default dict .Values.postgresql -}}
{{- $globalKeys := dig "postgresql" "auth" "secretKeys" (dict) $global -}}
{{- $localKeys := dig "auth" "secretKeys" (dict) $local -}}
{{- if eq $user "postgres" -}}
{{- default "postgres-password" (default (get $globalKeys "adminPasswordKey") (get $localKeys "adminPasswordKey")) -}}
{{- else -}}
{{- default "password" (default (get $globalKeys "userPasswordKey") (get $localKeys "userPasswordKey")) -}}
{{- end -}}
{{- end }}

{{- define "k8s-access-platform.databaseEnv" -}}
{{- $root := .root -}}
{{- if $root.Values.postgresql.enabled }}
- name: PGHOST
  value: {{ include "k8s-access-platform.postgresqlFullname" $root | quote }}
- name: PGPORT
  value: {{ include "k8s-access-platform.postgresqlPort" $root | quote }}
- name: PGUSER
  value: {{ include "k8s-access-platform.postgresqlUsername" $root | quote }}
- name: PGPASSWORD
  valueFrom:
    secretKeyRef:
      name: {{ include "k8s-access-platform.postgresqlSecretName" $root }}
      key: {{ include "k8s-access-platform.postgresqlPasswordKey" $root }}
- name: PGDATABASE
  value: {{ include "k8s-access-platform.postgresqlDatabase" $root | quote }}
- name: PGSSLMODE
  value: {{ $root.Values.database.sslMode | quote }}
{{- else }}
- name: DATABASE_URL
  valueFrom:
    secretKeyRef:
      name: {{ required "database.existingSecret is required when postgresql.enabled is false" $root.Values.database.existingSecret }}
      key: {{ .key }}
{{- end }}
{{- end }}

{{- define "k8s-access-platform.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
app.kubernetes.io/name: {{ include "k8s-access-platform.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: k8s-access
{{- end }}

{{- define "k8s-access-platform.selectorLabels" -}}
app.kubernetes.io/name: {{ include "k8s-access-platform.name" .root }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end }}

{{/*
Validate values that would otherwise fail later in a confusing place. This is called from
the default-admin template, which every render evaluates.
*/}}
{{- define "k8s-access-platform.validate" -}}
{{- $base := .Values.basePath -}}
{{- if or (eq $base "") (eq $base "/") (not (hasPrefix "/" $base)) (hasSuffix "/" $base) (contains ".." $base) -}}
{{- fail "basePath must start with /, must not end with /, must not be / and must not contain .." -}}
{{- end -}}
{{- if not .Values.publicURL -}}
{{- fail "publicURL is required (for example https://platform.example.com)" -}}
{{- end -}}
{{- if .Values.postgresql.enabled -}}
{{- if ne (default "standalone" .Values.postgresql.architecture) "standalone" -}}
{{- fail "the bundled PostgreSQL chart currently supports standalone architecture only" -}}
{{- end -}}
{{- if .Values.database.existingSecret -}}
{{- fail "set postgresql.enabled=false when using database.existingSecret" -}}
{{- end -}}
{{- if not (include "k8s-access-platform.postgresqlUsername" .) -}}
{{- fail "postgresql.auth.username is required" -}}
{{- end -}}
{{- if not (include "k8s-access-platform.postgresqlDatabase" .) -}}
{{- fail "postgresql.auth.database is required" -}}
{{- end -}}
{{- else -}}
{{- if not .Values.database.existingSecret -}}
{{- fail "database.existingSecret is required when postgresql.enabled is false" -}}
{{- end -}}
{{- if not .Values.database.portalKey -}}
{{- fail "database.portalKey is required" -}}
{{- end -}}
{{- if not .Values.database.gatewayKey -}}
{{- fail "database.gatewayKey is required" -}}
{{- end -}}
{{- end -}}
{{- if not .Values.encryptionKey.existingSecret -}}
{{- fail "encryptionKey.existingSecret is required" -}}
{{- end -}}
{{- if not .Values.encryptionKey.key -}}
{{- fail "encryptionKey.key is required" -}}
{{- end -}}
{{- if ne (int .Values.portal.replicas) 1 -}}
{{- fail "portal.replicas must be 1: assistant run state, rate limits and confirmations live in the portal process and are not shared between replicas" -}}
{{- end -}}
{{- if and (not .Values.defaultAdmin.existingSecret) (not .Values.defaultAdmin.email) -}}
{{- fail "defaultAdmin.email is required when defaultAdmin.existingSecret is empty" -}}
{{- end -}}
{{- if .Values.ingress.enabled -}}
{{- if not .Values.ingress.host -}}
{{- fail "ingress.host is required when the Ingress is enabled" -}}
{{- end -}}
{{- end -}}
{{- if .Values.oidc.enabled -}}
{{- if not .Values.oidc.issuerURL -}}
{{- fail "oidc.issuerURL is required when OIDC is enabled" -}}
{{- end -}}
{{- if not .Values.oidc.clientID -}}
{{- fail "oidc.clientID is required when OIDC is enabled" -}}
{{- end -}}
{{- if not .Values.oidc.clientSecret.existingSecret -}}
{{- fail "oidc.clientSecret.existingSecret is required when OIDC is enabled" -}}
{{- end -}}
{{- if not .Values.oidc.clientSecret.key -}}
{{- fail "oidc.clientSecret.key is required when OIDC is enabled" -}}
{{- end -}}
{{- end -}}
{{- end }}
