import { expect, test, type Page } from '@playwright/test';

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

const cluster = {
  id: 'c1',
  name: 'prod',
  description: 'Production',
  access_mode: 'direct',
  validation_state: 'Ready',
  disabled: false,
  has_access: true,
  can_create: true,
  grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
  kubeconfigs: [],
};

const conversation = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};

async function signedIn(page: Page, clusters: unknown[] = []) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(me) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters, orphaned_clusters: [] }),
    }),
  );
}

test('the switcher changes language and remembers it', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/access');
  await expect(page.getByRole('heading', { name: 'My kubeconfigs' })).toBeVisible();

  // The sidebar footer no longer carries a globe button.
  await expect(page.locator('.sider-footer .sider-language')).toHaveCount(0);

  await page.getByRole('button', { name: 'Open profile' }).click();
  const profile = page.locator('.profile-popover');
  await expect(profile).toBeVisible();
  // The option text matches the popover's 12 px rows; the control height is unchanged.
  await expect(profile.locator('.profile-language .ant-segmented-item-label').first()).toHaveCSS(
    'font-size',
    '12px',
  );
  await profile.getByText('简体中文').click();

  await expect(page.getByRole('heading', { name: '我的 kubeconfig' })).toBeVisible();
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
  expect(await page.evaluate(() => localStorage.getItem('k8s_access_language'))).toBe('zh-CN');

  await page.reload();
  await expect(page.getByRole('heading', { name: '我的 kubeconfig' })).toBeVisible();

  await page.getByRole('button', { name: '打开个人资料' }).click();
  await page.locator('.profile-popover').getByText('English').click();
  await expect(page.getByRole('heading', { name: 'My kubeconfigs' })).toBeVisible();
});

test.describe('with a Chinese browser', () => {
  test.use({ locale: 'zh-CN' });

  test('the first visit follows the browser language', async ({ page }) => {
    await signedIn(page);
    await page.goto('/#/access');
    await expect(page.getByRole('heading', { name: '我的 kubeconfig' })).toBeVisible();
    await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');
    await expect(page.locator('.sider-footer .sider-language')).toHaveCount(0);
    await page.getByRole('button', { name: '打开个人资料' }).click();
    const profile = page.locator('.profile-popover');
    await expect(profile).toBeVisible();
    await expect(profile.getByText('语言')).toBeVisible();
    await expect(profile.getByText('English')).toBeVisible();
    await expect(profile.getByText('简体中文')).toBeVisible();
  });

  test('a chat message carries the UI language', async ({ page }) => {
    await signedIn(page, [cluster]);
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
        body: JSON.stringify({ clusters: [{ id: 'c1', name: 'prod', description: 'Production' }] }),
      }),
    );
    await page.route('**/k8s-access/api/v1/me/assistant/conversations', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ conversations: [conversation] }),
      }),
    );
    await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          conversation,
          messages: [
            {
              ID: 'm1',
              Role: 'assistant',
              Seq: 1,
              CreatedAt: '2026-12-04T10:00:01Z',
              Content: [{ type: 'text', Text: 'answer' }],
            },
          ],
          tool_runs: [],
        }),
      }),
    );
    await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/messages', (route) =>
      route.fulfill({
        status: 200,
        contentType: 'text/event-stream',
        body: 'data: {"type":"text_delta","text":"好的"}\n\n',
      }),
    );

    await page.goto('/#/console?cluster=c1&conversation=conv1');
    const box = page.getByRole('textbox', { name: '命令或问题' });
    await box.fill('哪些 Pod 在运行？');
    const sent = page.waitForRequest(
      (request) =>
        request.method() === 'POST' &&
        request.url().includes('/assistant/conversations/conv1/messages'),
    );
    await box.press('Enter');
    const body = JSON.parse((await sent).postData() || '{}');
    expect(body.content).toBe('哪些 Pod 在运行？');
    expect(body.language).toBe('zh-CN');
  });
});

test('the Manage tab reloads in the new language', async ({ page }) => {
  await signedIn(page, [cluster]);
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
      body: JSON.stringify({ clusters: [{ id: 'c1', name: 'prod', description: 'Production' }] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/manage/status', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ enabled: true, available: true }),
    }),
  );
  let loads = 0;
  await page.route('**/k8s-access/headlamp/**', (route) => {
    loads += 1;
    return route.fulfill({
      status: 200,
      contentType: 'text/html',
      body: '<!doctype html><html><body>Manage stub</body></html>',
    });
  });

  await page.goto('/#/cluster/c1/manage');
  await expect(page.locator('iframe[title="Manage prod"]')).toBeVisible();
  const before = loads;

  await page.getByRole('button', { name: 'Open profile' }).click();
  await page.locator('.profile-popover').getByText('简体中文').click();

  await expect(page.locator('iframe[title="管理 prod"]')).toBeVisible();
  await expect.poll(() => loads).toBeGreaterThan(before);
});
