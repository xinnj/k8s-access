# Headlamp integration and upgrade notes

This document records every change this repository makes to the vendored Headlamp
tree. Read it before updating Headlamp: the portal relies on a small set of frontend
extension points, and a new upstream version can rename or remove them.

Last verified against the tree: **2026-12-14**.

## 1. Vendored version and provenance

| Item | Value |
|---|---|
| Headlamp version | **0.46.0** (`third_party/headlamp/app/package.json`) |
| Upstream commit | `825604fdadbe7ed94b8e61f615d7917c743e9083` (subtree split) |
| Local import commit | `e839b6f2` — `Merge commit ... as 'third_party/headlamp'` |
| Import method | `git subtree add --squash` |

The vendored tree includes Headlamp's GitHub workflows and other upstream files. They
are not used by this repository's build or tests. Only the frontend is patched; the
Headlamp **backend is unmodified**.

## 2. Runtime integration

- The image builds Headlamp's frontend with `npm ci --omit=dev` and `npm run build`
  (rsbuild), and its backend with `go build ./cmd`.
- The final image contains `/headlamp/headlamp-server`, `/headlamp/frontend`,
  `/headlamp/plugins`, and the upstream LICENSE/NOTICE.
- `cmd/k8s-headlamp` supervises the upstream server on `127.0.0.1:4466`, watches the
  shared kubeconfig hash, and restarts the server when the portal rewrites it. It also
  implements the `-healthcheck` mode used by the chart's exec probes.
- The portal's `/headlamp/*` reverse proxy is the authentication boundary. It mints a
  per-user, per-cluster token, filters `/config` to the page's read-capable cluster
  (falling back to all read-capable clusters when no page cluster cookie exists),
  sets the multiplexer cookie, and blocks Headlamp's port-forward and service-proxy
  backend routes. Keeping `/config` to one cluster hides Headlamp's multi-cluster
  Home/All Clusters chooser. Headlamp never sees the portal session cookie or a user
  credential.
- The proxy answers Headlamp's `/clusters/<name>/me` itself with the portal identity.
  Headlamp parses that endpoint's bearer token as a JWT, but the Manage token is
  deliberately opaque; forwarding `/me` produced a 401 on every Manage page load.
- For a Headlamp page request, the proxy computes the user's namespace scope from
  their read-capable grants (union of grant namespaces; `cluster-admin` or `*` means
  unrestricted) and injects a small pre-boot script before `</head>`. The script merges
  `allowedNamespaces` into Headlamp's localStorage key `cluster_settings.<cluster>`,
  clears `allowedNamespacesSelector`, and drops a saved namespace filter that is no
  longer in scope. The HTML response is `Cache-Control: no-store`. This is a UI
  convenience only: the gateway's impersonation and backend RBAC remain the
  authorization boundary.
- The sidecar runs with an empty plugins directory. The plugin catalog, installer and
  login/OIDC screens are not part of this integration.

The proxy and chart code are in `internal/portal/manage_proxy.go`,
`internal/portal/manage_handlers.go`, `internal/portal/headlamp_config.go`,
`cmd/k8s-headlamp/`, and `charts/k8s-access-platform/`. They are not vendored files.

## 3. Frontend patch inventory

These are the **only** files changed under `third_party/headlamp` (relative to the
subtree import):

| File | Change | Why |
|---|---|---|
| `frontend/src/index.tsx` | Calls `registerK8sAccessTheme()` and `registerK8sAccessPlugin()` before `createRoot` | First render already uses the forced theme and branding |
| `frontend/src/k8sAccessTheme.ts` | Registers the `k8s-access` app theme | Portal colors, surfaces, radius, font, forced light theme, terminal surface and readable amber |
| `frontend/src/k8sAccessTheme.css` | Surface, typography, top-bar and status-badge overrides | Match the workspace mockup; win over Headlamp's inline `sx` styles |
| `frontend/src/k8sAccessPlugin.tsx` | Static chooser, Manage logo, app-bar action filter, plugin sidebar/route filters | One-cluster Manage view, portal branding, no plugin installer |
| `frontend/src/k8sAccessTheme.test.tsx` | Tests for the theme, chooser, logo, filters and app-bar processor | Guards the extension points |
| `frontend/src/i18n/config.ts` | Enables `nonExplicitSupportedLngs` | Resolves browser locales such as `zh-CN` and `en-US` to supported `zh` and `en` instead of falling through to another preference |
| `frontend/src/i18n/config.test.ts` | Tests region-variant locale resolution | Guards the browser-language fallback behavior |
| `frontend/src/components/common/Label.tsx` | Adds the `status-label` class to `StatusLabel` | Lets the theme set a compact status badge without inline-style conflicts |
| `frontend/src/components/pod/List.tsx` | Shrinks the per-container status dots to 10 px and adds stable test ids | Compact status cell in the Pods table |
| `frontend/src/components/common/LogViewer.tsx` | Sets xterm `fontSize` 12 px, line height 1.4, monospace stack, 12 px padding; strengthens light-theme search highlights; refits the terminal with a `ResizeObserver` while preserving the viewport position; exports `clearLogTerminal` and `replaceLogTerminal` to reset xterm's user-scrolling latch after clear/rewrite | More readable Pod logs window, fitting when the Headlamp sidebar resizes, and following the bottom after a clear, rewrite or stream restart |
| `frontend/src/components/common/Resource/logSeverityFilter.ts` | Adds `colorizeLogLine`: colors the first token of each line as a start marker (cyan, or a supplied pod color) and colors the first severity token; timestamps follow the same first-token rule | Line starts and level tokens are easy to scan without changing app ANSI output |
| `frontend/src/components/common/Resource/logSeverityFilter.test.ts` | Tests the timestamp and level coloring | Guards the log formatting rules |
| `frontend/src/components/pod/Details.tsx` | Applies `colorizeLogLine` before writing logs to xterm; defaults pod log timestamps off; clears the terminal through `clearLogTerminal` | Colors the Pod logs stream, avoids duplicate timestamps in app logs, and keeps follow-on logs scrolled to the bottom |
| `frontend/src/components/common/Resource/LogsButton.tsx` | Exports `isLoggableWorkload`; defaults workload log timestamps off; resets scrolled-up scrolling with `replaceLogTerminal`; gives each pod a distinct `[pod]` prefix color in all-pods view; applies `colorizeLogLine` to workload log output | Reused by the row action; consistent timestamp default and line coloring; distinguishes pods and keeps workload logs at the bottom in follow mode |
| `frontend/src/components/activity/Activity.tsx` | Raises floating activity windows above the sticky details header (z-index 20+ instead of 4+) | `?view=logs` from the Pod menu opens with the log toolbar visible |
| `frontend/src/lib/k8s/pod.ts` | Buffers WebSocket log chunks and emits complete lines | Long log lines are split across frames, which previously broke pod prefixes, severity filtering, timestamp sorting and line formatting |
| `frontend/src/components/common/Resource/LogsButton.test.tsx` | Updates the timestamp toggle expectation for the new default | Guards the timestamp control |
| `frontend/src/components/common/Resource/ShowLogsMenuItem.tsx` | **New** row-menu item for Pods and pod-owning workloads | Show logs in the three-dot menu |
| `frontend/src/components/common/Resource/PodExecMenuItem.tsx` | **New** row-menu item for Pods | Terminal / Exec in the three-dot menu |
| `frontend/src/components/common/Resource/ResourceTable.tsx` | Adds the Show logs, Terminal / Exec and Node shell default row actions, with Show logs first | Makes the actions available in every resource table |
| `frontend/src/components/common/NamespacesAutocomplete.tsx` | Removes the fixed 12-character namespace slice; uses a single-line ellipsis and full-value tooltip | Show as much of a namespace name as the field can fit |
| `frontend/src/components/node/NodeShellAction.tsx` | Labels the action **Node shell** instead of **Debug Node** | Matches the Node Shell Settings page |
| `frontend/src/i18n/locales/en/glossary.json` | Adds the two **Node shell** keys | English labels for the renamed action |

### 3.1 Theme

`frontend/src/k8sAccessTheme.ts` defines:

- `K8S_ACCESS_THEME_NAME = 'k8s-access'`;
- primary `#1677ff`, link `#1677ff`, text `#1f2329`;
- background `#f5f5f5`, surface `#ffffff`, muted `#fafafa`;
- terminal background `#fbfcfd`, foreground `#1f2329`, cursor `#1677ff`, amber `#b45309`, muted timestamp/debug gray `#64748b`;
- white sidebar with `#e8f1ff` selected background and `#0958d9` selected text;
- white navbar, radius 8, sentence-case buttons, the portal's system font stack.

The theme name must stay in sync with **`manageForcedTheme`** in
`internal/portal/manage_proxy.go`; the proxy rewrites `/config` to `forceTheme` and
`defaultLightTheme = k8s-access`.

### 3.2 Stylesheet

`frontend/src/k8sAccessTheme.css` is a surface pass, not a component rewrite:

- table header `#fafafa`, `#f0f0f0` borders and row hover;
- 32 px buttons, inputs and table controls;
- Ant Design success/warning/error colors for chips and alerts;
- a compact typography scale: `h1` 20 px, `h2` 18 px, body 14 px, table text 13 px,
  status badges 12 px with the component's native 4 px / 8 px padding, captions 12 px;
- a 52 px Headlamp top bar: 50 px toolbar plus the AppBar's 1 px top and bottom borders;
- `.status-label` sets the shared `StatusLabel` (event reasons, pod phases, conditions)
  to 12 px and a 6 px radius. It deliberately leaves the component's native `4px 8px`
  padding alone: replacing that padding made the Pods page repaint continuously when
  Chrome DevTools opened. The Pod list's per-container dots are 10 px with a 3 px gap;
  the badge-to-dots gap is 6 px.

Most rules use `!important` because Headlamp writes the affected values through MUI
`sx`/emotion classes after this stylesheet. Re-check these selectors on every upgrade.

### 3.3 Plugin registrations

`frontend/src/k8sAccessPlugin.tsx` registers:

- `registerClusterChooser(K8sAccessClusterChooser)` — a static cluster label, used as
  defense in depth even though the top-bar cluster action is also removed;
- `registerAppLogo(K8sAccessLogo)` — the blue **Manage** wordmark;
- `registerAppBarAction({ id: 'k8s-access-app-bar', processor: ... })` — removes
  `DefaultAppBarAction.CLUSTER` and `DefaultAppBarAction.USER`; keeps Settings, search
  and notifications;
- `registerHomeSidebarEntryFilter` — removes the `plugins` settings entry;
- `registerRouteFilter` — removes `/settings/plugins` and every nested route.

The app-bar processor is registered through `registerAppBarAction`. Upstream also
pushes the processor object into `appBarActions`; the top bar ignores non-renderable
entries, so this is harmless but worth rechecking if upstream changes that API.

### 3.4 Resource row actions

`ResourceTable`'s default actions run in this order: **Show logs**, **Terminal / Exec**,
**Node shell**, Restart, Scale, Edit, Download, View YAML, Delete. Actions that do not
apply to a kind render nothing, so the first visible item is the most relevant one.

`ShowLogsMenuItem`:

- **Pod** → navigates to the `Pod` route with `?view=logs`; `PodDetails` sees the query
  and opens its existing log activity.
- **Deployment, StatefulSet, DaemonSet, ReplicaSet, Job** → calls the existing
  `launchWorkloadLogs`, which aggregates the workload's pods.
- Every other kind renders nothing, so the menu has no empty entry.

`PodExecMenuItem` is Pod-only and gated by `AuthVisible` (`create` pods, `get`
`pods/exec`). It navigates to the Pod route with `?view=exec`, and `PodDetails` opens
its existing terminal activity.

`NodeShellAction` is reused in the row menu with `buttonStyle="menu"`; the node table
shows **Node shell** first, alongside the existing header bug icon. It is gated by
`create` pods and `get` `pods/exec` in the node-shell namespace.

Scale and Restart remain Headlamp's default actions. They appear only where Kubernetes
supports them:

| Resource | Show logs | Terminal / Exec | Node shell | Restart | Scale |
|---|---|---|---|---|---|
| Pod | yes | yes | no | no | no |
| Deployment | yes | no | no | yes | yes |
| StatefulSet | yes | no | no | yes | yes |
| DaemonSet | yes | no | no | yes | no (no replica count) |
| ReplicaSet | yes | no | no | no | yes |
| Job | yes | no | no | no | no |
| Node | no | no | yes | no | no |

Restart and Scale are permission-gated by Headlamp's `AuthVisible`: Restart needs
`patch`; Scale needs `patch` on the `scale` subresource.

### 3.5 Namespace filter label

Headlamp's namespace Autocomplete used a hard-coded 12-character limit, so a long
namespace was cut to 12 characters even when the 15rem field had free space. The patch
renders the full selected namespace (or comma-joined namespaces), lets the text box fill
the available width, and uses `text-overflow: ellipsis` plus a tooltip with the full
value. The old `+N` counter is not needed: the ellipsis and tooltip cover the hidden
suffix. When more than one namespace is selected, a small count pill shows the total next
to the ellipsized list. When a value is selected, the filter root switches to
`flex-wrap: nowrap` and shrinks the empty input, so it stays on one row instead of adding
a blank line below the name.

### 3.6 Node shell label

`NodeShellAction.tsx` now uses the keys **Node shell** and
**Node shell is not supported in this OS: {{ nodeOS }}**. The action itself is unchanged:
it appears as the bug icon in a node's header actions and requires `create` pods plus
`get` on `pods/exec` in the node-shell namespace (default `default`).

## 4. Upgrade procedure

1. **Record the current state.** From a clean branch:

   ```bash
   git diff e839b6f2..HEAD -- third_party/headlamp > /tmp/k8s-access-headlamp.patch
   ```

   Keep the patch until the upgrade is verified. It is a reference for every local
   change, not a file to apply blindly.

2. **Pull the new upstream tag** with the same subtree prefix. Use the configured
   network path for GitHub (this environment may need its SOCKS proxy):

   ```bash
   git subtree pull --prefix=third_party/headlamp \
     https://github.com/headlamp-k8s/headlamp.git vX.Y.Z --squash \
     -m "chore: update vendored Headlamp to vX.Y.Z"
   ```

3. **Resolve conflicts by intent, not by side.** Re-apply the 14 files in section 3.
   Expect conflicts in `index.tsx`, `Label.tsx`, `LogsButton.tsx`, `ResourceTable.tsx`
   and `NodeShellAction.tsx`. Keep upstream's new structure and port our patch onto it.

4. **Verify every extension point** before building. If any of these moved, adapt the
   patch and update this document:

   - `registerAppTheme`, `registerClusterChooser`, `registerAppLogo`,
     `registerAppBarAction` and `registerHomeSidebarEntryFilter` still exported by
     `frontend/src/plugin/registry.tsx`;
   - `DefaultAppBarAction.CLUSTER` and `.USER` IDs unchanged;
   - `StatusLabel` still renders a span that accepts a `className`;
   - `ResourceTable`'s default `RowAction` signature still passes `{ item, closeMenu }`;
   - `LogsButton` still exports `launchWorkloadLogs` and a workload type guard;
   - `PodDetails` still reads `?view=logs` and `?view=exec`;
   - `NodeShellAction` still accepts a `buttonStyle` and `AuthVisible` still accepts
     `subresource`;
   - `/config` still accepts `forceTheme` and `defaultLightTheme`;
   - the AppBar still has a 1 px top and bottom border (the 50 px toolbar math).

5. **Build the vendored frontend**:

   ```bash
   cd third_party/headlamp/frontend
   npm ci && npm run build
   ```

   The production image uses `npm ci --omit=dev`; use a full `npm ci` when running the
   vitest suite. The build writes `frontend/build/` (ignored by git).

6. **Run the repository gate and the live Manage smoke**:

   ```bash
   ./tests/run.sh
   ./tests/go.sh -count=1
   cd web && npm run test:unit && npm run build && npx playwright test
   ```

   For the live Manage suite, load `.env.local` and set
   `E2E_MANAGE_URL="$E2E_BASE_URL"` before running
   `npx playwright test e2e/manage.spec.ts`. The suite covers the forced theme, the
   52 px bar, the 20 px `h1`, the 13 px table text, the 12 px status badges and 10 px
   container dots, the missing cluster/account
   controls, Show logs, Node shell, watch, logs and exec.

7. **Update this document** with the new version, upstream commit and any changed
   selectors or extension points.

## 5. Testing the vendored patches

- The vitest file is `third_party/headlamp/frontend/src/k8sAccessTheme.test.tsx`.
  Run it with `npx vitest run src/k8sAccessTheme.test.tsx` from the frontend directory
  after a full `npm ci`.
- The portal e2e suite is the primary guard for the integration. The mocked
  `manage.spec.ts` checks tab gating; the live suite (opt-in) checks the real iframe,
  theme, row actions and node shell.
- Do not commit `third_party/headlamp/frontend/build/` or `node_modules/`.

## 6. Non-goals and known limits

- No Helm management in v1. Headlamp's Helm pages are an upstream plugin and plugins
  are disabled.
- No plugin catalog, plugin installer or Headlamp login/OIDC.
- No Headlamp backend patches; all authorization is enforced by the portal proxy and
  the gateway's impersonation/RBAC.
- No component rewrite to Ant Design. The theme is a token/surface pass; Material
  components and icons remain.
- The top-bar height and typography rules depend on Headlamp's current DOM and emotion
  output. Re-measure them on every upgrade rather than assuming the CSS still applies.
