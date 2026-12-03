# k8s-access

`k8s-access` is a multi-user access platform built on the `k8s-tunnel` transport. The platform
design is in `.claude/docs/specs/2026-11-26-k8s-access-platform-design.md`; this README covers the
platform chart, web UI, transport server chart and the per-developer client.

Reach a Kubernetes API server with `kubectl` and `helm` over an **existing, shared port 443** —
without touching the load balancer.

Built for the case where an external load balancer terminates TLS (L7) and cannot be reconfigured.
That single constraint rules out the four obvious approaches:

| Approach | Why it fails |
|---|---|
| SNI / TLS passthrough | The LB already terminated the handshake |
| HTTP `CONNECT` proxy | Plain nginx does not proxy `CONNECT` — only a patched build does |
| SSH bastion | Raw TCP needs a dedicated port the LB will never forward |
| mTLS client certs | The LB consumes client certificates; they never reach nginx |

What survives is **WebSocket**, which nginx proxies natively. A `wstunnel` server runs
in-cluster carrying **raw TCP** over WebSocket, so kubectl's own TLS handshake with the API
server happens end-to-end *inside* the tunnel. Because the bytes are opaque, `exec`,
`port-forward` and `logs -f` all work — an L7 proxy that re-originates HTTP would break them.

```
kubectl → 127.0.0.1:6443 → wstunnel client ──wss://host/<PREFIX>──> LB → nginx → wstunnel → kube-apiserver
                                                  │                    │        │
                                          terminated here         basic auth   --restrict-to
```

## Layout

```
charts/k8s-tunnel-server/   Helm chart — the tunnel server; one per BACKEND cluster
scripts/                    Client-side tooling
tests/                      Test suites: helm template + yq assertions, POSIX sh unit tests
web/                        React/TypeScript/Vite portal UI
.claude/docs/specs/         Design specs (including the k8s-access platform)
```

## Server side

Once per cluster you want to reach:

```bash
helm install k8s-tunnel-server charts/k8s-tunnel-server \
  -n k8s-tunnel-server --create-namespace \
  --set ingress.host=<your-shared-hostname>
```

`ingress.host` is required — rendering **fails loudly** without it rather than emitting a
host-less rule, which would silently land in nginx's default server block instead of your vhost.

`pathPrefix` and `basicAuth.password` are **generated on first install and preserved on every later
upgrade**. The install output prints a `kubectl get secret` command for each one — run those where
you have cluster access, then hand the four values to whoever needs them. There is deliberately no
script for that: the people who need the values are the ones who cannot reach the cluster.

`helm uninstall` deliberately leaves both Secrets behind (`helm.sh/resource-policy: keep`) so a
reinstall recovers the same prefix instead of breaking every client.

By default nginx serves plain HTTP, because the design assumes a load balancer in front terminates
TLS. If the cluster is exposed directly instead, with nothing in front of nginx, turn TLS on at the
Ingress:

```bash
  --set ingress.tls.enabled=true \
  --set ingress.tls.secretName=<cert-secret> \
  --set ingress.annotations."cert-manager\.io/cluster-issuer"=<issuer>   # optional, cert-manager
```

This chart does not create the certificate — it names the Secret that must exist. Leave the issuer
annotation out if you create that Secret yourself, and leave `secretName` out entirely if the
controller runs with `--default-ssl-certificate`: the `tls:` block is still emitted, so HTTPS is
still forced and that default certificate is served. Without a `tls:` block at all nginx would serve
the default certificate too, but would *not* force the redirect — which is the reason the block is
worth emitting even when it names no Secret.

`ingress.forceSSLRedirect` is a separate, opposite-direction knob and defaults to false: it forces a
redirect when TLS is terminated *before* nginx, which loops forever unless that load balancer
forwards `X-Forwarded-Proto`. It neither causes nor suppresses the redirect that ingress-nginx
already does on its own once `ingress.tls.enabled` is true.

The image is the official `ghcr.io/erebe/wstunnel`, pinned by tag. Only the destinations listed in
`restrictTo` are forwardable, enforced by wstunnel itself — so it holds whatever the CNI is, unlike
a NetworkPolicy that plain flannel silently ignores. If ghcr.io is unreachable from your network,
point `image.repository` at a mirror.

## Client side

The per-developer tunnel: one process, loopback, one cluster, in the foreground.

```bash
scripts/install-client.sh                 # fetch the wstunnel client (version must match the server)
export TUNNEL_HOST=... TUNNEL_PREFIX=...  # the four values, from whoever installed the tunnel
export TUNNEL_USER=... TUNNEL_PASS=...
scripts/connect.sh --write-kubeconfig     # needs SOURCE_KUBECONFIG=... to build the kubeconfig
```

Then `kubectl --kubeconfig ~/.kube/<context>-tunnel.yaml get nodes`.

The kubeconfig points at `https://127.0.0.1:6443` with `tls-server-name: kubernetes.default.svc`
and the CA from the cluster's `kube-root-ca.crt`. Inside the tunnel kubectl does a real TLS
handshake with the real API server, so **verification is genuine** — no
`insecure-skip-tls-verify`.

## Platform deployment

The multi-user platform chart is `charts/k8s-access-platform`. It deploys the portal and
gateway, embeds PostgreSQL state, and uses optional OIDC SSO. It creates no CRDs and no
per-cluster Kubernetes objects.

```bash
helm upgrade --install k8s-access charts/k8s-access-platform \
  -n k8s-access --create-namespace \
  --set publicURL=https://platform.example.com \
  --set ingress.host=platform.example.com \
  --set encryptionKey.existingSecret=k8s-access-encryption
```

The Bitnami PostgreSQL subchart is bundled and enabled by default. For a managed
database, add `--set postgresql.enabled=false --set database.existingSecret=...`.
See `charts/k8s-access-platform/README.md` for the external database Secret, OIDC
values and the default-admin retrieval command. The image is
`docker.io/xinnj/k8s-access`.

The opt-in `deploy.sh` follows the remote Docker-host pattern: it runs the local test
suites, rsyncs the source, builds and pushes the image there, restarts both Deployments
and waits for rollout. It reads configuration from `.env.local` and is not run by CI or
by the default tests.

## Operations

- [Operator runbook](docs/operator-runbook.md): install, OIDC, cluster bootstrap,
  credential rotation, cleanup, backup and troubleshooting.
- [Acceptance matrix](docs/acceptance.md): the real-ingress, gateway, authorization and
  recovery checks for a pilot or cutover.

The Clusters page also generates rotate and cleanup scripts. Rotation replaces both
backend ServiceAccounts and invalidates the old tokens; cleanup removes the platform
ServiceAccounts, profile ClusterRoles and every binding managed by the reconciler.

## AI assistant (backend)

The portal can host a per-cluster AI assistant. It ships in the same image and the same
pod as a second container, `executor`, which runs `kubectl` and `helm` for the portal
over a unix socket in an `emptyDir`. The executor container has no database access, no
encryption key and no provider key; the portal container holds those. The image bundles
kubectl and helm from `alpine/k8s`, pinned in the Dockerfile.

Assistant tokens are ordinary per-cluster kubeconfigs with `source = 'assistant'`, so
every command still passes through the gateway's impersonation and backend RBAC. Admins
configure the provider in `PUT /api/v1/admin/assistant/settings`. The chat UI is not
part of this release.

## Web UI

The portal SPA lives in `web/` and is embedded into the portal binary.

```bash
cd web
npm ci
npm run build      # writes internal/portal/static
npm run test:e2e   # Playwright UI flows with API interception
```

The built assets are committed so `go test ./...` and `go build ./...` work without
Node. Rebuild after changing `web/src/`.

## Tests

```bash
tests/run.sh        # needs helm, yq v4 and htpasswd; no cluster and no credentials
tests/go.sh         # Go tests, loads .env.local when present
cd web && npm ci && npm run build && npm run test:e2e
```

The suites cover the server chart, the kubeconfig scripts and repository reference hygiene.
Missing tools are a hard failure, never a skip.

`yq` is the only new dependency. Try `brew install yq` first. If brew has no bottle on your
platform it falls back to building from source plus a Go upgrade; take the release binary instead:

```bash
curl -fsSL -o /tmp/yq https://github.com/mikefarah/yq/releases/download/v4.53.6/yq_darwin_arm64
install -m 0755 /tmp/yq "$HOME/.local/bin/yq"
```

`htpasswd` is needed only by the server-chart suite, to check that the password stored for
retrieval is the one nginx actually validates. macOS ships it at `/usr/sbin/htpasswd`; on Linux it
comes from `apache2-utils` or `httpd-tools`. That suite **fails** rather than skipping if it is
missing.
