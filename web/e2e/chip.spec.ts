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

const clusters = { clusters: [{ id: 'c1', name: 'prod', description: 'Production' }] };

const conversation = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};

const statusOn = { enabled: true, configured: true, console_available: true, ai_enabled: true };

type Fixtures = Record<string, unknown>;

async function signedIn(page: Page, fixtures: Fixtures = {}) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(me) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'c1',
            name: 'prod',
            description: 'Production',
            access_mode: 'direct',
            validation_state: 'Ready',
            disabled: false,
            has_access: true,
            can_create: true,
            grants: [],
            kubeconfigs: [],
          },
        ],
        orphaned_clusters: [],
      }),
    }),
  );
  const all: Fixtures = {
    '/api/v1/me/assistant/status': statusOn,
    '/api/v1/me/assistant/clusters': clusters,
    '/api/v1/me/assistant/conversations': { conversations: [conversation] },
    ...fixtures,
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) }),
    );
  }
}

test('the composer mode chip says Ask the AI when the provider is enabled', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1');
  await expect(page.locator('.console-mode')).toHaveText('Ask the AI');
});

test('shows AI off with the disabled cause', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: false,
      configured: true,
      console_available: true,
      ai_enabled: false,
    },
  });
  await page.goto('/#/console?cluster=c1');
  const chip = page.locator('.console-mode');
  await expect(chip).toHaveText('AI off — commands only');
  await chip.hover();
  await expect(page.getByText(/AI provider is switched off/i)).toBeVisible();
});

test('shows AI off with the group-permission cause', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: false,
      configured: true,
      console_available: true,
      ai_enabled: false,
      ai_allowed: false,
    },
  });
  await page.goto('/#/console?cluster=c1');
  const chip = page.locator('.console-mode');
  await expect(chip).toHaveText('AI off — commands only');
  await chip.hover();
  await expect(page.getByText(/AI is not enabled for your groups/i)).toBeVisible();

  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('why is it crashing?');
  // The chip tooltip gives the cause; the composer does not repeat it.
  await expect(page.locator('.console-composer .ant-alert')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Send' })).toBeDisabled();

  await box.fill('kubectl get pods');
  await expect(page.getByRole('button', { name: 'Run' })).toBeEnabled();
});

test('shows AI off with the not-configured cause and never blames a person', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: false,
      configured: false,
      console_available: true,
      ai_enabled: false,
    },
  });
  await page.goto('/#/console?cluster=c1');
  const chip = page.locator('.console-mode');
  await expect(chip).toHaveText('AI off — commands only');
  await chip.hover();
  await expect(page.getByText(/No AI provider is configured/i)).toBeVisible();
  // The tooltip describes the state, not a person's decision; the composer stays quiet.
  await page
    .getByRole('textbox', { name: /command or question/i })
    .fill('why is it crashing?');
  await expect(page.locator('.console-composer .ant-alert')).toHaveCount(0);
  await expect(page.getByText(/administrator/i)).toHaveCount(0);
});
