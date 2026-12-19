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

const checkoutSkill = {
  id: 's1',
  name: 'checkout',
  description: 'Troubleshoot the checkout service.',
  enabled: true,
  global: true,
  overrides: [{ id: 'c-staging', name: 'staging', included: false }],
  files: [
    { path: 'SKILL.md', size: 1200 },
    { path: 'references/runbook.md', size: 2048 },
  ],
  total_bytes: 3248,
  created_at: '2026-12-19T09:00:00Z',
  updated_at: '2026-12-19T10:00:00Z',
};

const databaseSkill = {
  id: 's2',
  name: 'database',
  description: 'Troubleshoot the shared PostgreSQL cluster.',
  enabled: true,
  global: false,
  overrides: [{ id: 'c-prod', name: 'prod', included: true }],
  files: [{ path: 'SKILL.md', size: 900 }],
  total_bytes: 900,
  created_at: '2026-12-19T09:00:00Z',
  updated_at: '2026-12-19T10:00:00Z',
};

type SkillFixture = typeof checkoutSkill;
type SkillFileFixture = { path: string; size: number; content?: string };

const checkoutDetail = {
  ...checkoutSkill,
  files: [
    { path: 'SKILL.md', size: 48, content: '# Checkout steps\nCheck pods.' },
    { path: 'references/runbook.md', size: 2048 },
  ] as SkillFileFixture[],
};

async function asAdmin(page: Page) {
  const state = {
    skills: [checkoutSkill, databaseSkill] as SkillFixture[],
    detailSkill: { ...checkoutDetail } as typeof checkoutDetail,
    uploads: [] as { contentType: string; body: string }[],
    replaceUploads: [] as { contentType: string; body: string }[],
    settingsPuts: [] as unknown[],
    settingsError: null as { status: number; message: string } | null,
    deletes: [] as string[],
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
  await page.route('**/k8s-access/api/v1/admin/skills', (route) => {
    const request = route.request();
    if (request.method() === 'POST') {
      state.uploads.push({
        contentType: request.headers()['content-type'] ?? '',
        body: request.postDataBuffer()?.toString('utf8') ?? '',
      });
      const created = {
        ...databaseSkill,
        id: 's3',
        name: 'kafka-lag',
        description: 'Diagnose consumer lag.',
        global: false,
        overrides: [],
        files: [{ path: 'SKILL.md', size: 96 }],
        total_bytes: 96,
      };
      state.skills.push(created);
      return route.fulfill({
        status: 201,
        contentType: 'application/json',
        body: JSON.stringify({ skill: created }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ skills: state.skills }),
    });
  });
  // Registered after the list route, so the settings URL matches this first.
  await page.route('**/k8s-access/api/v1/admin/skills/*/settings', (route) => {
    const body = JSON.parse(route.request().postData() || '{}');
    state.settingsPuts.push(body);
    if (state.settingsError) {
      return route.fulfill({
        status: state.settingsError.status,
        contentType: 'application/json',
        body: JSON.stringify({ error: state.settingsError.message }),
      });
    }
    const id = route.request().url().split('/').slice(-2)[0];
    const skill = state.skills.find((item) => item.id === id);
    if (skill) {
      skill.enabled = body.enabled;
      skill.global = body.global;
    }
    if (id === checkoutDetail.id) {
      state.detailSkill.enabled = body.enabled;
      state.detailSkill.global = body.global;
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ skill: state.detailSkill }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ skill }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/skills/s1', (route) => {
    const request = route.request();
    if (request.method() === 'PUT') {
      state.replaceUploads.push({
        contentType: request.headers()['content-type'] ?? '',
        body: request.postDataBuffer()?.toString('utf8') ?? '',
      });
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({ skill: { ...state.detailSkill, description: 'Updated description' } }),
      });
    }
    if (request.method() === 'DELETE') {
      state.deletes.push('s1');
      state.detailSkill = { ...state.detailSkill, files: [] };
      return route.fulfill({ status: 204, body: '' });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ skill: state.detailSkill }),
    });
  });
  return state;
}

const pastedSkill = `---
name: kafka-lag
description: Diagnose consumer lag.
---

# Consumer lag troubleshooting

1. Find the consumer group with the highest lag.`;

test('admin uploads a pasted skill and the new row appears', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/settings/skills');

  await expect(page.getByRole('heading', { name: 'Skills' })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: /skills/i })).toBeVisible();
  await expect(page.locator('.skill-link', { hasText: 'checkout' })).toBeVisible();
  await expect(page.locator('.skill-link', { hasText: 'database' })).toBeVisible();

  await page.getByRole('button', { name: 'Upload skill' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await dialog.getByLabel('SKILL.md content').fill(pastedSkill);
  await dialog.getByRole('button', { name: 'Add skill' }).click();

  await expect.poll(() => state.uploads.length).toBe(1);
  const upload = state.uploads[0];
  expect(upload.contentType.startsWith('multipart/form-data')).toBe(true);
  expect(upload.body).toContain('name: kafka-lag');
  expect(upload.body).not.toContain('scope');
  expect(upload.body).not.toContain('cluster_id');
  await expect(page.locator('.skill-link', { hasText: 'kafka-lag' })).toBeVisible();
});

test('inline Enabled and Global switches save through the settings endpoint', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/settings/skills');

  const globalSwitch = page.getByRole('switch', { name: 'Global for checkout' });
  await expect(globalSwitch).toBeVisible();
  await expect(globalSwitch).toHaveAttribute('aria-checked', 'true');
  await globalSwitch.click();
  await expect.poll(() => state.settingsPuts.length).toBe(1);
  expect(state.settingsPuts[0]).toEqual({ enabled: true, global: false });
  await expect(globalSwitch).toHaveAttribute('aria-checked', 'false');

  const enabledSwitch = page.getByRole('switch', { name: 'Enabled for database' });
  await enabledSwitch.click();
  await expect.poll(() => state.settingsPuts.length).toBe(2);
  expect(state.settingsPuts[1]).toEqual({ enabled: false, global: false });
  await expect(enabledSwitch).toHaveAttribute('aria-checked', 'false');
});

test('the skill settings page toggles availability, reports cap errors, replaces and deletes', async ({
  page,
}) => {
  const state = await asAdmin(page);
  await page.goto('/#/settings/skills/s1');

  await expect(page.getByRole('heading', { name: 'checkout' })).toBeVisible();
  await expect(page.getByText('# Checkout steps')).toBeVisible();
  await expect(page.getByText('references/runbook.md')).toBeVisible();

  const enabledSwitch = page.getByRole('switch', { name: 'Enabled for checkout' });
  await expect(enabledSwitch).toHaveAttribute('aria-checked', 'true');
  await enabledSwitch.click();
  await expect.poll(() => state.settingsPuts.length).toBe(1);
  expect(state.settingsPuts[0]).toEqual({ enabled: false, global: true });
  await expect(enabledSwitch).toHaveAttribute('aria-checked', 'false');

  state.settingsError = {
    status: 400,
    message: 'prod would have 21 effective skills; the maximum is 20',
  };
  const globalSwitch = page.getByRole('switch', { name: 'Global for checkout' });
  await expect(globalSwitch).toHaveAttribute('aria-checked', 'true');
  await globalSwitch.click();
  await expect(page.getByText(/prod would have 21 effective skills/)).toBeVisible();
  await expect(globalSwitch).toHaveAttribute('aria-checked', 'true');
  state.settingsError = null;

  await page.getByRole('button', { name: 'Replace bundle' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog).toBeVisible();
  await dialog
    .getByLabel('SKILL.md content')
    .fill('---\nname: checkout\ndescription: Updated\n---\n# Updated body');
  await dialog.getByRole('button', { name: 'Replace' }).click();
  await expect.poll(() => state.replaceUploads.length).toBe(1);
  expect(state.replaceUploads[0].contentType.startsWith('multipart/form-data')).toBe(true);
  expect(state.replaceUploads[0].body).toContain('name: checkout');
  expect(state.replaceUploads[0].body).not.toContain('scope');
  expect(state.replaceUploads[0].body).not.toContain('cluster_id');
  await expect(dialog).toBeHidden();

  await page.getByRole('button', { name: 'Delete skill' }).click();
  await page.locator('.ant-popconfirm').getByRole('button', { name: 'Delete' }).click();
  await expect.poll(() => state.deletes.length).toBe(1);
  await expect(page).toHaveURL(/#\/settings\/skills$/);
  await expect(page.getByRole('heading', { name: 'Skills' })).toBeVisible();
});
