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

const cluster = { id: 'c1', name: 'prod', description: 'Production' };

const conversations = [
  {
    id: 'conv1',
    cluster_id: 'c1',
    cluster_name: 'prod',
    title: 'Check the payment pods',
    status: 'active',
    last_activity_at: '2026-12-04T10:00:00Z',
  },
  {
    id: 'conv2',
    cluster_id: 'c1',
    cluster_name: 'prod',
    title: 'Why did the rollout fail?',
    status: 'active',
    last_activity_at: '2026-12-04T09:00:00Z',
  },
];

function detail(conversation: (typeof conversations)[number], text: string) {
  return {
    conversation,
    messages: [
      {
        ID: `m-${conversation.id}`,
        Role: 'user',
        Seq: 1,
        CreatedAt: '2026-12-04T10:00:01Z',
        Content: [{ type: 'text', text }],
      },
    ],
    tool_runs: [],
    log_searches: [],
  };
}

async function signedIn(page: Page) {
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
      body: JSON.stringify({ clusters: [cluster] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) => {
    const url = route.request().url();
    const body = url.endsWith('/conv1')
      ? detail(conversations[0], 'the first conversation detail')
      : url.endsWith('/conv2')
        ? detail(conversations[1], 'the second conversation detail')
        : { conversations };
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(body),
    });
  });
}

test('the console stays scoped to the cluster and updates the conversation query', async ({
  page,
}) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');

  await expect(page.locator('[data-conversation-id="conv1"]')).toHaveCount(1);
  await expect(page.locator('[data-conversation-id="conv2"]')).toHaveCount(1);

  await page.locator('[data-conversation-id="conv2"]').click();

  await expect(page).toHaveURL(/conversation=conv2/);
  await expect(page.getByText('the second conversation detail')).toBeVisible();
});
