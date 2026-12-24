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

const status = { enabled: true, configured: true, console_available: true, ai_enabled: true };
const clusters = { clusters: [{ id: 'c1', name: 'prod', description: 'Production' }] };
const conv1 = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'existing chat',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};
const conv2 = {
  id: 'conv2',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: '',
  status: 'active',
  last_activity_at: '2026-12-25T05:00:00Z',
};

type MessageRoute = (body: Record<string, unknown>, path: string) => unknown;

/**
 * Sets up the signed-in console. `onMessage` decides what a POST to `…/messages` answers:
 * a JSON suggestion once and a stream afterwards, or a forced stream. Returns the recorded
 * message POSTs so tests can assert URLs and bodies.
 */
async function signedIn(page: Page, onMessage: MessageRoute) {
  const messagePosts: { path: string; body: Record<string, unknown> }[] = [];
  let created = 0;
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
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(status) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(clusters) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) => {
    const request = route.request();
    const pathname = new URL(request.url()).pathname;
    if (request.method() === 'POST' && pathname.endsWith('/conversations')) {
      created += 1;
      const conversation = created === 1 ? conv2 : { ...conv2, id: `conv${created + 1}` };
      return route.fulfill({
        status: 201,
        contentType: 'application/json',
        body: JSON.stringify({ conversation }),
      });
    }
    if (request.method() === 'POST' && pathname.endsWith('/messages')) {
      const body = JSON.parse(request.postData() || '{}') as Record<string, unknown>;
      messagePosts.push({ path: pathname, body });
      const answer = onMessage(body, pathname);
      if (answer && typeof answer === 'object' && 'suggest' in (answer as Record<string, unknown>)) {
        return route.fulfill({
          status: 200,
          contentType: 'application/json',
          body: JSON.stringify({ suggest_new_conversation: true }),
        });
      }
      return route.fulfill({
        status: 200,
        contentType: 'text/event-stream',
        body: `data: ${JSON.stringify({ type: 'text_delta', text: 'ok' })}\n\ndata: ${JSON.stringify({ type: 'run_finished' })}\n\n`,
      });
    }
    if (request.method() === 'GET' && pathname.endsWith('/conversations/conv1')) {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          conversation: conv1,
          messages: [
            {
              ID: 'm1',
              Role: 'user',
              Seq: 1,
              CreatedAt: '2026-12-04T10:00:00Z',
              Content: [{ type: 'text', text: 'old question' }],
            },
            {
              ID: 'm2',
              Role: 'assistant',
              Seq: 2,
              CreatedAt: '2026-12-04T10:00:01Z',
              Content: [{ type: 'Text', Text: 'old answer' }],
            },
          ],
          tool_runs: [],
        }),
      });
    }
    if (request.method() === 'GET' && pathname.includes('/conversations/conv2')) {
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify({
          conversation: conv2,
          messages: [],
          tool_runs: [],
        }),
      });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [conv1] }),
    });
  });
  return messagePosts;
}

const box = (page: Page) => page.getByRole('textbox', { name: /command or question/i });

test('a suggestion shows the card, keeps the text, and Create sends it in a new conversation', async ({
  page,
}) => {
  let first = true;
  const posts = await signedIn(page, () => {
    if (first) {
      first = false;
      return { suggest: true };
    }
    return null;
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await box(page).fill('查一下 getAvailableRooms 的调用');
  await page.getByRole('button', { name: 'Send' }).click();

  const card = page.getByRole('alertdialog', { name: /new conversation suggestion/i });
  await expect(card).toBeVisible();
  await expect(card).toContainText('This message looks unrelated to the current conversation');
  await expect(card).toContainText('查一下 getAvailableRooms 的调用');
  // Nothing was stored: the optimistic bubble is withdrawn and the text is back in the box.
  await expect(page.locator('.console-msg.user').getByText('查一下 getAvailableRooms 的调用')).toHaveCount(0);
  await expect(box(page)).toHaveValue('查一下 getAvailableRooms 的调用');
  await expect(page.getByText('old answer')).toBeVisible();
  // The first POST went to the current conversation.
  expect(posts[0].path).toContain('/conversations/conv1/messages');
  expect(posts[0].body.content).toBe('查一下 getAvailableRooms 的调用');

  const createRequest = page.waitForRequest(
    (request) =>
      request.method() === 'POST' &&
      new URL(request.url()).pathname.endsWith('/api/v1/me/assistant/conversations'),
  );
  await card.getByRole('button', { name: 'Create new conversation' }).click();
  await createRequest;
  // The re-send goes to the new conversation, without a force flag: it has no history.
  await expect.poll(() => posts.length).toBeGreaterThanOrEqual(2);
  expect(posts[1].path).toContain('/conversations/conv2/messages');
  expect(posts[1].body.content).toBe('查一下 getAvailableRooms 的调用');
  expect(posts[1].body.force).toBeUndefined();
  await expect(card).toHaveCount(0);
});

test('Continue here re-sends the text to the current conversation with force', async ({ page }) => {
  let first = true;
  const posts = await signedIn(page, () => {
    if (first) {
      first = false;
      return { suggest: true };
    }
    return null;
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await box(page).fill('something unrelated');
  await page.getByRole('button', { name: 'Send' }).click();

  const card = page.getByRole('alertdialog', { name: /new conversation suggestion/i });
  await expect(card).toBeVisible();
  await card.getByRole('button', { name: 'Continue here' }).click();
  await expect.poll(() => posts.length).toBeGreaterThanOrEqual(2);
  expect(posts[1].path).toContain('/conversations/conv1/messages');
  expect(posts[1].body.content).toBe('something unrelated');
  expect(posts[1].body.force).toBe(true);
  await expect(card).toHaveCount(0);
});
