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

const adminMe = {
  ...me,
  user: { ...me.user, is_admin: true },
};

const clusters = [
  {
    id: 'c1',
    name: 'prod-eu',
    description: 'Production cluster',
    access_mode: 'direct',
    validation_state: 'Ready',
    disabled: false,
    has_access: true,
    can_create: true,
    grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
    kubeconfigs: [],
  },
  {
    id: 'c2',
    name: 'dev-eu',
    description: 'EU development cluster',
    access_mode: 'tunnel',
    validation_state: 'Pending',
    disabled: false,
    has_access: true,
    can_create: false,
    grants: [{ group: 'platform', profile: 'read', namespaces: ['*'] }],
    kubeconfigs: [],
  },
];

async function signedIn(page: Page, user = me) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(user) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters, orphaned_clusters: [] }),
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
      body: JSON.stringify({
        clusters: [{ id: 'c1', name: 'prod-eu', description: 'Production cluster' }],
      }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [] }),
    }),
  );
}

test('the sidebar has one cluster section, descriptions and a persisted manual collapse', async ({
  page,
}) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1/console');

  const menu = page.getByRole('menu');
  await expect(menu.getByText('My access')).toHaveCount(0);
  await expect(page.locator('.ant-menu-item-group-title', { hasText: 'Clusters' })).toBeVisible();
  await expect(menu.getByText('prod-eu')).toBeVisible();
  await expect(menu.getByText('dev-eu')).toBeVisible();
  // A non-Ready cluster keeps its entry but says why Console will be missing.
  await expect(menu.getByRole('menuitem', { name: /dev-eu/ })).toContainText('Pending');

  await menu.getByText('dev-eu').hover();
  await expect(page.getByText('EU development cluster')).toBeVisible();

  const before = await page.locator('.app-sider').boundingBox();
  await page.getByRole('button', { name: 'Collapse sidebar' }).click();
  await expect
    .poll(async () => (await page.locator('.app-sider').boundingBox())?.width)
    .toBeLessThan(before?.width ?? Number.POSITIVE_INFINITY);
  // Wait for the rail transition to settle before comparing the persisted width.
  await expect
    .poll(async () => Math.round((await page.locator('.app-sider').boundingBox())?.width ?? 0))
    .toBe(64);

  // The footer becomes avatar + icon-only sign out, both inside the rail.
  const sider = page.locator('.app-sider');
  const siderBox = await sider.boundingBox();
  await expect(page.locator('.sider-user-text')).toBeHidden();
  await expect(page.locator('.sign-out > span:not(.ant-btn-icon)')).toBeHidden();
  await expect(page.getByRole('button', { name: 'Open profile' })).toBeVisible();
  await expect(page.getByRole('button', { name: 'Sign out' })).toBeVisible();
  for (const selector of ['.sider-user-button', '.sign-out']) {
    const box = await sider.locator(selector).boundingBox();
    expect(box).not.toBeNull();
    expect(box!.x).toBeGreaterThanOrEqual(siderBox!.x - 1);
    expect(box!.x + box!.width).toBeLessThanOrEqual(siderBox!.x + siderBox!.width + 1);
  }

  // A tab change is not a collapse trigger.
  await page.getByRole('tab', { name: 'Access' }).click();
  await expect
    .poll(async () => Math.round((await page.locator('.app-sider').boundingBox())?.width ?? 0))
    .toBe(64);

  await page.reload();
  await expect(page.getByRole('menu')).toBeVisible();
  await expect
    .poll(async () => Math.round((await page.locator('.app-sider').boundingBox())?.width ?? 0))
    .toBe(64);
});

test('sign out is full width and left-aligned in the expanded footer', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/access');

  const footer = page.locator('.sider-footer');
  const button = footer.locator('.sign-out');
  await expect(button).toBeVisible();
  const footerBox = await footer.boundingBox();
  const buttonBox = await button.boundingBox();
  const iconBox = await button.locator('.anticon').boundingBox();
  expect(footerBox).not.toBeNull();
  expect(buttonBox).not.toBeNull();
  expect(iconBox).not.toBeNull();

  // The button fills the footer width.
  expect(buttonBox!.width).toBeGreaterThan(footerBox!.width - 40);
  // The icon sits near the left edge, not centered in the button.
  expect(iconBox!.x - buttonBox!.x).toBeLessThan(30);
});

test('the rail keeps the Settings submenus reachable', async ({ page }) => {
  await signedIn(page, adminMe);
  await page.goto('/#/cluster/c1/console');
  await page.getByRole('button', { name: 'Collapse sidebar' }).click();
  await expect
    .poll(async () => Math.round((await page.locator('.app-sider').boundingBox())?.width ?? 0))
    .toBe(64);

  const settings = page.locator('.app-sider').getByRole('menuitem', { name: /Settings/i });
  await settings.hover();
  await expect(page.getByRole('menuitem', { name: 'AI provider' })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: 'Retention' })).toBeVisible();

  await page.getByRole('menuitem', { name: 'AI provider' }).click();
  await expect(page).toHaveURL(/#\/settings\/ai-provider/);
});
