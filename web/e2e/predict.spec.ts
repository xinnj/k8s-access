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

const conversationEndingWithAI = {
  conversation,
  messages: [
    {
      ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
      Content: [{ type: 'text', text: 'first command' }],
    },
    {
      ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', Text: 'answer one' }],
    },
    {
      ID: 'm3', Role: 'user', Seq: 3, CreatedAt: '2026-12-04T10:00:02Z',
      Content: [{ type: 'text', text: 'second command' }],
    },
    {
      ID: 'm4', Role: 'assistant', Seq: 4, CreatedAt: '2026-12-04T10:00:03Z',
      Content: [{ type: 'text', Text: 'answer two' }],
    },
  ],
  tool_runs: [],
};

const conversationEndingWithUser = {
  conversation,
  messages: [
    {
      ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:00Z',
      Content: [{ type: 'text', text: 'kubectl get pods' }],
    },
  ],
  tool_runs: [],
};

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
    '/api/v1/me/assistant/status': {
      enabled: true,
      configured: true,
      console_available: true,
      ai_enabled: true,
    },
    '/api/v1/me/assistant/clusters': clusters,
    // The list path is a prefix of the detail path, so the detail goes last.
    '/api/v1/me/assistant/conversations': { conversations: [conversation] },
    '/api/v1/me/assistant/conversations/conv1': conversationEndingWithAI,
    ...fixtures,
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) }),
    );
  }
}

const box = (page: Page) => page.getByRole('textbox', { name: /command or question/i });

test('Up and Down navigate the user input history', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('answer two')).toBeVisible();

  await box(page).focus();
  await box(page).press('ArrowUp');
  await expect(box(page)).toHaveValue('second command');
  await box(page).press('ArrowUp');
  await expect(box(page)).toHaveValue('first command');
  await box(page).press('ArrowDown');
  await expect(box(page)).toHaveValue('second command');
  await box(page).press('ArrowDown');
  // Past the newest entry the empty draft comes back.
  await expect(box(page)).toHaveValue('');
});

test('shows the predicted input as a placeholder and accepts it with the right arrow', async ({ page }) => {
  await signedIn(page);
  // After signedIn: its generic conversations route also matches the predict path.
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/predict**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ prediction: 'kubectl get pods -n my' }),
    }),
  );
  const predicted = page.waitForRequest(
    (request) =>
      request.method() === 'POST' &&
      new URL(request.url()).pathname.endsWith('/api/v1/me/assistant/conversations/conv1/predict'),
  );
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  expect((await predicted).url()).toContain('/conversations/conv1/predict');

  // The prediction sits in the empty box as its placeholder.
  await expect(box(page)).toHaveAttribute('placeholder', 'kubectl get pods -n my');
  await box(page).press('ArrowRight');
  await expect(box(page)).toHaveValue('kubectl get pods -n my');
});

test('does not predict when the last message is the user', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': conversationEndingWithUser,
  });
  let called = false;
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/predict**', (route) => {
    called = true;
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ prediction: 'should not be used' }),
    });
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('kubectl get pods')).toBeVisible();
  await expect(box(page)).toHaveAttribute('placeholder', 'Ask, or run a command…');
  await page.waitForTimeout(300);
  expect(called).toBe(false);
});

test('does not predict while AI is off', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/status': {
      enabled: false,
      configured: true,
      console_available: true,
      ai_enabled: false,
    },
  });
  let called = false;
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/conv1/predict**', (route) => {
    called = true;
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ prediction: 'should not be used' }),
    });
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.getByText('answer two')).toBeVisible();
  await expect(box(page)).toHaveAttribute(
    'placeholder',
    'Run a command — kubectl … or helm …',
  );
  await page.waitForTimeout(300);
  expect(called).toBe(false);
});
