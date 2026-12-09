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

const detail = {
  conversation,
  messages: [
    {
      ID: 'm1',
      Role: 'assistant',
      Seq: 1,
      CreatedAt: '2026-12-04T10:00:00Z',
      Content: [{ type: 'text', Text: 'The container was killed: OOMKilled.' }],
    },
    {
      ID: 'm2',
      Role: 'assistant',
      Seq: 2,
      CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', Text: 'Raising the memory limit would help.' }],
    },
  ],
  tool_runs: [
    {
      ID: 'run1',
      Command: 'kubectl describe pod api-7f9',
      Classification: 'read_only',
      Mode: 'display',
      Initiator: 'assistant',
      Status: 'finished',
      ExitCode: 0,
      Output: 'Last State: Terminated\n  Reason: OOMKilled',
      OutputBytes: 40,
      OutputLines: 2,
      Sensitive: false,
    },
  ],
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
    '/api/v1/me/assistant/status': { enabled: true, configured: true, console_available: true, ai_enabled: true },
    '/api/v1/me/assistant/clusters': clusters,
    '/api/v1/me/assistant/conversations': { conversations: [conversation] },
    '/api/v1/me/assistant/conversations/conv1': detail,
    ...fixtures,
  };
  for (const [path, body] of Object.entries(all)) {
    await page.route(`**/k8s-access${path}**`, (route) =>
      route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(body) }),
    );
  }
}

test('the search pill is in the title bar', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  await expect(input).toBeVisible();
  await expect(input).toHaveAttribute('placeholder', 'Search in conversation');
  await expect(page.locator('.console-titlebar').getByRole('search')).toBeVisible();
  await expect(page.locator('.console-search-pill .console-search-count')).toHaveCount(0);
});

/** The pill's visible width; 240 closed, 360 active. */
async function pillWidth(page: Page): Promise<number> {
  const box = await page.locator('.console-search-pill').boundingBox();
  return Math.round(box?.width ?? 0);
}

test('Ctrl+F opens the search pill and focuses it', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  const pill = page.locator('.console-search-pill');
  await expect(input).toBeVisible();
  // Closed: a short grey pill.
  expect(await pillWidth(page)).toBe(240);
  await expect(pill).toHaveCSS('background-color', 'rgb(237, 244, 249)');
  await page.keyboard.press('Control+f');
  await expect(input).toBeFocused();
  // Active: wider and white, so the shortcut has a visible effect.
  expect(await pillWidth(page)).toBe(360);
  await expect(pill).toHaveCSS('background-color', 'rgb(255, 255, 255)');
});

test('an empty search folds when focus leaves the pill', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(
    page.getByRole('textbox', { name: /search this conversation/i }),
  ).toBeVisible();
  await page.keyboard.press('Control+f');
  await expect.poll(() => pillWidth(page)).toBe(360);
  await page.getByRole('textbox', { name: /command or question/i }).focus();
  await expect.poll(() => pillWidth(page)).toBe(240);
});

test('Escape clears the search from anywhere', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  await input.fill('oomkilled');
  await expect(page.locator('.console-search-count')).toBeVisible();
  await expect(page.locator('.console-search-pill')).toHaveClass(/active/);
  // Focus leaves the input when the user clicks a match or the transcript; Escape must
  // still clear the query and fold the controls away.
  await page.getByRole('textbox', { name: /command or question/i }).focus();
  await page.keyboard.press('Escape');
  await expect(input).toHaveValue('');
  await expect(page.locator('.console-search-pill .console-search-count')).toHaveCount(0);
  await expect(page.locator('.console-search-pill')).not.toHaveClass(/active/);
  expect(await pillWidth(page)).toBe(240);
});

test('Escape returns focus to where the search was opened from', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const composer = page.getByRole('textbox', { name: /command or question/i });
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  await composer.focus();
  await page.keyboard.press('Control+f');
  await expect(input).toBeFocused();
  await page.keyboard.press('Escape');
  await expect(composer).toBeFocused();
});

test('the close button returns focus to where the search was opened from', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const composer = page.getByRole('textbox', { name: /command or question/i });
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  await composer.focus();
  await page.keyboard.press('Control+f');
  await input.fill('oomkilled');
  await page.getByRole('button', { name: 'Close search' }).click();
  await expect(composer).toBeFocused();
});

test('closing a search opened from the title bar focuses the composer', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const composer = page.getByRole('textbox', { name: /command or question/i });
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  // A click opens the search; there is no earlier element to return to.
  await input.click();
  await input.fill('oomkilled');
  await page.getByRole('button', { name: 'Close search' }).click();
  await expect(composer).toBeFocused();
});

test('Ctrl+F refocuses an open search after focus moved away', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const composer = page.getByRole('textbox', { name: /command or question/i });
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  await input.fill('oomkilled');
  await composer.focus();
  await page.keyboard.press('Control+f');
  await expect(input).toBeFocused();
});

test('Escape does not move focus that is already outside the search', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  const composer = page.getByRole('textbox', { name: /command or question/i });
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  await input.fill('oomkilled');
  await composer.focus();
  await page.keyboard.press('Escape');
  await expect(input).toHaveValue('');
  await expect(composer).toBeFocused();
});

test('counts matches in prose and inside command output', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('oomkilled');
  // Two places: the assistant's sentence and the command output.
  await expect(page.getByText('1 / 2')).toBeVisible();
  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('2 / 2')).toBeVisible();
});

test('counts hits inside a markdown table in reading order', async ({ page }) => {
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages: [
        {
          ID: 'm1',
          Role: 'assistant',
          Seq: 1,
          CreatedAt: '2026-12-04T10:00:00Z',
          Content: [
            { type: 'text', Text: '| ns | note |\n|---|---|\n| default | default namespace |' },
          ],
        },
      ],
      tool_runs: [],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.md-table')).toBeVisible();
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('default');
  await expect(page.getByText('1 / 2')).toBeVisible();
  await expect(page.locator('mark.search-hit')).toHaveCount(2);
  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('2 / 2')).toBeVisible();
});

test('counts every occurrence, not every matching card', async ({ page }) => {
  // The reported bug: the total counted matching cards, so one long output with five
  // hits reported "1 / 1" instead of five results.
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': {
      conversation,
      messages: [
        {
          ID: 'm1',
          Role: 'assistant',
          Seq: 1,
          CreatedAt: '2026-12-04T10:00:00Z',
          Content: [{ type: 'text', Text: 'OOMKilled twice: OOMKilled, OOMKilled.' }],
        },
      ],
      tool_runs: [
        {
          ...detail.tool_runs[0],
          Output: 'Reason: OOMKilled\nOOMKilled\nOOMKilled',
          OutputBytes: 50,
          OutputLines: 3,
        },
      ],
    },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('oomkilled');

  await expect(page.getByText('1 / 6')).toBeVisible();
  await expect(page.locator('mark.search-hit')).toHaveCount(6);
  await expect(page.locator('mark.search-current')).toHaveCount(1);

  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('2 / 6')).toBeVisible();
  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('3 / 6')).toBeVisible();
  await page.getByRole('button', { name: /previous match/i }).click();
  await expect(page.getByText('2 / 6')).toBeVisible();
});

/** Whether the active match is inside the transcript's visible window. */
async function currentMarkVisible(page: Page) {
  const mark = await page.locator('mark.search-current').boundingBox();
  const scroller = await page.locator('.console-thread-scroll').boundingBox();
  if (!mark || !scroller) return false;
  return mark.y >= scroller.y && mark.y + mark.height <= scroller.y + scroller.height;
}

test('next and previous scroll to the active occurrence', async ({ page }) => {
  const messages = Array.from({ length: 30 }, (_, index) => ({
    ID: `m${index}`,
    Role: 'assistant',
    Seq: index + 1,
    CreatedAt: new Date(Date.UTC(2026, 11, 4, 10, 0, index)).toISOString(),
    Content: [
      {
        type: 'text',
        Text:
          index === 0 || index === 29
            ? `needle is here in message ${index}.`
            : `filler ${index}: ${'a line of filler text that takes space. '.repeat(4)}`,
      },
    ],
  }));
  await signedIn(page, {
    '/api/v1/me/assistant/conversations/conv1': { conversation, messages, tool_runs: [] },
  });
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await expect(page.locator('.console-msg')).toHaveCount(30);

  await page.getByRole('textbox', { name: /search this conversation/i }).fill('needle');
  await expect(page.getByText('1 / 2')).toBeVisible();
  await expect(page.locator('mark.search-current')).toHaveCount(1);
  await expect.poll(() => currentMarkVisible(page)).toBe(true);

  await page.getByRole('button', { name: /next match/i }).click();
  await expect(page.getByText('2 / 2')).toBeVisible();
  await expect.poll(() => currentMarkVisible(page)).toBe(true);

  await page.getByRole('button', { name: /previous match/i }).click();
  await expect(page.getByText('1 / 2')).toBeVisible();
  await expect.poll(() => currentMarkVisible(page)).toBe(true);
});

test('expands a collapsed card that holds a match', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  // The card starts collapsed: its output is present but short.
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('terminated');
  await expect(page.getByText('1 / 1')).toBeVisible();
  await expect(page.getByText(/Reason: OOMKilled/)).toBeVisible();
});

test('shows no matches for an absent term', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/console?cluster=c1&conversation=conv1');
  await page.getByRole('textbox', { name: /search this conversation/i }).fill('nonexistent');
  await expect(page.getByText('0 / 0')).toBeVisible();
});
