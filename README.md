# k8s-access

**Self-service Kubernetes access for teams.** Sign in once, see only the clusters your
groups allow, and use them from the browser or from `kubectl` and `helm` — without
sharing a cluster-admin kubeconfig.

*Manage opens the full Headlamp UI inside the cluster workspace.*

![The cluster Manage tab showing the Headlamp overview](docs/images/manage.png)

*The Console runs `kubectl` and `helm` commands and answers questions with AI.*

![The cluster Console showing a question, command output and an AI answer](docs/images/console.png)

## What you get

- **One sign-in for every cluster.** Use your company SSO or a local account. The
  sidebar lists only the clusters you can reach.
- **Kubeconfigs on demand.** Create a kubeconfig for a cluster, give it a label and an
  optional expiry, then download it and use `kubectl` or `helm`. Delete it when you no
  longer need it, and it stops working immediately.
- **A browser console.** Run `kubectl` and `helm` commands without installing anything.
  Read-only commands run at once; commands that change the cluster wait for your
  approval.
- **An AI assistant.** Ask a question in natural language. The assistant can inspect the
  cluster, run read-only commands and explain what it found. When a log source is
  connected and your group has log-search access, it can also search logs and summarize
  the matches.
- **The full Headlamp UI.** The **Manage** tab opens Headlamp inside the workspace, with
  the same permissions and no second login.
- **Admin controls.** Manage users, groups, access policies, clusters and an audit trail
  from the same UI.

## Using the portal

### Sign in and choose a cluster

Open the portal URL and sign in. With OIDC configured, the identity provider handles
authentication; otherwise use the local account that an administrator created for you.

The sidebar shows a **Clusters** group. Each entry is a cluster you can open. The number
next to a cluster is the number of conversations you have there.

Administrators also see an **Administration** group.

### Work in a cluster

A cluster has up to three tabs. The tabs you can use depend on your grants; a tab you
cannot use is hidden rather than shown empty.

| Tab | What it is for |
|---|---|
| **Manage** | The Headlamp UI: browse and edit resources, view logs, open a terminal in a Pod, open a node shell and more. |
| **Console** | A chat-like shell for `kubectl`, `helm` and the AI assistant. |
| **Access** | Your grants, cluster status and kubeconfigs for this cluster. |

For a namespace-scoped user, **Manage** automatically limits Headlamp's namespace
selector to the namespaces their grants cover.

### Run commands and ask questions in the Console

Open **Console** and type:

- a command, for example `kubectl get pods -n payment`; or
- a question, for example `Why is api-7f9c8d6b4-2xk9p restarting?`

Press **Run** for a command, or **Send** for a question.

- Read-only commands run immediately. Commands that change the cluster show an
  **Approve this command?** card first. Nothing runs until you approve it.
- Each command becomes a card with its output. You can copy the output. A command you
  ran yourself can also be sent to the AI for analysis.
- The conversation list keeps your history for that cluster. Use the search box to find
  text in a conversation.
- The **Logs** chip shows when the assistant can search logs for this cluster. An
  administrator connects a log source under **Administration → Clusters → Configure
  logs**.
- AI answers are available to members of groups with AI access, plus administrators.
  An administrator configures the AI provider once for the whole portal.

### Get a kubeconfig and use `kubectl`

![The cluster Access tab showing grants and kubeconfigs](docs/images/access.png)

1. Open the cluster and choose **Access**.
2. Under **Kubeconfigs**, select **Create kubeconfig**.
3. Optionally add a label and an expiry, then select **Create kubeconfig**.
4. Download the YAML. You can download it again later from the same page.

Then use it like any other kubeconfig:

```bash
export KUBECONFIG=~/Downloads/prod-eu-laptop.yaml
kubectl get pods -n payment
helm list -n payment
```

Your kubeconfig is tied to your account and grants. It does not give you more access
than your groups allow. **Delete** removes it and invalidates the token immediately;
create a replacement if you need one.

The **Your access** section on the same tab shows which profiles and namespaces you have
on this cluster. The status row shows whether the cluster is connected, its access mode
and whether TLS was verified.

### Clean up old kubeconfigs

Open your profile at the bottom of the sidebar and choose **My kubeconfigs**. This page
lists kubeconfigs for clusters that are disabled or that you can no longer access.
Delete them when they are no longer needed.

## Administration

Administrators get an **Administration** group in the sidebar.

| Page | What it controls |
|---|---|
| **Users** | Local accounts, SSO-linked accounts, display names, roles, passwords and disabled state. |
| **Groups** | Group membership and whether the group can use the AI assistant. |
| **Policies** | Grants: which group can use which cluster, with which profile and namespaces. |
| **Clusters** | Add and edit clusters, bootstrap their access objects, validate the connection, rotate credentials, inspect RBAC and configure log sources. |
| **Audit** | A redacted history of administrative and access events. Passwords, tokens and secret values never appear. |
| **Settings → AI provider** | The model provider and encrypted API key shared by the portal. |
| **Settings → Retention** | How long audit events are kept and how many conversations each user keeps per cluster. An hourly job applies the limits. |

### How grants work

A grant binds one group to one cluster with a profile and a set of namespaces.

| Profile | What it allows |
|---|---|
| `read` | View resources in the namespaces. Secrets are not included. |
| `write` | Read, create, update and delete resources, including Secrets. |
| `execute` | Read, plus `exec`, attach and port-forward, plus listing Secrets for `helm`. |
| `log-search` | Search logs in the Console only. It does not grant access to cluster resources. |
| `cluster-admin` | Full cluster access. Use it only when it is really needed. |

`write` and `execute` include `read`. A namespace of `*` means every namespace; use it
carefully. The portal and gateway enforce these grants on every request, whether it comes
from the UI, a kubeconfig or Headlamp.

![The Policies page showing grants grouped by cluster](docs/images/policies.png)

## Deploy the platform

You need:

- Kubernetes 1.26 or later.
- Helm 3.14 or later.
- PostgreSQL. The chart bundles one; a managed database is recommended for production.
- An Ingress controller and a TLS certificate for the portal.
- An Ingress that supports long-lived requests and WebSocket/SPDY upgrades for the
  gateway.

Create the encryption Secret once and keep it somewhere safe:

```bash
kubectl create namespace k8s-access

kubectl -n k8s-access create secret generic k8s-access-encryption \
  --from-literal=encryption-key="$(openssl rand -base64 32)"
```

Install the platform chart:

```bash
helm upgrade --install k8s-access charts/k8s-access-platform \
  -n k8s-access \
  --set publicURL=https://platform.example.com \
  --set ingress.host=platform.example.com \
  --set encryptionKey.existingSecret=k8s-access-encryption
```

The Manage tab is enabled by default. Add this to the command to turn off the Headlamp
sidecar:

```bash
--set manage.enabled=false
```

The chart creates a default administrator. Read its password once and change it after
the first local login:

```bash
kubectl -n k8s-access get secret k8s-access-default-admin \
  -o jsonpath='{.data.password}' | base64 -d; echo
```

For an external database, OIDC, the default admin and day-2 operations, follow the
[operator runbook](docs/operator-runbook.md). The
[platform chart README](charts/k8s-access-platform/README.md) covers every value in
detail.

### The local cluster

The chart creates a cluster named **local** for the cluster where the platform is
installed. It is listed first under **Administration → Clusters** and needs no
bootstrap script. Its credentials come from two ServiceAccounts in the release
namespace and projected tokens; nothing is stored in the database.

No grant is created automatically. Add a policy for a group, like any other cluster,
to open it in the sidebar.

The local cluster's objects use the release name (`<release>-local:*` roles and an
owner label), so another k8s-access platform on the same host cluster is not affected.
A second install with the same release name on the same host cluster is refused. Set
`localCluster.enabled=false` when the install user cannot create ClusterRoles.

### Add a cluster

An administrator adds a backend cluster under **Administration → Clusters**. The portal
generates a short script that creates the required objects in the backend cluster and
prints a result line to paste back. The cluster then validates its connection and RBAC.

Rotate credentials from the same page after a suspected leak; the old credentials stop
working immediately.

### Tunnel access (optional)

If a backend API server cannot be reached directly, install the tunnel server chart in
that cluster. It carries raw TCP over WebSocket on the existing shared port 443, so
`kubectl`, `exec` and `helm` work without opening a new port or changing the load
balancer.

```bash
helm install k8s-tunnel-server charts/k8s-tunnel-server \
  -n k8s-tunnel-server --create-namespace \
  --set ingress.host=<shared-hostname>
```

Choose **tunnel** when adding the cluster in the portal. The client-side scripts under
`scripts/` can also build a local kubeconfig for the tunnel directly; see
[`charts/k8s-tunnel-server`](charts/k8s-tunnel-server) and
[`scripts/connect.sh`](scripts/connect.sh).

## Development

```text
charts/k8s-access-platform/   portal, gateway, database and optional Headlamp sidecar
charts/k8s-tunnel-server/     optional WebSocket tunnel for backend clusters
internal/                     portal, gateway and assistant code
cmd/                          portal, executor and Headlamp supervisor binaries
web/                          React portal UI
third_party/headlamp/         vendored Headlamp 0.46.0
docs/                         operator, acceptance and Headlamp integration docs
tests/                        chart and shell test suites
scripts/                      tunnel client tooling
```

Build and test the web UI:

```bash
cd web
npm ci
npm run build        # writes internal/portal/static
npm run test:unit
npm run test:e2e     # Playwright with mocked APIs
```

The built assets are committed, so `go test ./...` and `go build ./...` work without
Node. Rebuild after changing `web/src/`.

Run the other suites:

```bash
tests/run.sh   # Helm chart and script tests
tests/go.sh    # Go tests; uses .env.local and a local PostgreSQL when available
```

`tests/run.sh` needs `helm`, `yq` v4 and `htpasswd`. A missing tool fails the suite; it
does not skip.

The Playwright suite runs fully mocked by default. To run the live smoke tests, set
`E2E_BASE_URL`, `E2E_EMAIL` and `E2E_PASSWORD` before `npm run test:e2e`.

## Documentation

- [Operator runbook](docs/operator-runbook.md): install, OIDC, cluster bootstrap,
  credential rotation, backup, upgrades and troubleshooting.
- [Acceptance matrix](docs/acceptance.md): the checks for a pilot or cutover.
- [Headlamp integration](docs/headlamp-integration.md): the vendored version, every
  frontend patch and the checklist for upgrading Headlamp.
- [Platform design spec](.claude/docs/specs/platform.md): the longer design background
  for developers and operators.

Screenshots use sample clusters and data.
