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
    '/api/v1/me/assistant/status': {
      enabled: true,
      configured: true,
      console_available: true,
      ai_enabled: true,
    },
    '/api/v1/me/assistant/clusters': clusters,
    '/api/v1/me/assistant/conversations': { conversations: [conversation] },
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages: [],
      tool_runs: [],
    },
    ...fixtures,
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) => {
      if (route.request().method() !== 'GET') {
        return route.fulfill({ status: 200, contentType: 'application/json', body: '{}' });
      }
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(body),
      });
    });
  }
}

/** A conversation long enough that the transcript must scroll. */
function longConversation() {
  const messages = Array.from({ length: 60 }, (_, index) => ({
    ID: `m${index}`,
    Role: index % 2 === 0 ? 'user' : 'assistant',
    Content: `message ${index} ${'with enough text to take a few lines. '.repeat(6)}`,
    Seq: index,
  }));
  return { conversation, messages, tool_runs: [] };
}

/** The distance left below the transcript's last line. */
function distanceFromBottom(page: Page) {
  return page
    .locator('.console-thread-scroll')
    .evaluate(
      (el) => el.scrollHeight - el.clientHeight - el.scrollTop,
    );
}

test('a long conversation opens at its latest message', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': longConversation(),
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-msg')).toHaveCount(60);
  // A chat opens where the newest turn is, not at the very first message.
  await expect.poll(() => distanceFromBottom(page)).toBeLessThan(4);
});

test('scrolling up offers a jump back to the latest message', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': longConversation(),
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-msg')).toHaveCount(60);

  await page.locator('.console-thread-scroll').evaluate((el) => {
    el.scrollTop = 0;
  });
  const jump = page.getByRole('button', { name: /jump to (the )?latest/i });
  await expect(jump).toBeVisible();

  await jump.click();
  await expect.poll(() => distanceFromBottom(page)).toBeLessThan(4);
  await expect(jump).toHaveCount(0);
});

test('the jump-to-latest button sits in the centre of the transcript', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': longConversation(),
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-msg')).toHaveCount(60);
  await page.locator('.console-thread-scroll').evaluate((el) => {
    el.scrollTop = 0;
  });

  const jump = page.getByRole('button', { name: /jump to (the )?latest/i });
  await expect(jump).toBeVisible();
  const button = await jump.boundingBox();
  const region = await page.locator('.console-thread-wrap').boundingBox();
  expect(button).not.toBeNull();
  expect(region).not.toBeNull();
  const buttonCentre = button!.x + button!.width / 2;
  const regionCentre = region!.x + region!.width / 2;
  expect(Math.abs(buttonCentre - regionCentre)).toBeLessThan(2);
});

test('only the transcript scrolls; title, list and composer stay in place', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': longConversation(),
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-msg')).toHaveCount(60);

  const metrics = await page.evaluate(() => {
    const thread = document.querySelector('.console-thread-scroll') as HTMLElement;
    const title = document.querySelector('.console-titlebar') as HTMLElement;
    const list = document.querySelector('.console-list') as HTMLElement;
    const composer = document.querySelector('.console-composer') as HTMLElement;
    return {
      docScrollHeight: document.documentElement.scrollHeight,
      viewportHeight: window.innerHeight,
      threadClientHeight: thread.clientHeight,
      threadScrollHeight: thread.scrollHeight,
      titleTop: title.getBoundingClientRect().top,
      listBottom: list.getBoundingClientRect().bottom,
      composerBottom: composer.getBoundingClientRect().bottom,
    };
  });

  // The page itself never scrolls: the shell is pinned to the viewport.
  expect(metrics.docScrollHeight).toBeLessThanOrEqual(metrics.viewportHeight + 1);
  // Only the conversation transcript has its own scroll.
  expect(metrics.threadScrollHeight).toBeGreaterThan(metrics.threadClientHeight);
  // The title, the list and the input box are all inside the viewport.
  expect(metrics.titleTop).toBeGreaterThanOrEqual(0);
  expect(metrics.listBottom).toBeLessThanOrEqual(metrics.viewportHeight + 1);
  expect(metrics.composerBottom).toBeLessThanOrEqual(metrics.viewportHeight + 1);
});
