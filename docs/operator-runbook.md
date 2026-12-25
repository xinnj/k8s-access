# k8s-access operator runbook

This runbook covers day-2 operations for the platform chart. Commands use placeholders
such as `platform.example.com`; substitute your own values. Nothing here should be run
against a production cluster without a change window and a tested backup.

## 1. Components and prerequisites

| Component | Purpose |
|---|---|
| Portal | UI, local/OIDC login, management API, default-admin bootstrap |
| Gateway | Kubernetes API proxy with impersonation; one token per cluster |
| PostgreSQL | Users, groups, grants, clusters, kubeconfigs, sessions, audit |
| Backend cluster | Needs the bootstrap objects in `kube-system`; no CRDs |

Prerequisites:

- Kubernetes 1.26 or later for the front cluster.
- `kubectl` and `helm` 3.14 or later.
- An Ingress controller that supports long-lived requests and WebSocket/SPDY upgrades
  for the gateway path.
- A PostgreSQL database (managed or the bundled subchart) and an AES-256-GCM key.
- A DNS name and TLS certificate for the portal.

## 2. Install

Generate the encryption key once and keep it in a secret manager:

```bash
openssl rand -base64 32
```

Create the Kubernetes Secrets the chart expects:

```bash
kubectl create namespace k8s-access

kubectl -n k8s-access create secret generic k8s-access-encryption \
  --from-literal=encryption-key="$(openssl rand -base64 32)"

# Only for an external database. The value must be a postgres:// URL.
kubectl -n k8s-access create secret generic k8s-access-db \
  --from-literal=url='postgres://user:password@db.example:5432/k8s_access?sslmode=require'
```

Install the chart:

```bash
helm upgrade --install k8s-access charts/k8s-access-platform \
  -n k8s-access \
  --set publicURL=https://platform.example.com \
  --set ingress.host=platform.example.com \
  --set encryptionKey.existingSecret=k8s-access-encryption
```

The bundled PostgreSQL subchart is enabled by default. For a managed database add:

```bash
--set postgresql.enabled=false \
--set database.existingSecret=k8s-access-db
```

The portal runs migrations at startup under a Postgres advisory lock. The gateway never
migrates. Wait for both Deployments:

```bash
kubectl -n k8s-access rollout status deploy/k8s-access-portal
kubectl -n k8s-access rollout status deploy/k8s-access-gateway
```

### Default administrator

The chart always creates a default administrator Secret, even when OIDC is enabled.
Read the password once:

```bash
kubectl -n k8s-access get secret k8s-access-default-admin \
  -o jsonpath='{.data.password}' | base64 -d; echo
kubectl -n k8s-access get secret k8s-access-default-admin \
  -o jsonpath='{.data.email}' | base64 -d; echo
```

With OIDC disabled, log in locally and change the password immediately. With OIDC
enabled the account is dormant; the IdP is the only login path.

## 3. Authentication operations

### Local login

Local login is available only when OIDC is disabled. The first local login with the
default administrator forces a password change. Create users and groups from
**Users** and **Groups**. Local users are the source of truth for authorization;
OIDC is authentication only.

### OIDC

Enable OIDC with chart values, not by editing the Deployment:

```bash
helm upgrade k8s-access charts/k8s-access-platform \
  -n k8s-access --reuse-values \
  --set oidc.enabled=true \
  --set oidc.issuerURL=https://idp.example/realms/main \
  --set oidc.clientID=k8s-access \
  --set oidc.clientSecret.existingSecret=k8s-access-oidc
```

The redirect URI is `<publicURL><basePath>/auth/callback`. The client needs the
standard `openid email profile` scopes and a confidential client secret. A user is an
administrator when the access token contains the configured realm role
`OIDC_ADMIN_ROLE` (default `k8s-access_admin`). On first SSO login the user is linked by
email or auto-created; later logins use the issuer and subject.

When OIDC is enabled, local password login is disabled and the login page redirects
straight to the IdP. Existing local sessions remain valid until they expire. Disabling
OIDC restores local login; restart the portal after the Helm change.

**IdP outage:** there is no break-glass path. Existing sessions continue until expiry.
To recover new logins during an outage, disable OIDC in values, run the upgrade, and
restart the portal. Re-enable it after the IdP recovers.

## 4. The local cluster

When `localCluster.enabled` is true (the default), the chart creates the RBAC objects
for the host cluster and the portal adds a cluster named **local** at startup. It is
managed by the chart:

- It needs no bootstrap, rotate or cleanup script; those actions are hidden in the
  UI and rejected by the API, and the cluster cannot be deleted. Description, log
  source, skills, MCP and disable/enable remain available.
- No grant is created automatically. Add a policy for a group to open it.
- Its credentials are two ServiceAccounts (`<fullname>-portal`, `<fullname>-gateway`)
  in the release namespace with projected tokens mounted only into the portal and
  gateway containers. No credential is stored in the database.
- Its objects use `<fullname>-local:*` role names and the
  `k8s-access.io/local-owner` / `k8s-access.io/local-namespace` labels, so another
  k8s-access platform that bootstrapped the same host cluster is unaffected.
- A second install with the same release name in another namespace on the same host
  cluster is refused at render time with an "already exist ... belong to" message.
- Set `localCluster.enabled=false` when the install user cannot create ClusterRoles.
  The local cluster is then not created.
- Log search: apply the generated log-reader manifest as usual; for the local cluster
  it names the local provisioner ServiceAccount and the `<fullname>-local:log-reader`
  Role.
- After uninstalling the release, remove the reconciler-created bindings:
  `kubectl delete rolebinding,clusterrolebinding -A -l app.kubernetes.io/managed-by=k8s-access-local,k8s-access.io/local-owner=<fullname>`.

## 5. Add a backend cluster

Use **Clusters → Add cluster**.

1. Choose the access mode:
   - **Tunnel**: supply the tunnel host, HTTP upgrade prefix, user and password, and
     the private CA if the tunnel endpoint uses one.
   - **Direct**: supply the HTTPS API URL from the kubeconfig or cluster administrator.
     The optional TLS server name is under **Advanced** and is needed only when the API
     certificate does not include the URL host. Do not enter a CA: the portal stores the
     CA from the validated bootstrap result. If the URL is wrong, use **Edit connection**
     while the cluster is not Ready, then re-bootstrap.
2. Open **Bootstrap** and copy the generated script.
3. Run it in the target cluster with a credential that can create ServiceAccounts,
   Secrets and RBAC objects in `kube-system`.
4. Copy the single `K8S_ACCESS_RESULT_BEGIN:...:K8S_ACCESS_RESULT_END` line and paste
   it into the dialog.
5. The portal validates TLS, both identities, the required permissions and the profile
   ClusterRole hashes. On success it stores the credentials and the result CA encrypted
   and marks the cluster Ready; the gateway and reconciler use that same CA.

The result line contains bearer tokens. After pasting it, clear the terminal scrollback
and clipboard. The portal never returns the tokens.

Validation states:

| State | Meaning |
|---|---|
| `Pending` | Script not run or result not validated |
| `Ready` | Credentials stored and checked; the reconciler can apply grants |
| `Degraded` | A backend operation failed; check the cluster message and retry |

### Rotate backend credentials

Use **Clusters → Rotate** (available when the cluster is Ready). The script deletes the
two ServiceAccounts and their token Secrets, recreates them from the embedded manifests,
and prints a new result line. The old tokens stop working as soon as the ServiceAccounts
are deleted.

The portal and gateway lose backend access until the new result is validated. Plan a
short maintenance window for the affected cluster. Other clusters are unaffected.

### Disable or delete a cluster

- **Disable** stops the tunnel client and prevents new gateway requests. Managed RBAC is
  removed from the backend.
- **Delete** first removes the managed RoleBindings/ClusterRoleBindings through the
  platform, then deletes the database row. Kubeconfigs and policies for that cluster are
  removed with it. If the backend is unreachable, delete fails and the row is kept.
- **Cleanup** generates a paste-and-run script that removes the platform ServiceAccounts,
  tokens, profile ClusterRoles and every binding labelled
  `app.kubernetes.io/managed-by=k8s-access`. Use it when decommissioning a backend or
  before uninstalling the platform. It does not delete the cluster row in the portal.
  Do not run it if another k8s-access installation shares the same backend cluster.

## 6. Grants and kubeconfigs

A grant binds a local group to a cluster, profile and namespace set. Profiles:

| Profile | Scope | Notes |
|---|---|---|
| `read` | namespace or `*` | no Secrets |
| `write` | namespace or `*` | includes read and Secrets |
| `execute` | namespace or `*` | includes read; exec/attach/port-forward; `list` Secrets for `helm ls` |
| `cluster-admin` | cluster only | danger zone; requires typed confirmation |

`write` and `execute` include `read`; the portal creates one binding with the effective
profile. Cluster-wide `*` grants for `write` and `execute`, and every `cluster-admin`
grant, require explicit confirmation.

`execute` can list Secrets, so `helm ls` works. A list returns full Secret objects, not
only names; execute users can read Secret contents in every namespace covered by the grant.
This matches the profile's existing `kubectl exec` capability. Latest-release reads such as
`helm status` and `helm get <subcommand>` also use list and work; an explicit
`--revision N` needs `get` and is denied.

In the AI console, a user with an `execute` or `cluster-admin` grant may also run
non-interactive `kubectl exec` and `attach`; each one shows a confirmation card first.
Typed `kubectl exec`/`attach` in the console composer, and `edit`, `cp`, `port-forward`
and `config` for everyone, stay rejected. The system prompt describes the user's grants
as Kubernetes capabilities (read/write/exec/list secrets per namespace) rather than by
profile name.

A confirmation card also offers "Allow all similar", which lets later similar actions
(commands with the same tool, verb, resource and namespace, or MCP calls to the same
server and tool) run in that conversation without asking again; the rules belong to the
conversation and end when it is deleted.

A chat run is capped at a number of tool turns (20 by default, 30 when MCP tools are
offered). When the cap is reached before the model answers, the console appends a short
notice naming the limit instead of stopping silently; the next message continues from
the same history. Set `assistant.maxTurns` in the chart values (env
`ASSISTANT_MAX_TURNS`) to override the cap; the system prompt states the same budget.

Warning: a cluster-wide `execute` grant (`*`) can list Secrets in every namespace,
including the platform's provisioner and impersonator token Secrets in `kube-system`.
Treat execute on `*` as cluster-admin-equivalent.

Membership changes are immediate: the gateway resolves local groups on each request
(cached and invalidated by Postgres notifications). A removed user receives `403` on
the next request, even if a kubeconfig is still installed.

Kubeconfig lifecycle:

- **Create** on the cluster's **Access** tab. The YAML is returned once in the dialog
  and can be downloaded again later.
- **Download** returns the same kubeconfig from the encrypted copy.
- **Delete** hard-deletes the row and invalidates the token immediately. There is no
  rotate or revoke action; create a replacement and delete the old one.

Kubeconfigs for a cluster the user can no longer access remain under **No current
access** with Delete only.

## 7. Backup, restore and upgrades

Back up PostgreSQL and the encryption key together. A database backup without the key
cannot decrypt backend credentials or re-download tokens; a key without the database
loses the platform state.

```bash
# Example logical backup; use your database platform's supported method.
pg_dump --format=custom --file=k8s-access.dump "$DATABASE_URL"
```

Restore into a new empty database, point `database.existingSecret` at it, and keep the
same encryption key. Start the portal once so migrations reconcile the schema.

Upgrade:

```bash
helm upgrade k8s-access charts/k8s-access-platform \
  -n k8s-access --reuse-values \
  --set image.tag=<new-version>
kubectl -n k8s-access rollout status deploy/k8s-access-portal
kubectl -n k8s-access rollout status deploy/k8s-access-gateway
```

Migrations are additive and run before the portal serves traffic. A failed migration
stops the portal; fix the database and restart. Rolling back the image does not reverse
migrations, so take a backup before a major upgrade.

Profile rules ship inside the bootstrap ClusterRoles. If a release changes them, re-run each
cluster's Bootstrap script. The portal reports the cluster as `Degraded` and stops applying
bindings until the new rules hashes validate. A Cleanup script also removes the legacy
`k8s-access:execute-cluster` role left by the earlier role split.

## 8. Uninstall and decommission

1. For every Ready cluster, run its **Cleanup** script in the backend cluster.
2. Disable any remaining tunnel or direct access path.
3. Uninstall the chart:

   ```bash
   helm uninstall k8s-access -n k8s-access
   ```

4. The bundled PostgreSQL StatefulSet and its PVC may be retained by the subchart. Delete
   the PVC only after the final backup is verified.
5. Delete the namespace after confirming no gateway ingress or DNS record still points
   at it.
6. Remove the old direct-access path only with explicit approval. Uninstalling the legacy
   `k8s-tunnel-client` release and closing NodePorts are separate cutover steps.

## 9. Troubleshooting

| Symptom | Check |
|---|---|
| Portal pod fails at startup | Database reachable, DATABASE_URL or PG* variables, encryption key is 32 base64 bytes, migration error in logs |
| Login redirects to IdP but callback fails | Issuer URL, client ID/secret, redirect URI exact match, IdP CA (`oidc.ca.existingSecret`) |
| `502`/`503` from the gateway | Cluster Ready and enabled, tunnel client running, backend API reachable, credentials not rotated |
| `403` for a user | Local group membership, grant profile/namespaces, kubeconfig belongs to this cluster |
| Kubeconfig download fails | Row still exists, user is owner, cluster not deleted, encryption key unchanged |
| RBAC `Degraded` | Provisioner credentials valid, backend reachable, `cluster-admin` role protected, retry after fixing |
| Notifications not applied | The listener connection must be direct or session-pooled; transaction-pooling PgBouncer is incompatible |
| Tunnel keeps restarting | Tunnel host/prefix/user/password and CA, backend `k8s-tunnel-server` health, pod logs |
| Direct validation fails with `x509: certificate is valid for ...` | Check the API URL host is in the certificate SANs; set the Advanced TLS server name to a SAN, or fix the URL |
| Direct cluster Ready but gateway 502 | Confirm the API URL is reachable from the gateway pod; re-bootstrap so the result CA is stored |
| OIDC users cannot log in after IdP change | Issuer or subject changed; an administrator must re-link the identity |

Logs contain cluster names, IDs and errors, never tokens or kubeconfig bodies.
