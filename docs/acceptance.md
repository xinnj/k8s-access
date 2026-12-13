# k8s-access acceptance matrix

Use this checklist for a pilot or production cutover. The automated suites cover the
local behavior; this matrix covers the real ingress, TLS, identity provider, backend
clusters and operator flows that unit tests cannot prove.

Run it in a dedicated test project first. Every live step needs an approved change
window and a named operator. Do not close NodePorts or remove direct access until every
gateway scenario passes.

## Environments

| Column | Meaning |
|---|---|
| Layer | Front (portal/ingress), gateway, backend, IdP, database |
| Automated | Covered by `tests/run.sh`, `tests/go.sh`, `npm run test:e2e` |
| Pilot | Must be executed manually against the test installation |

## Identity and access

| ID | Scenario | Steps | Expected | Result |
|---|---|---|---|---|
| ID-01 | Local administrator login | OIDC off; log in with the Helm default admin | Forced password change; admin pages visible | |
| ID-02 | Local user lifecycle | Admin creates a user; user logs in; admin disables the user | Login works, then is rejected after disable | |
| ID-03 | OIDC first login | OIDC on; a new IdP user signs in | User is auto-created; no groups; no admin role unless the configured realm role is present | |
| ID-04 | OIDC existing link | Same user signs in again after changing email in the IdP | Login uses issuer/subject, not email; local email is unchanged | |
| ID-05 | OIDC disabled fallback | Disable OIDC and restart the portal | Login page is local; existing sessions expire normally | |
| ID-06 | IdP outage | Stop the IdP with OIDC enabled | New logins fail closed; existing sessions continue; disabling OIDC recovers | |
| ID-07 | Admin role | OIDC user without the admin realm role | Admin navigation and APIs are denied | |

## Cluster bootstrap and credentials

| ID | Scenario | Steps | Expected | Result |
|---|---|---|---|---|
| CL-01 | Tunnel cluster bootstrap | Add a tunnel cluster, run the script, paste the result | Validation `Ready`; gateway serves that cluster | |
| CL-02 | Direct cluster bootstrap | Add a direct HTTPS cluster with its API URL; no CA | Bootstrap stores the result CA; validation succeeds; no insecure-skip path is accepted | |
| CL-03 | Wrong cluster result | Paste a result generated for another cluster name | Validation fails; no credentials stored | |
| CL-04 | Stale script hash | Run an older generated script and paste its result | Validation fails with a script-hash error | |
| CL-05 | Missing permission | Bootstrap with an account that cannot bind the profile roles | Validation fails; cluster stays `Pending` | |
| CL-06 | Rotation | Rotate a Ready cluster, paste the new result | Old tokens fail; new tokens restore portal and gateway access | |
| CL-07 | Cleanup | Run the cleanup script on a test backend | ServiceAccounts, token Secrets, profile ClusterRoles and managed bindings are gone; other objects remain | |
| CL-08 | Disable and enable | Disable, then enable a Ready cluster | Gateway stops and resumes; managed RBAC is removed and restored | |
| CL-09 | Delete with backend down | Take the backend API down and delete the cluster | Delete fails; the row is kept; no secrets are lost | |
| CL-10 | Correct a wrong direct URL | Edit connection on a non-Ready direct cluster, then re-bootstrap | URL/TLS update; bootstrap succeeds; no delete/recreate | |

## Authorization and kubeconfigs

| ID | Scenario | Steps | Expected | Result |
|---|---|---|---|---|
| RB-01 | Read profile | User with `read` on a namespace runs `get pods`, `logs` | Allowed; Secrets are denied | |
| RB-02 | Write profile | User with `write` reads and creates a ConfigMap | Allowed; namespace-scoped only | |
| RB-03 | Execute profile | `kubectl exec`, `attach`, `port-forward`, `helm ls`, `helm status` | Allowed; latest-revision reads work; `helm status --revision 1` denied | |
| RB-04 | Cluster-wide grant | Admin grants `write` to all namespaces | Explicit confirmation required; binding is created | |
| RB-05 | Cluster-admin grant | Admin grants `cluster-admin` | Typed cluster name required; cluster-scoped operations work | |
| RB-06 | Group removal | Remove a user from a granted group; retry immediately | Next request is `403`; no backend write needed | |
| RB-07 | Kubeconfig deletion | Delete a kubeconfig; retry `kubectl get` | `401` on the next request, including after a gateway restart | |
| RB-08 | Wrong cluster | Use a kubeconfig for cluster A against cluster B | `403` | |
| RB-09 | Expired kubeconfig | Wait past the per-kubeconfig expiry | `401`; no cache resurrection | |
| RB-10 | Orphaned kubeconfig | Remove all grants; open My kubeconfigs from the avatar menu | Cluster appears under "No current access"; Delete only | |
| RB-11 | Cluster-wide execute | Admin grants `execute` with `*`; user runs `helm ls -A` and `kubectl get secrets -n kube-system` | Both allowed; Secret read covers every namespace (security trade-off) | |

## Gateway data plane

| ID | Scenario | Steps | Expected | Result |
|---|---|---|---|---|
| GW-01 | Long-lived logs | `kubectl logs -f` for at least 75 seconds | Stream stays open through the real ingress | |
| GW-02 | Exec and copy | `kubectl exec -it ... -- sh`, `kubectl cp` both directions | Interactive stream and large file work | |
| GW-03 | Port-forward | `kubectl port-forward` to a pod | Connection survives at least 75 seconds | |
| GW-04 | Large body | Upload a 900 KB object | Complete body, no truncation | |
| GW-05 | Idle request | Leave an idle upgraded stream open | Not cut before the ingress timeout; documented timeout matches | |
| GW-06 | Gateway restart | Roll the gateway during a request | New requests go to a ready replica; PDB prevents full outage | |
| GW-07 | Header forgery | Send client `Impersonate-*` headers | Stripped; only platform headers reach the backend | |
| GW-08 | Backend TLS failure | Point a direct cluster at the wrong CA or name | Requests fail; no insecure fallback | |
| GW-09 | Postgres outage | Stop the database during traffic | Gateway fails closed; recovery resumes without stale cache | |
| GW-10 | Listener loss | Break and restore the Postgres listener | Cache clears; reads fall back to the database; full resync on reconnect | |

## UI, audit and recovery

| ID | Scenario | Steps | Expected | Result |
|---|---|---|---|---|
| UI-01 | Access tab and My kubeconfigs | User with two clusters and two kubeconfigs | Grants and kubeconfigs are grouped per cluster; cleanup lives on My kubeconfigs | |
| UI-02 | Download again | Download a kubeconfig after a portal restart | Same YAML and token; `Cache-Control: no-store` | |
| UI-03 | SSO redirect | Open `/` with OIDC on | Straight redirect to the IdP; no local form or break-glass link | |
| UI-04 | Admin pages | Users, groups, policies, clusters, audit | No runtime errors; redacted secrets | |
| AU-01 | Audit trail | Create, download, rotate and delete kubeconfigs; change grants | Events recorded with actor, target and no token material | |
| AU-02 | Audit prune | Prune old events | Only events older than the threshold are removed | |
| DR-01 | Database restore | Restore the logical backup into a new empty database with the same encryption key | Portal starts; users, grants and kubeconfig downloads still work | |
| DR-02 | Wrong encryption key | Start with a different key | Existing encrypted credentials cannot be decrypted; new bootstrap required | |

## Sign-off

| Field | Value |
|---|---|
| Platform version / image tag | |
| Chart version | |
| Front cluster / ingress | |
| Backend clusters | |
| IdP / realm | |
| Test window | |
| Operator | |
| Result | |
| Open issues | |

Record command output, screenshots and failing request IDs with each failure. Do not
publish tokens, kubeconfig bodies or database URLs in the evidence.
