import { expect, test, type Frame, type Page } from '@playwright/test';

const me = {
  user: {
    id: 'u1',
    email: 'alex@example.com',
    display_name: 'Alex Morgan',
    enabled: true,
    is_admin: false,
    must_change_password: false,
    sso_linked: false,
  },
  groups: ['platform'],
  auth_method: 'local',
};

const ready = {
  id: 'c1',
  name: 'c1',
  description: 'Ready cluster',
  access_mode: 'direct',
  validation_state: 'Ready',
  disabled: false,
  has_access: true,
  can_create: true,
  grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
  kubeconfigs: [],
};

const pending = {
  id: 'c2',
  name: 'c2',
  description: 'Pending cluster',
  access_mode: 'tunnel',
  validation_state: 'Pending',
  disabled: false,
  has_access: true,
  can_create: false,
  grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
  kubeconfigs: [],
};

type ManageStatus = { enabled: boolean; available: boolean } | 'error';

async function signedIn(page: Page, manageStatus: ManageStatus) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(me) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [ready, pending], orphaned_clusters: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/status', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        enabled: true,
        configured: true,
        console_available: true,
        ai_enabled: true,
      }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [{ id: 'c1', name: 'c1', description: 'Ready cluster' }] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [] }),
    }),
  );
  if (manageStatus === 'error') {
    await page.route('**/k8s-access/api/v1/me/manage/status', (route) =>
      route.fulfill({
        status: 500,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'status unavailable' }),
      }),
    );
  } else {
    await page.route('**/k8s-access/api/v1/me/manage/status', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(manageStatus),
      }),
    );
  }
  // The iframe targets the proxied Headlamp app, which this spec does not run.
  await page.route('**/k8s-access/headlamp/**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'text/html',
      body: '<!doctype html><html><body>Manage stub</body></html>',
    }),
  );
}

test('the Manage tab shows the scoped iframe', async ({ page }) => {
  await signedIn(page, { enabled: true, available: true });
  const statusRequest = page.waitForRequest('**/k8s-access/api/v1/me/manage/status');
  await page.goto('/#/cluster/c1/manage');

  const request = await statusRequest;
  expect(request.method()).toBe('GET');
  expect(new URL(request.url()).pathname).toBe('/k8s-access/api/v1/me/manage/status');

  await expect(page.getByRole('tab', { name: 'Manage' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
  const frame = page.locator('iframe[title="Manage c1"]');
  await expect(frame).toBeVisible();
  await expect(frame).toHaveAttribute('src', '/k8s-access/headlamp/c/c1/');

  // The iframe fills the pane instead of leaving a fixed-height box.
  const height = await frame.evaluate((element) => element.getBoundingClientRect().height);
  expect(height).toBeGreaterThan(300);
});

test('a status-disabled deployment hides the Manage tab', async ({ page }) => {
  await signedIn(page, { enabled: false, available: false });
  await page.goto('/#/cluster/c1/manage');

  await expect(page).toHaveURL(/#\/cluster\/c1\/console/);
  await expect(page.getByRole('tab', { name: 'Manage' })).toHaveCount(0);
  await expect(
    page.getByText('Manage is not available; opened Console instead.'),
  ).toBeVisible();
});

test('an unhealthy sidecar hides the Manage tab', async ({ page }) => {
  await signedIn(page, { enabled: true, available: false });
  await page.goto('/#/cluster/c1/manage');

  await expect(page).toHaveURL(/#\/cluster\/c1\/console/);
  await expect(page.getByRole('tab', { name: 'Manage' })).toHaveCount(0);
});

test('a status request failure hides the Manage tab', async ({ page }) => {
  await signedIn(page, 'error');
  await page.goto('/#/cluster/c1/manage');

  await expect(page).toHaveURL(/#\/cluster\/c1\/console/);
  await expect(page.getByRole('tab', { name: 'Manage' })).toHaveCount(0);
});

test('a non-Ready cluster has no Manage tab', async ({ page }) => {
  await signedIn(page, { enabled: true, available: true });
  await page.goto('/#/cluster/c2/manage');

  await expect(page).toHaveURL(/#\/cluster\/c2\/access/);
  await expect(page.getByRole('tab', { name: 'Manage' })).toHaveCount(0);
  await expect(page.getByRole('tab', { name: 'Access' })).toHaveAttribute(
    'aria-selected',
    'true',
  );
});

test('Manage is the default tab when the status is available', async ({ page }) => {
  await signedIn(page, { enabled: true, available: true });
  await page.goto('/#/cluster/c1');

  await expect(page).toHaveURL(/#\/cluster\/c1\/manage/);
  await expect(page.locator('iframe[title="Manage c1"]')).toBeVisible();
});

test('Manage restores the Headlamp route after a refresh', async ({ page }) => {
  await signedIn(page, { enabled: true, available: true });
  await page.goto('/#/cluster/c1/manage');

  const iframe = page.locator('iframe[title="Manage c1"]');
  const handle = await iframe.elementHandle();
  const frame = await handle!.contentFrame();
  await frame!.evaluate(() =>
    history.pushState({}, '', '/k8s-access/headlamp/c/c1/pods?view=list'),
  );
  await expect
    .poll(() => page.evaluate(() => sessionStorage.getItem('k8s-access.manage.path.c1')))
    .toBe('/pods?view=list');

  await page.reload();
  await expect(iframe).toHaveAttribute(
    'src',
    '/k8s-access/headlamp/c/c1/pods?view=list',
  );
});

// ---- live Manage smoke (opt-in) -------------------------------------------------
//
// These tests need a running deployment with Manage enabled and a healthy Headlamp
// sidecar. They skip unless E2E_MANAGE_URL is set so the default `npx playwright
// test` run stays fully mocked and offline.
//
// Required environment:
//   E2E_MANAGE_URL             Portal base URL with Manage enabled, e.g.
//                              https://ci.example/my/k8s-access
//   E2E_MANAGE_EMAIL           Account for the checks (falls back to E2E_EMAIL)
//   E2E_MANAGE_PASSWORD        Password for that account (falls back to E2E_PASSWORD)
//
// Optional environment:
//   E2E_MANAGE_CLUSTER         Cluster name to use; defaults to the first Ready cluster
//                              the account can open.
//   E2E_MANAGE_NAMESPACE       Namespace for the watch/logs/exec checks; defaults to
//                              `my`, then `default`.
//   E2E_MANAGE_SCOPED_EMAIL    Namespace-scoped account. The permission-message test
//   E2E_MANAGE_SCOPED_PASSWORD skips unless both are set.
//
// The checks are written to tolerate an account with read-only grants: the watch check
// needs pod-create permission and the exec check needs pods/exec; each skips with a
// clear reason when the deployment's RBAC does not grant it.

const manageURL = (process.env.E2E_MANAGE_URL ?? '').replace(/\/+$/, '');
const manageEmail = process.env.E2E_MANAGE_EMAIL || process.env.E2E_EMAIL || '';
const managePassword = process.env.E2E_MANAGE_PASSWORD || process.env.E2E_PASSWORD || '';
const scopedEmail = process.env.E2E_MANAGE_SCOPED_EMAIL || '';
const scopedPassword = process.env.E2E_MANAGE_SCOPED_PASSWORD || '';

interface AccessCluster {
  id: string;
  name: string;
  validation_state: string;
  disabled: boolean;
  has_access: boolean;
}

interface ManagedPod {
  metadata: { name: string; namespace: string };
  spec?: { containers?: { name: string }[] };
  status?: { phase?: string };
}

/** Signs in through the portal form or the identity provider, like the live suite. */
async function signInToManage(page: Page, email: string, password: string) {
  await page.goto(manageURL);
  if (page.url().startsWith(manageURL)) {
    await page.getByLabel('Email').fill(email);
    await page.getByLabel('Password').fill(password);
  } else {
    // Keycloak's login form; getByLabel('Password') also matches "Show password".
    await page.locator('input#username').fill(email);
    await page.locator('input#password').fill(password);
  }
  await page.getByRole('button', { name: /^sign in$/i }).click();
  await expect(page.locator('.app-sider')).toBeVisible({ timeout: 60_000 });
}

/** Fails early with a precise message when the deployment is not ready for Manage. */
async function assertManageEnabled(page: Page) {
  const response = await page.request.get(`${manageURL}/api/v1/me/manage/status`);
  expect(response.ok(), `GET manage/status returned ${response.status()}`).toBeTruthy();
  const status = await response.json();
  expect(status.enabled, 'Manage is not enabled on this deployment').toBe(true);
  expect(status.available, 'the Headlamp sidecar is not healthy on this deployment').toBe(true);
}

/** Returns the Ready, enabled clusters the signed-in account can open, pinned first. */
async function readyClusters(page: Page): Promise<AccessCluster[]> {
  const response = await page.request.get(`${manageURL}/api/v1/me/access`);
  expect(response.ok(), `GET /api/v1/me/access returned ${response.status()}`).toBeTruthy();
  const body = await response.json();
  const pinned = process.env.E2E_MANAGE_CLUSTER;
  return ((body.clusters ?? []) as AccessCluster[]).filter(
    (cluster) =>
      cluster.has_access &&
      !cluster.disabled &&
      cluster.validation_state === 'Ready' &&
      (!pinned || cluster.name === pinned),
  );
}

/** Opens the Manage tab on one cluster and waits for Headlamp's shell and label. */
async function openManageTab(page: Page, cluster: AccessCluster) {
  await page.goto(`${manageURL}/#/cluster/${encodeURIComponent(cluster.id)}/manage`);
  const tab = page.getByRole('tab', { name: 'Manage' });
  await expect(tab).toBeVisible({ timeout: 30_000 });
  await expect(tab).toHaveAttribute('aria-selected', 'true', { timeout: 30_000 });

  const iframe = page.locator(`iframe[title="Manage ${cluster.name}"]`);
  await expect(iframe).toBeVisible({ timeout: 60_000 });
  const frame = page.frameLocator(`iframe[title="Manage ${cluster.name}"]`);
  await expect(frame.locator('nav[aria-label="Appbar Tools"]')).toBeVisible({ timeout: 60_000 });
  await expect(frame.locator('svg[aria-label="Manage"]')).toBeVisible({ timeout: 30_000 });
  // The portal owns the cluster name and the session, so Headlamp's duplicate
  // chooser and account menu are removed. Settings stays for namespace/table prefs.
  await expect(frame.getByTestId('k8s-access-cluster-label')).toHaveCount(0);
  await expect(frame.getByRole('button', { name: 'Account of current user' })).toHaveCount(0);
  await expect(frame.getByRole('button', { name: 'Settings' })).toBeVisible();
  return { iframe, frame };
}

async function signInAndOpenManage(page: Page) {
  await signInToManage(page, manageEmail, managePassword);
  await assertManageEnabled(page);
  const clusters = await readyClusters(page);
  expect(
    clusters.length,
    'the account has no Ready, accessible cluster; point E2E_MANAGE_CLUSTER at one',
  ).toBeGreaterThan(0);
  const cluster = clusters[0];
  return { cluster, ...(await openManageTab(page, cluster)) };
}

/** The Frame object for the Manage iframe, which unlike frameLocator can navigate. */
async function manageFrame(page: Page, clusterName: string): Promise<Frame> {
  const handle = await page.locator(`iframe[title="Manage ${clusterName}"]`).elementHandle();
  expect(handle, 'the Manage iframe is not attached').not.toBeNull();
  const frame = await handle!.contentFrame();
  expect(frame, 'the Manage iframe has no content frame').not.toBeNull();
  return frame!;
}

/** Calls Headlamp's Kubernetes API through the portal proxy with the page's cookies. */
async function manageFetch(
  page: Page,
  cluster: string,
  path: string,
  init: { method?: string; body?: unknown } = {},
): Promise<{ status: number; body: string }> {
  return page.evaluate(
    async ({ base, cluster, path, method, body }) => {
      const response = await fetch(
        `${base}/headlamp/clusters/${encodeURIComponent(cluster)}${path}`,
        {
          method: method ?? 'GET',
          credentials: 'same-origin',
          headers: body === undefined ? undefined : { 'Content-Type': 'application/json' },
          body: body === undefined ? undefined : JSON.stringify(body),
        },
      );
      return { status: response.status, body: await response.text() };
    },
    { base: manageURL, cluster, path, method: init.method, body: init.body },
  );
}

function namespaceCandidates(): string[] {
  return [
    ...new Set([process.env.E2E_MANAGE_NAMESPACE, 'my', 'default'].filter(Boolean)),
  ] as string[];
}

async function listPods(
  page: Page,
  cluster: string,
  namespace: string,
): Promise<ManagedPod[] | null> {
  const result = await manageFetch(
    page,
    cluster,
    `/api/v1/namespaces/${encodeURIComponent(namespace)}/pods`,
  );
  if (result.status !== 200) return null;
  try {
    return (JSON.parse(result.body).items ?? []) as ManagedPod[];
  } catch {
    return null;
  }
}

/** Finds a running pod with a container; prefers the portal's own workload. */
async function findRunningPod(page: Page, cluster: string) {
  for (const namespace of namespaceCandidates()) {
    const pods = await listPods(page, cluster, namespace);
    if (!pods) continue;
    const running = pods.filter(
      (pod) => pod.status?.phase === 'Running' && (pod.spec?.containers?.length ?? 0) > 0,
    );
    const preferred =
      running.find((pod) => /portal|gateway|k8s-access/i.test(pod.metadata.name)) ?? running[0];
    if (preferred) return { namespace, name: preferred.metadata.name };
  }
  return null;
}

// The portal, gateway and executor images are distroless: they have no /bin/sh, so
// Headlamp's terminal cannot start a shell in them. The exec check therefore targets a
// workload that normally ships one and never a k8s-access pod.
const SHELL_POD_PATTERN = /postgres|keycloak|gitea|jenkins|file-server|redis|valkey/i;
const K8S_ACCESS_POD_PATTERN = /portal|gateway|executor|k8s-access/i;

function isShellPod(pod: ManagedPod): boolean {
  return (
    pod.status?.phase === 'Running' &&
    (pod.spec?.containers?.length ?? 0) > 0 &&
    !K8S_ACCESS_POD_PATTERN.test(pod.metadata.name) &&
    SHELL_POD_PATTERN.test(pod.metadata.name)
  );
}

/** Lists pods across namespaces; null when the account cannot read cluster-wide. */
async function listAllPods(page: Page, cluster: string): Promise<ManagedPod[] | null> {
  const result = await manageFetch(page, cluster, '/api/v1/pods');
  if (result.status !== 200) return null;
  try {
    return (JSON.parse(result.body).items ?? []) as ManagedPod[];
  } catch {
    return null;
  }
}

/**
 * Finds a running pod that is likely to have a POSIX shell for the exec check. Prefers a
 * cluster-wide list and falls back to the candidate namespaces when that is forbidden.
 * Returns null when only shell-less workloads (such as the k8s-access pods) are running,
 * so the test can skip with a clear reason.
 */
async function findExecPod(page: Page, cluster: string) {
  const all = await listAllPods(page, cluster);
  const fromAll = all?.find(isShellPod);
  if (fromAll) {
    return { namespace: fromAll.metadata.namespace, name: fromAll.metadata.name };
  }
  for (const namespace of namespaceCandidates()) {
    const pods = await listPods(page, cluster, namespace);
    const preferred = pods?.find(isShellPod);
    if (preferred) return { namespace, name: preferred.metadata.name };
  }
  return null;
}

function watchPodSpec(namespace: string, name: string) {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: {
      name,
      namespace,
      labels: { 'app.kubernetes.io/managed-by': 'k8s-access-e2e' },
    },
    spec: {
      // The object is what the watch must surface; the image never needs to pull.
      containers: [{ name: 'pause', image: 'registry.k8s.io/pause:3.9' }],
      restartPolicy: 'Never',
    },
  };
}

async function deletePod(page: Page, cluster: string, namespace: string, name: string) {
  await manageFetch(
    page,
    cluster,
    `/api/v1/namespaces/${encodeURIComponent(namespace)}/pods/${encodeURIComponent(name)}`,
    { method: 'DELETE' },
  ).catch(() => undefined);
}

test.describe('live Manage', () => {
  test.skip(
    !manageURL || !manageEmail || !managePassword,
    'set E2E_MANAGE_URL and E2E_MANAGE_EMAIL/E2E_MANAGE_PASSWORD (or E2E_EMAIL/E2E_PASSWORD) to run the live Manage smoke',
  );

  test('the Manage tab loads Headlamp and survives tab switches and reload', async ({ page }) => {
    test.setTimeout(180_000);
    const { cluster, iframe, frame } = await signInAndOpenManage(page);

    // Headlamp rendered with the portal branding and no duplicate cluster/account
    // controls in its top bar.
    await expect(frame.locator('svg[aria-label="Manage"]')).toBeVisible();
    await expect(frame.getByTestId('k8s-access-cluster-label')).toHaveCount(0);
    await expect(frame.getByRole('button', { name: 'Account of current user' })).toHaveCount(0);
    // The plugin catalog/installer is removed from the vendored UI.
    await expect(frame.getByRole('link', { name: /plugins/i })).toHaveCount(0);
    await expect(frame.locator('a[href*="/settings/plugins"]')).toHaveCount(0);

    // Showing another tab hides the iframe but keeps the same document mounted.
    await frame.locator('body').evaluate((body) => {
      (body as HTMLElement).dataset.manageMarker = 'kept';
    });
    await page.getByRole('tab', { name: 'Access' }).click();
    await expect(iframe).toBeHidden();
    await page.getByRole('tab', { name: 'Manage' }).click();
    await expect(iframe).toBeVisible();
    await expect(frame.locator('body')).toHaveAttribute('data-manage-marker', 'kept');

    // Navigate inside Headlamp, then refresh the portal. The iframe must reopen the
    // same Headlamp route, not its root.
    const manage = await manageFrame(page, cluster.name);
    await manage.goto(
      `${manageURL}/headlamp/c/${encodeURIComponent(cluster.name)}/pods`,
    );
    await expect(manage.locator('tbody tr').first()).toBeVisible({ timeout: 60_000 });
    // The parent polls the iframe every 500 ms; let one tick record the path.
    await page.waitForTimeout(700);

    await page.reload();
    await expect(page).toHaveURL(new RegExp(`#/cluster/${cluster.id}/manage`));
    await expect(iframe).toBeVisible({ timeout: 60_000 });
    const reloaded = await manageFrame(page, cluster.name);
    await expect(reloaded.locator('svg[aria-label="Manage"]')).toBeVisible({
      timeout: 60_000,
    });
    await expect
      .poll(() => reloaded.url())
      .toContain(`/headlamp/c/${encodeURIComponent(cluster.name)}/pods`);
  });

  test('SSO re-login returns to the pre-login route', async ({ page, context }) => {
    test.setTimeout(180_000);
    await signInToManage(page, manageEmail, managePassword);
    await page.goto(`${manageURL}/#/access`);
    await expect(page.getByRole('heading', { name: 'My kubeconfigs' })).toBeVisible();

    // Force the next /me call to fail, which sends the browser through OIDC again.
    await context.clearCookies({ name: 'k8s_access_session' });
    await page.reload();
    const username = page.locator('input#username');
    try {
      await username.waitFor({ timeout: 10_000 });
      await username.fill(manageEmail);
      await page.locator('input#password').fill(managePassword);
      await page.getByRole('button', { name: /^sign in$/i }).click();
    } catch {
      // The IdP still has its own session; the callback returns without a form.
    }
    await expect(page.locator('.app-sider')).toBeVisible({ timeout: 60_000 });
    await expect(page).toHaveURL(/#\/access$/);
    await expect(page.getByRole('heading', { name: 'My kubeconfigs' })).toBeVisible();
  });

  test('the Manage theme uses the compact typography and 52px bar', async ({ page }) => {
    test.setTimeout(180_000);
    const { cluster, frame } = await signInAndOpenManage(page);

    const appBar = frame.locator('nav[aria-label="Appbar Tools"]');
    const barHeight = await appBar.evaluate(
      (element) => element.getBoundingClientRect().height,
    );
    expect(barHeight).toBe(52);

    // The page's "Events" section is the h1; "Overview" is an h2 in Headlamp.
    const heading = frame.locator('h1').first();
    await expect(heading).toBeVisible();
    expect(await heading.evaluate((element) => getComputedStyle(element).fontSize)).toBe('20px');

    const cell = frame.locator('.MuiTableCell-root').first();
    await expect(cell).toBeVisible({ timeout: 30_000 });
    expect(await cell.evaluate((element) => getComputedStyle(element).fontSize)).toBe('13px');

    const badge = frame.locator('.status-label').first();
    await expect(badge).toBeVisible({ timeout: 30_000 });
    const badgeStyle = await badge.evaluate((element) => {
      const style = getComputedStyle(element);
      return {
        fontSize: style.fontSize,
        padding: style.padding,
        borderRadius: style.borderRadius,
        height: element.getBoundingClientRect().height,
      };
    });
    expect(badgeStyle.fontSize).toBe('12px');
    // The component's native padding is intentionally kept: overriding it caused a
    // continuous repaint when DevTools opened.
    expect(badgeStyle.padding).toBe('4px 8px');
    expect(badgeStyle.borderRadius).toBe('6px');
    expect(badgeStyle.height).toBeLessThan(34);

    // The per-container dots beside a Pod's status also shrink to 10 px.
    const manage = await manageFrame(page, cluster.name);
    await manage.goto(
      `${manageURL}/headlamp/c/${encodeURIComponent(cluster.name)}/pods`,
    );
    const status = manage.getByTestId('pod-status').first();
    await expect(status).toBeVisible({ timeout: 30_000 });
    expect(await status.evaluate((element) => getComputedStyle(element).gap)).toBe('6px');

    const dots = manage.getByTestId('pod-container-statuses').first();
    await expect(dots).toBeVisible({ timeout: 30_000 });
    expect(await dots.evaluate((element) => getComputedStyle(element).gap)).toBe('3px');
    const widths = await dots
      .locator('svg')
      .evaluateAll((elements) => elements.map((element) => element.getBoundingClientRect().width));
    expect(widths.length).toBeGreaterThan(0);
    for (const width of widths) {
      expect(Math.round(width)).toBe(10);
    }
  });

  test('the namespace filter shows a long name that fits the field', async ({ page }) => {
    test.setTimeout(180_000);
    const { cluster } = await signInAndOpenManage(page);
    const frame = await manageFrame(page, cluster.name);
    await frame.goto(
      `${manageURL}/headlamp/c/${encodeURIComponent(cluster.name)}/pods`,
    );

    const response = await manageFetch(page, cluster.name, '/api/v1/namespaces');
    expect(response.status).toBe(200);
    const names: string[] = JSON.parse(response.body).items.map(
      (item: { metadata: { name: string } }) => item.metadata.name,
    );
    const longest = [...names].sort((a, b) => b.length - a.length)[0];
    expect(longest.length).toBeGreaterThan(12);

    const combo = frame.getByRole('combobox', { name: /Namespaces/i }).first();
    await expect(combo).toBeVisible({ timeout: 60_000 });
    await combo.click();
    await combo.fill(longest);
    await frame.getByRole('option', { name: longest }).click();

    const root = combo.locator(
      'xpath=ancestor::div[contains(@class,"MuiAutocomplete-root")]',
    );
    const tag = root.getByTestId('selected-namespaces-text');
    await expect(tag).toBeVisible();
    await expect(tag).toHaveText(longest);
    const style = await tag.evaluate((element) => {
      const computed = getComputedStyle(element);
      return {
        overflow: computed.overflow,
        textOverflow: computed.textOverflow,
        whiteSpace: computed.whiteSpace,
      };
    });
    expect(style.overflow).toBe('hidden');
    expect(style.textOverflow).toBe('ellipsis');
    expect(style.whiteSpace).toBe('nowrap');

    // The empty input must not wrap below the selected value and add a blank line.
    const inputRoot = combo.locator(
      'xpath=ancestor::div[contains(@class,"MuiAutocomplete-inputRoot")]',
    );
    const layout = await inputRoot.evaluate((element) => {
      const tag = element.querySelector('[data-testid="selected-namespaces"]')!;
      const input = element.querySelector('input')!;
      return {
        flexWrap: getComputedStyle(element).flexWrap,
        height: element.getBoundingClientRect().height,
        tagTop: tag.getBoundingClientRect().top,
        inputTop: input.getBoundingClientRect().top,
      };
    });
    expect(layout.flexWrap).toBe('nowrap');
    expect(layout.height).toBeLessThan(50);
    expect(Math.abs(layout.inputTop - layout.tagTop)).toBeLessThan(8);

    // A second selection shows the total count next to the ellipsized list.
    const second = names.find(name => name !== longest)!;
    await combo.click();
    await combo.fill(second);
    await frame.getByRole('option', { name: second }).click();
    const count = root.getByTestId('selected-namespaces-count');
    await expect(count).toBeVisible();
    await expect(count).toHaveText('2');
    await expect(count).toHaveAttribute('aria-label', '2 namespaces selected');
  });

  test('the row menu offers Show logs for pods and workloads', async ({ page }) => {
    test.setTimeout(180_000);
    const { cluster } = await signInAndOpenManage(page);
    const frame = await manageFrame(page, cluster.name);

    const expected: Record<string, { has: string[]; hasNot: string[] }> = {
      pods: { has: ['Show logs', 'Terminal / Exec'], hasNot: ['Restart', 'Scale'] },
      deployments: { has: ['Show logs', 'Restart', 'Scale'], hasNot: [] },
      statefulsets: { has: ['Show logs', 'Restart', 'Scale'], hasNot: [] },
      daemonsets: { has: ['Show logs', 'Restart'], hasNot: ['Scale'] },
    };
    for (const [route, menu] of Object.entries(expected)) {
      await frame.goto(
        `${manageURL}/headlamp/c/${encodeURIComponent(cluster.name)}/${route}`
      );
      const rowActions = frame.getByRole('button', { name: 'Row Actions' });
      await expect(rowActions.first()).toBeVisible({ timeout: 60_000 });
      await rowActions.first().click();
      for (const label of menu.has) {
        await expect(frame.getByRole('menuitem', { name: label })).toBeVisible();
      }
      for (const label of menu.hasNot) {
        await expect(frame.getByRole('menuitem', { name: label })).toHaveCount(0);
      }
      const labels = await frame.getByRole('menuitem').allInnerTexts();
      expect(labels[0]).toBe('Show logs');
      await page.keyboard.press('Escape');
    }
  });

  test('the node detail action is labeled Node shell', async ({ page }) => {
    test.setTimeout(180_000);
    const { cluster } = await signInAndOpenManage(page);
    const frame = await manageFrame(page, cluster.name);
    await frame.goto(
      `${manageURL}/headlamp/c/${encodeURIComponent(cluster.name)}/nodes`
    );
    const rowActions = frame.getByRole('button', { name: 'Row Actions' });
    await expect(rowActions.first()).toBeVisible({ timeout: 60_000 });
    await rowActions.first().click();
    await expect(frame.getByRole('menuitem', { name: 'Node shell' })).toBeVisible();
    const labels = await frame.getByRole('menuitem').allInnerTexts();
    expect(labels[0]).toBe('Node shell');
    await page.keyboard.press('Escape');

    const firstNode = frame.locator('tbody tr a').first();
    await expect(firstNode).toBeVisible({ timeout: 60_000 });
    await firstNode.click();
    await expect(frame.getByRole('button', { name: 'Node shell' })).toBeVisible({
      timeout: 60_000,
    });
    await expect(frame.getByRole('button', { name: 'Debug Node' })).toHaveCount(0);
  });

  test('a pod created outside Headlamp appears without a reload (watch)', async ({ page }) => {
    test.setTimeout(240_000);
    const { cluster } = await signInAndOpenManage(page);
    const podName = `manage-watch-${Date.now()}`;

    // Probe for a namespace where the account may create pods without persisting
    // anything: Kubernetes dry-run still enforces RBAC.
    let namespace = '';
    let lastProbe = 'no candidate namespace';
    for (const candidate of namespaceCandidates()) {
      const probe = await manageFetch(
        page,
        cluster.name,
        `/api/v1/namespaces/${encodeURIComponent(candidate)}/pods?dryRun=All`,
        { method: 'POST', body: watchPodSpec(candidate, podName) },
      );
      if (probe.status === 201 || probe.status === 200) {
        namespace = candidate;
        break;
      }
      lastProbe = `${candidate}: ${probe.status} ${probe.body.slice(0, 160)}`;
      if (probe.status !== 403 && probe.status !== 404) break;
    }
    test.skip(
      namespace === '',
      `the account cannot create pods, so the watch cannot be exercised (${lastProbe})`,
    );

    // Seed Headlamp's namespace filter so the pod list watches exactly this namespace.
    await page.evaluate(
      ({ clusterName, namespace }) => {
        localStorage.setItem(
          `headlamp-selected-namespace_${clusterName}`,
          JSON.stringify([namespace]),
        );
      },
      { clusterName: cluster.name, namespace },
    );
    const frame = await manageFrame(page, cluster.name);
    await frame.goto(
      `${manageURL}/headlamp/c/${encodeURIComponent(cluster.name)}/pods`,
    );
    await expect(frame.getByRole('heading', { name: 'Pods', exact: true })).toBeVisible({
      timeout: 60_000,
    });

    // Create the pod outside the iframe and wait for the list to add the row without
    // navigating or reloading it.
    const created = await manageFetch(
      page,
      cluster.name,
      `/api/v1/namespaces/${encodeURIComponent(namespace)}/pods`,
      { method: 'POST', body: watchPodSpec(namespace, podName) },
    );
    try {
      expect(
        [200, 201],
        `creating the watch pod failed: ${created.status} ${created.body.slice(0, 300)}`,
      ).toContain(created.status);
      await expect(
        frame.getByRole('row', { name: new RegExp(podName) }).first(),
      ).toBeVisible({ timeout: 60_000 });
    } finally {
      await deletePod(page, cluster.name, namespace, podName);
    }
  });

  test('pod logs render', async ({ page }) => {
    test.setTimeout(180_000);
    const { cluster } = await signInAndOpenManage(page);
    const pod = await findRunningPod(page, cluster.name);
    test.skip(
      pod === null,
      'no readable running pod was found in the candidate namespaces; the logs check needs one',
    );

    const frame = await manageFrame(page, cluster.name);
    await frame.goto(
      `${manageURL}/headlamp/c/${encodeURIComponent(cluster.name)}/pods/` +
        `${encodeURIComponent(pod!.namespace)}/${encodeURIComponent(pod!.name)}?view=logs`,
    );

    let outcome = 'waiting';
    await expect
      .poll(
        async () => {
          outcome = await logsOutcome(frame);
          return outcome;
        },
        { timeout: 90_000 },
      )
      .not.toBe('waiting');
    test.skip(
      outcome === 'denied',
      'the account cannot read logs for the selected pod; Headlamp showed a permission message',
    );
    expect(outcome, 'the log viewer produced no output').toBe('logs');
  });

  test('exec runs a command and no port-forward control is offered', async ({ page }) => {
    test.setTimeout(240_000);
    const { cluster } = await signInAndOpenManage(page);
    // The k8s-access images are distroless and have no /bin/sh: prefer a workload that
    // ships a shell (postgres, keycloak, gitea, ...) instead of the portal's own pods.
    const pod = await findExecPod(page, cluster.name);
    test.skip(
      pod === null,
      'no running pod likely to have a POSIX shell (postgres/keycloak/gitea/jenkins/file-server/redis/valkey) ' +
        'was found; the k8s-access images are distroless, so the exec check needs such a pod',
    );

    const frame = await manageFrame(page, cluster.name);
    const detailsURL =
      `${manageURL}/headlamp/c/${encodeURIComponent(cluster.name)}/pods/` +
      `${encodeURIComponent(pod!.namespace)}/${encodeURIComponent(pod!.name)}`;
    await frame.goto(detailsURL);
    // DetailsGrid titles the page "Pod: <name>".
    await expect(
      frame.getByRole('heading', { name: new RegExp(`Pod: ${pod!.name}`) }),
    ).toBeVisible({ timeout: 60_000 });

    // The web port-forward control is desktop-only in Headlamp; Manage must not show it.
    await expect(frame.getByRole('button', { name: /port.?forward/i })).toHaveCount(0);
    await expect(frame.getByText(/start port forward/i)).toHaveCount(0);
    expect(await frame.locator('body').innerText()).not.toMatch(/port\s*forward/i);

    // The exec action is hidden when RBAC denies pods/exec; a direct ?view=exec
    // navigation then shows Headlamp's connection error, which the test treats as a skip.
    await frame.goto(`${detailsURL}?view=exec`);
    const terminal = frame.locator('.xterm-helper-textarea');
    await expect(terminal).toBeAttached({ timeout: 60_000 });

    let ready = 'waiting';
    await expect
      .poll(
        async () => {
          ready = await terminalReady(frame);
          return ready;
        },
        { timeout: 90_000 },
      )
      .not.toBe('waiting');
    test.skip(
      ready === 'denied',
      'the account cannot exec into the selected pod; Headlamp showed a permission error',
    );

    // Fast per-key typing can drop characters on its way through xterm and the
    // multiplexer socket (a truncated tail runs as a different command). Insert the whole
    // line as one input event and verify the shell echoed it before pressing Enter,
    // falling back to slow keystrokes once if the insert did not arrive.
    const command = 'echo MANAGE_EXEC_OK';
    await terminal.focus();
    await page.keyboard.insertText(command);
    let typed = await terminalContains(frame, command, 10_000);
    if (!typed) {
      await page.keyboard.press('Control+U');
      await page.keyboard.type(command, { delay: 150 });
      typed = await terminalContains(frame, command, 15_000);
    }
    expect(
      typed,
      `the terminal never received ${JSON.stringify(command)}; it shows: ` +
        (await terminalText(frame)).slice(-300),
    ).toBe(true);

    await page.keyboard.press('Enter');
    // The pty echoes the typed command and the shell's echo prints it again, so the
    // marker must appear at least twice: once as input, once as command output.
    await expect
      .poll(
        async () => (await terminalText(frame)).split('MANAGE_EXEC_OK').length - 1,
        { timeout: 60_000 },
      )
      .toBeGreaterThanOrEqual(2);
  });

  test('a namespace-scoped user sees a permission message', async ({ page }) => {
    test.setTimeout(180_000);
    test.skip(
      !scopedEmail || !scopedPassword,
      'set E2E_MANAGE_SCOPED_EMAIL and E2E_MANAGE_SCOPED_PASSWORD to check a namespace-scoped account',
    );

    await signInToManage(page, scopedEmail, scopedPassword);
    await assertManageEnabled(page);
    const clusters = await readyClusters(page);
    expect(
      clusters.length,
      'the namespace-scoped account has no Ready, accessible cluster',
    ).toBeGreaterThan(0);
    const { frame } = await openManageTab(page, clusters[0]);

    let outcome = 'waiting';
    await expect
      .poll(
        async () => {
          const body = await frame.locator('body').innerText().catch(() => '');
          if (
            /don't have permissions|insufficient permissions|forbidden|not authorized/i.test(
              body,
            )
          ) {
            outcome = 'permission';
          }
          return outcome;
        },
        { timeout: 90_000 },
      )
      .toBe('permission');

    // The frame is not a blank crash: Headlamp's shell rendered around the message.
    await expect(frame.locator('nav[aria-label="Appbar Tools"]')).toBeVisible();
  });
});

async function terminalText(frame: Frame): Promise<string> {
  // xterm paints rows into .xterm-rows and may mirror them into an aria-hidden
  // accessibility container. Read textContent from every place the terminal keeps its
  // buffer. allTextContents never waits for a selector: some containers may not exist,
  // and an auto-waiting read would silently consume the poll's whole timeout.
  const parts: string[] = [];
  for (const selector of ['.xterm-rows', '.xterm-accessibility-tree', '.xterm-accessibility']) {
    const texts = await frame.locator(selector).allTextContents().catch(() => []);
    parts.push(...texts.filter(Boolean));
  }
  return parts.join('\n');
}

async function terminalContains(
  frame: Frame,
  needle: string,
  timeout: number,
): Promise<boolean> {
  try {
    await expect
      .poll(async () => (await terminalText(frame)).includes(needle), { timeout })
      .toBe(true);
    return true;
  } catch {
    return false;
  }
}

async function terminalReady(frame: Frame): Promise<string> {
  const body = await frame.locator('body').innerText().catch(() => '');
  const terminal = await terminalText(frame);
  // Headlamp writes its failed-shell state into the terminal itself ("Failed to run
  // \"sh\"…" / "Press the enter key to reconnect."), not into the surrounding body, so the
  // check must look at both.
  const visible = `${body}\n${terminal}`;
  if (
    /failed to (connect|run)|press the enter key to reconnect|forbidden|don't have permissions/i.test(
      visible,
    )
  ) {
    return 'denied';
  }
  return terminal.trim().length > 0 ? 'ready' : 'waiting';
}

async function logsOutcome(frame: Frame): Promise<string> {
  const body = await frame.locator('body').innerText().catch(() => '');
  if (/don't have permissions|insufficient permissions|forbidden/i.test(body)) {
    return 'denied';
  }
  return (await terminalText(frame)).trim().length > 0 ? 'logs' : 'waiting';
}
