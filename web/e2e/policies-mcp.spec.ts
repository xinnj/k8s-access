import { expect, test, type Page } from '@playwright/test';

const adminUser = {
  user: {
    id: 'u1',
    email: 'admin@example.com',
    display_name: 'Dana Admin',
    enabled: true,
    is_admin: true,
    must_change_password: false,
    sso_linked: false,
  },
  groups: ['platform-admins'],
  auth_method: 'local',
};

const cluster = {
  id: 'c1',
  name: 'prod',
  description: 'Production',
  access_mode: 'direct',
  disabled: false,
  validation_state: 'Ready',
  rbac_state: 'Applied',
  rbac_message: '',
  has_tunnel_prefix: false,
  has_tunnel_password: false,
  has_tunnel_ca: false,
  has_direct_ca: false,
};

const group = { id: 'g1', name: 'payments', ai_access: true };

async function asAdmin(page: Page) {
  const state = { posts: [] as unknown[], created: false };
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(adminUser) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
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
  await page.route('**/k8s-access/api/v1/admin/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [cluster] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/groups', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ groups: [group] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/policies', (route) => {
    if (route.request().method() === 'POST') {
      const body = JSON.parse(route.request().postData() || '{}');
      state.posts.push(body);
      state.created = true;
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          id: 'p1',
          group_id: body.group_id,
          group_name: group.name,
          cluster_id: body.cluster_id,
          cluster_name: cluster.name,
          profile: body.profile,
          namespaces: body.namespaces,
          created_at: '2026-12-19T10:00:00Z',
          updated_at: '2026-12-19T10:00:00Z',
        }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        policies: state.created
          ? [
              {
                id: 'p1',
                group_id: 'g1',
                group_name: group.name,
                cluster_id: 'c1',
                cluster_name: cluster.name,
                profile: 'mcp',
                namespaces: ['*'],
                created_at: '2026-12-19T10:00:00Z',
                updated_at: '2026-12-19T10:00:00Z',
              },
            ]
          : [],
      }),
    });
  });
  return state;
}

test('the mcp profile hides namespaces and posts a wildcard grant', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/policies');
  await page.getByRole('button', { name: 'New grant' }).click();

  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  const groupItem = dialog.locator('.ant-form-item').filter({ hasText: 'Group' });
  await groupItem.locator('.ant-select-selector').click();
  await page
    .locator('.ant-select-dropdown:visible .ant-select-item-option-content', { hasText: 'payments' })
    .click();
  await expect(page.locator('.ant-select-dropdown:visible')).toHaveCount(0);
  const profileItem = dialog.locator('.ant-form-item').filter({ hasText: 'Profile' });
  await profileItem.locator('.ant-select-selector').click();
  const mcpOption = page.locator(
    '.ant-select-dropdown:visible .ant-select-item-option-content',
    { hasText: /^MCP$/ },
  );
  await expect(mcpOption).toBeVisible();
  await mcpOption.click();

  await expect(dialog.getByLabel('Namespaces')).toHaveCount(0);
  await expect(
    dialog.getByText(
      'Lets groups use the administrator-connected MCP servers in the console on this cluster. It adds no kubectl or log access.',
    ),
  ).toBeVisible();
  await dialog.getByRole('button', { name: 'Save grant' }).click();

  await expect.poll(() => state.posts.length).toBe(1);
  expect(state.posts[0]).toEqual({
    group_id: 'g1',
    cluster_id: 'c1',
    profile: 'mcp',
    namespaces: ['*'],
  });
  const tag = page.locator('.ant-tag', { hasText: /^mcp$/ });
  await expect(tag).toBeVisible();
  await tag.hover();
  await expect(page.getByText(/MCP servers in the console/i)).toBeVisible();
});
