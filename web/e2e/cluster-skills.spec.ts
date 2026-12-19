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

const skills = [
  {
    id: 'id-checkout',
    name: 'checkout',
    description: 'Troubleshoot checkout.',
    enabled: true,
    global: true,
    effective: true,
    overridden: false,
  },
  {
    id: 'id-legacy',
    name: 'legacy',
    description: 'Old guide.',
    enabled: false,
    global: true,
    effective: false,
    overridden: false,
  },
  {
    id: 'id-database',
    name: 'database',
    description: 'Postgres checks.',
    enabled: true,
    global: false,
    effective: false,
    overridden: false,
  },
  {
    id: 'id-payments',
    name: 'payments',
    description: 'Payment runbook.',
    enabled: true,
    global: false,
    effective: true,
    overridden: true,
  },
];

async function asAdmin(page: Page) {
  const state = {
    puts: [] as unknown[],
    saveError: null as { status: number; message: string } | null,
  };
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
      body: JSON.stringify({ enabled: true, configured: true, console_available: true, ai_enabled: true }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [cluster] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/policies', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/clusters/c1/skills', (route) => {
    if (route.request().method() === 'PUT') {
      state.puts.push(JSON.parse(route.request().postData() || '{}'));
      if (state.saveError) {
        return route.fulfill({
          status: state.saveError.status,
          contentType: 'application/json',
          body: JSON.stringify({ error: state.saveError.message }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ skills }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ skills }),
    });
  });
  return state;
}

test('configure skills shows grouped global and cluster skills and saves the choices', async ({
  page,
}) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/clusters');
  await page.getByRole('button', { name: 'Configure skills' }).click();

  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await expect(dialog.getByText('Global skills', { exact: true })).toBeVisible();
  await expect(dialog.getByText('Cluster skills', { exact: true })).toBeVisible();

  const checkout = dialog.getByRole('switch', { name: 'checkout' });
  await expect(checkout).toBeChecked();
  const legacy = dialog.getByRole('switch', { name: 'legacy' });
  await expect(legacy).toBeDisabled();
  const database = dialog.getByRole('checkbox', { name: 'database' });
  await expect(database).not.toBeChecked();
  const payments = dialog.getByRole('checkbox', { name: 'payments' });
  await expect(payments).toBeChecked();

  await checkout.click();
  await database.click();
  await dialog.getByRole('button', { name: 'Save' }).click();

  await expect.poll(() => state.puts.length).toBe(1);
  const body = state.puts[0] as { skills: { skill_id: string; enabled: boolean }[] };
  expect(body.skills).toEqual([
    { skill_id: 'id-checkout', enabled: false },
    { skill_id: 'id-database', enabled: true },
    { skill_id: 'id-payments', enabled: true },
  ]);
  await expect(dialog).toBeHidden();
});

test('a cap error keeps the modal open and shows the server message', async ({ page }) => {
  const state = await asAdmin(page);
  state.saveError = {
    status: 400,
    message: 'prod would have 21 effective skills; the maximum is 20',
  };
  await page.goto('/#/admin/clusters');
  await page.getByRole('button', { name: 'Configure skills' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await dialog.getByRole('button', { name: 'Save' }).click();
  await expect(dialog.getByText(/prod would have 21 effective skills/)).toBeVisible();
  await expect(dialog).toBeVisible();
});
