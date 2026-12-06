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
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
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

test('shows AI on when the provider is enabled', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1');
  await expect(page.getByText('AI on')).toBeVisible();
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
  const chip = page.getByText('AI off').first();
  await expect(chip).toBeVisible();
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
  const chip = page.getByText('AI off').first();
  await expect(chip).toBeVisible();
  await chip.hover();
  await expect(page.getByText(/AI is not enabled for your groups/i)).toBeVisible();

  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('why is it crashing?');
  await expect(
    page.getByText(/AI is not enabled for your groups, so questions cannot be answered here/i),
  ).toBeVisible();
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
  const chip = page.getByText('AI off').first();
  await expect(chip).toBeVisible();
  await chip.hover();
  await expect(page.getByText(/No AI provider is configured/i)).toBeVisible();
  // The hint inside the composer must describe the state, not a person's decision.
  await page
    .getByRole('textbox', { name: /command or question/i })
    .fill('why is it crashing?');
  const hint = page.locator('.ant-alert-message', { hasText: /AI is not available/i });
  await expect(hint).toBeVisible();
  await expect(hint).not.toContainText(/administrator/i);
});
