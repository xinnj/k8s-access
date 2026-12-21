import { expect, test, type Page } from '@playwright/test';

// Live smoke test for the automatic "local" cluster on a ci deployment:
// - Administration -> Clusters lists "local" first and it is Ready with RBAC Applied
// - the local cluster has no bootstrap/rotate/cleanup/delete actions
// - a grant on the local cluster makes it appear in the sidebar as the first cluster
//   and a typed command in its console reaches the in-cluster API server
// It creates a temporary group + read grant and removes both in the finally block.

const baseURL = process.env.E2E_BASE_URL;
const email = process.env.E2E_EMAIL;
const password = process.env.E2E_PASSWORD;

test.skip(
  !baseURL || !email || !password,
  'set E2E_BASE_URL, E2E_EMAIL and E2E_PASSWORD to run the live local-cluster smoke test',
);

const basePath = new URL(baseURL ?? 'http://127.0.0.1').pathname.replace(/\/$/, '');
const groupName = `local-smoke-${Date.now().toString(36)}`;

async function signIn(page: Page) {
  await page.goto(baseURL!);
  if (page.url().startsWith(baseURL!)) {
    await page.getByLabel('Email').fill(email!);
    await page.getByLabel('Password').fill(password!);
  } else {
    await page.locator('input#username').fill(email!);
    await page.locator('input#password').fill(password!);
  }
  await page.getByRole('button', { name: /^sign in$/i }).click();
  await expect(page.locator('.app-sider')).toBeVisible({ timeout: 60_000 });
}

async function csrfHeaders(page: Page): Promise<Record<string, string>> {
  return page.evaluate(() => {
    const raw =
      document.cookie
        .split('; ')
        .find((value) => value.startsWith('k8s_access_csrf='))
        ?.slice('k8s_access_csrf='.length) ?? '';
    return { 'X-CSRF-Token': decodeURIComponent(raw) };
  });
}

async function apiJson(page: Page, method: string, path: string, body?: unknown) {
  const headers = { ...(await csrfHeaders(page)), 'Content-Type': 'application/json' };
  return page.evaluate(
    async ({ basePath, method, path, body, headers }) => {
      const response = await fetch(`${basePath}${path}`, {
        method,
        credentials: 'same-origin',
        headers,
        body: body === undefined ? undefined : JSON.stringify(body),
      });
      const text = await response.text();
      return { status: response.status, body: text ? JSON.parse(text) : null };
    },
    { basePath, method, path, body, headers },
  );
}

/** The local cluster row from the admin list, asserting it is first. */
async function localCluster(page: Page): Promise<{ id: string; name: string }> {
  const listed = await apiJson(page, 'GET', '/api/v1/admin/clusters');
  expect(listed.status, JSON.stringify(listed.body)).toBe(200);
  const clusters = listed.body.clusters as { id: string; name: string; access_mode: string; validation_state: string; rbac_state: string }[];
  expect(clusters.length, 'no clusters exist').toBeGreaterThan(0);
  expect(clusters[0].name, `first cluster is ${clusters[0].name}, want local`).toBe('local');
  expect(clusters[0].access_mode).toBe('local');
  return clusters[0];
}

test('live local: the admin list shows local first, Ready and Applied, without script actions', async ({
  page,
}) => {
  test.setTimeout(120_000);
  await signIn(page);
  await page.goto(`${baseURL!}/#/admin/clusters`);
  const rows = page.locator('.ant-table-tbody tr.ant-table-row');
  await expect(rows.first()).toContainText('local', { timeout: 30_000 });
  const localRow = rows.first();
  await expect(localRow).toContainText('Ready');
  await expect(localRow).toContainText('Applied');
  await expect(localRow.getByRole('button', { name: 'Bootstrap' })).toHaveCount(0);
  await expect(localRow.getByRole('button', { name: 'Re-bootstrap' })).toHaveCount(0);
  await expect(localRow.getByRole('button', { name: 'Rotate' })).toHaveCount(0);
  await expect(localRow.getByRole('button', { name: 'Cleanup' })).toHaveCount(0);
  await expect(localRow.getByRole('button', { name: 'Delete' })).toHaveCount(0);
  // The settings that stay available are still there.
  await expect(localRow.getByRole('button', { name: 'Configure logs' })).toBeVisible();
  await expect(localRow.getByRole('button', { name: 'Edit description' })).toBeVisible();
});

test('live local: a grant opens the local cluster first and kubectl reaches its API server', async ({
  page,
}) => {
  test.setTimeout(180_000);
  await signIn(page);
  const local = await localCluster(page);

  // Temporary group with a read grant on the local cluster, plus the signed-in
  // account as a member so the sidebar shows the cluster.
  const me = await apiJson(page, 'GET', '/api/v1/me');
  expect(me.status, JSON.stringify(me.body)).toBe(200);
  const meEmail = me.body.user.email as string;

  const createdGroup = await apiJson(page, 'POST', '/api/v1/admin/groups', { name: groupName });
  expect(createdGroup.status, JSON.stringify(createdGroup.body)).toBe(201);
  const groupId = createdGroup.body.id as string;
  let policyId = '';
  try {
    const policy = await apiJson(page, 'POST', '/api/v1/admin/policies', {
      group_id: groupId,
      cluster_id: local.id,
      profile: 'read',
      namespaces: ['my'],
    });
    expect(policy.status, JSON.stringify(policy.body)).toBe(200);
    policyId = policy.body.id as string;

    const users = await apiJson(page, 'GET', '/api/v1/admin/users');
    const meUser = (users.body.users as { id: string; email: string }[]).find(
      (candidate) => candidate.email === meEmail,
    );
    expect(meUser, `signed-in user ${meEmail} not in the admin user list`).toBeTruthy();
    await apiJson(page, 'POST', `/api/v1/admin/groups/${groupId}/members`, { user_id: meUser!.id });

    // The sidebar lists granted clusters with local first.
    const access = await apiJson(page, 'GET', '/api/v1/me/access');
    expect(access.status, JSON.stringify(access.body)).toBe(200);
    const accessClusters = access.body.clusters as { id: string; name: string }[];
    expect(accessClusters[0].name, 'local is not the first accessible cluster').toBe('local');

    // Open the local cluster's console and run a read-only command through the
    // gateway to the in-cluster API server.
    await page.goto(`${baseURL!}/#/cluster/${encodeURIComponent(local.id)}/console`);
    const box = page.getByRole('textbox', { name: /command or question/i });
    await expect(box).toBeVisible({ timeout: 30_000 });
    // The grant is namespace-scoped (namespace my), so list pods there. A
    // cluster-wide list would be a real API-server 403 and prove nothing here.
    await box.fill('kubectl -n my get pods');
    await page.getByRole('button', { name: 'Run' }).click();
    const card = page.locator('div.cmd').last();
    await expect(card).toContainText(/exit \d+/, { timeout: 60_000 });
    await expect(card).toContainText('kubectl -n my get pods');
    await expect(card).not.toContainText('provide credentials');
    await expect(card).not.toContainText('You must be logged in');
    await expect(card).toContainText('exit 0');
    await expect(card).toContainText('k8s-access-portal');
  } finally {
    if (policyId) await apiJson(page, 'DELETE', `/api/v1/admin/policies/${policyId}`);
    await apiJson(page, 'DELETE', `/api/v1/admin/groups/${groupId}`);
  }
});
