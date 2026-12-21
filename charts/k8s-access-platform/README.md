# k8s-access-platform

Static front-cluster chart for the portal and gateway. It creates no CRDs. By default
it also creates the RBAC objects for the local cluster (see `localCluster.enabled`):
eight ClusterRoles named `<fullname>-local:*`, two ClusterRoleBindings and two
ServiceAccounts in the release namespace. No other per-cluster objects are created.

## Prerequisites

- A Secret containing a 32-byte base64 AES-GCM key.
- Optional: an external PostgreSQL database. The chart bundles the Bitnami
  `postgresql` subchart by default, which is convenient for a trial or a small
  installation. A managed database is recommended for production; use a direct or
  session-pooled connection, because transaction-pooling PgBouncer is not compatible
  with `LISTEN/NOTIFY`.
- An Ingress controller if `ingress.enabled` is true.
- Optional: an OIDC client Secret if OIDC is enabled.

Create the encryption Secret first:

```bash
kubectl create namespace k8s-access --dry-run=client -o yaml | kubectl apply -f -
kubectl -n k8s-access create secret generic k8s-access-encryption \
  --from-literal=encryption-key="$(head -c 32 /dev/urandom | base64)"
```

### External PostgreSQL

Set `postgresql.enabled=false` and provide the database URLs. Split the database
roles when possible:

```bash
kubectl -n k8s-access create secret generic k8s-access-db \
  --from-literal=url='postgres://portal:...@postgres:5432/k8s_access'
```

`database.portalKey` and `database.gatewayKey` default to the same `url` key. To
enforce the portal/gateway split, use a Secret with two keys and point each value
at its own role. The bundled subchart uses one custom database user; the role split
requires an external database.

## Install

```bash
helm upgrade --install k8s-access charts/k8s-access-platform \
  -n k8s-access --create-namespace \
  --set publicURL=https://platform.example.com \
  --set ingress.host=platform.example.com \
  --set encryptionKey.existingSecret=k8s-access-encryption
```

The bundled PostgreSQL subchart is enabled by default. The portal and gateway read
the standard `PGHOST`, `PGPORT`, `PGUSER`, `PGPASSWORD`, `PGDATABASE` and `PGSSLMODE`
variables, so the generated password needs no escaping. To use the external database
instead, set `DATABASE_URL` in a Secret:

```bash
--set postgresql.enabled=false \
--set database.existingSecret=k8s-access-db
```

The chart fails rather than rendering a half-configured install when `publicURL`,
`ingress.host` or the encryption Secret is missing, and when the bundled and
external database settings are both supplied.

The default administrator Secret is generated and preserved across upgrades. Read
the password once and change it on first local login:

```bash
kubectl -n k8s-access get secret k8s-access-default-admin \
  -o jsonpath='{.data.password}' | base64 -d; echo
```

## OIDC

OIDC is optional. When enabled, the portal redirects unauthenticated browser
requests straight to the IdP; local password login is disabled and there is no
break-glass path. The default admin stays dormant until OIDC is disabled.

```bash
--set oidc.enabled=true \
--set oidc.issuerURL=https://idp.example/realms/main \
--set oidc.clientID=k8s-access \
--set oidc.clientSecret.existingSecret=k8s-access-oidc
```

The client Secret must contain `client-secret`. A private IdP CA can be supplied
with `oidc.ca.existingSecret`; it is mounted read-only and `OIDC_CA_FILE` is set.

## Manage (Headlamp)

The Manage tab is a vendored Headlamp UI served by a sidecar in the portal pod. It is
enabled by default; disable it with:

```bash
--set manage.enabled=false
```

The chart then adds a `manage` container running `/usr/local/bin/k8s-headlamp` on
`127.0.0.1:4466`. The portal writes a short-lived, per-user kubeconfig into the shared
`manage.kubeconfigDir` emptyDir (default `/var/run/k8s-access-headlamp`), and the
sidecar reloads when that file changes. The sidecar has no database URL and no
encryption key. It runs non-root with a read-only root filesystem and mounts a private
writable `/tmp`, because Headlamp copies its static bundle there at startup; it never
mounts the executor's shared tmp, which holds user kubeconfigs.

Headlamp binds the pod's loopback, which kubelet network probes cannot reach, so the
readiness, liveness and startup probes exec
`/usr/local/bin/k8s-headlamp -healthcheck`. That mode GETs
`http://<HEADLAMP_LISTEN><basePath>/headlamp/healthz` with a 2s timeout and exits 0 only
on HTTP 200, because the sidecar runs Headlamp with `-base-url <basePath>/headlamp` so
its router, asset URLs and health endpoint live under the public proxy prefix. The
startup probe allows up to 60s for the portal to write the first kubeconfig before
liveness can restart the sidecar.
`manage.resources` sets its requests and limits. Headlamp API calls are proxied by the
portal and sent to the in-cluster gateway Service (`MANAGE_GATEWAY_URL`), still
authorized as the signed-in user.

## Ingress and base path

The Ingress routes:

- `<basePath>/c` to the gateway service;
- `<basePath>` to the portal service.

The default `basePath` is `/k8s-access`. The portal injects the same base path into
the SPA at runtime; no frontend rebuild is needed per prefix. `publicURL` is the
external origin without the base path. Kubeconfigs point at
`<publicURL><basePath>/c/<cluster>`.

## Values

The main values are in `values.yaml`:

- `image.repository` / `image.tag` — repository defaults to
  `docker.io/xinnj/k8s-access`; when `image.tag` is empty, the chart version is used.
- `portal.replicas` (default 1) and `gateway.replicas` (default 2).
- `postgresql.enabled` (default true), `postgresql.auth.username`,
  `postgresql.auth.database`, and the subchart persistence/service values.
- `database.existingSecret`, `database.portalKey`, `database.gatewayKey` (external mode only).
- `encryptionKey.existingSecret`, `encryptionKey.key`.
- `defaultAdmin.existingSecret`, optional to reuse an existing Secret.
- `oidc.enabled`, audience/client, admin role, scopes and optional CA.
- `manage.enabled` (default true), `manage.kubeconfigDir` and `manage.resources` for
  the Headlamp sidecar.
- `ingress.*`, `podDisruptionBudget.gateway.*`, resources and scheduling values.

## Operations

- `k8s-access` runs migrations at portal startup under a Postgres advisory lock.
- The gateway never migrates.
- Adding a cluster, user, group or grant is a database change made in the portal.
- No Helm upgrade is needed for those changes.
- The portal is intended to run one replica; the gateway runs two or more.
