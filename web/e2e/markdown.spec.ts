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

function detail(text: string) {
  return {
    conversation,
    messages: [
      {
        ID: 'm1',
        Role: 'assistant',
        Seq: 1,
        CreatedAt: '2026-12-04T10:00:00Z',
        Content: [{ type: 'text', Text: text }],
      },
    ],
    tool_runs: [],
  };
}

async function signedIn(page: Page, text: string) {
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
  const all: Record<string, unknown> = {
    '/api/v1/me/assistant/status': { enabled: true, configured: true, console_available: true, ai_enabled: true },
    '/api/v1/me/assistant/clusters': clusters,
    '/api/v1/me/assistant/conversations': { conversations: [conversation] },
    '/api/v1/me/assistant/conversations/conv1': detail(text),
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) }),
    );
  }
}

test('render model HTML as visible text, not markup', async ({ page }) => {
  const payload = '<img src=x onerror=alert(1)>';
  await signedIn(page, payload);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText(payload)).toBeVisible();
  await expect(page.locator('img[onerror]')).toHaveCount(0);
});

test('renders a fenced code block with a copy control', async ({ page }) => {
  await signedIn(page, 'Try this:\n```yaml\nmemory: 512Mi\n```\n');
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('memory: 512Mi')).toBeVisible();
  await expect(page.getByText('yaml')).toBeVisible();
  await expect(page.getByRole('button', { name: /^copy$/i })).toBeVisible();
});

test('renders bold without stray asterisks', async ({ page }) => {
  await signedIn(page, 'The pod is **OOMKilled**.');
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('OOMKilled')).toBeVisible();
  await expect(page.getByText('**OOMKilled**')).toHaveCount(0);
});
