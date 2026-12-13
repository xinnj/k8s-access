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

const consoleHash = '/#/cluster/c1/console?conversation=conv1';

/** The search is a toolbar icon until opened; opening mounts and focuses the input. */
async function openSearch(page: Page) {
  await page.getByRole('button', { name: 'Search in conversation' }).click();
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  await expect(input).toBeFocused();
  return input;
}

/** The pill's visible width; the open search is 360 wide. */
async function pillWidth(page: Page): Promise<number> {
  const box = await page.locator('.console-search-pill').boundingBox();
  return Math.round(box?.width ?? 0);
}

test('the search is a conversation icon until opened', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
  const button = page.getByRole('button', { name: 'Search in conversation' });
  await expect(button).toBeVisible();
  await expect(button).toHaveCSS('width', '40px');
  await expect(page.locator('.console-toolbar')).toHaveCount(0);
  await expect(page.locator('.console-main').getByRole('button', { name: 'Search in conversation' })).toBeVisible();
  await expect(page.getByRole('textbox', { name: /search this conversation/i })).toHaveCount(0);

  await button.click();
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  await expect(input).toBeFocused();
  await expect(input).toHaveAttribute('placeholder', 'Search in conversation');
  await expect(page.locator('.console-search-pill')).toBeVisible();
  await expect(page.locator('.console-search-count')).toHaveCount(0);
});

test('Ctrl+F opens the search pill and focuses it', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  const pill = page.locator('.console-search-pill');
  await expect(
    page.getByRole('button', { name: 'Search in conversation' }),
  ).toBeVisible();
  await page.keyboard.press('Control+f');
  await expect(input).toBeFocused();
  // Opened: the pill is wide and white, so the shortcut has a visible effect.
  expect(await pillWidth(page)).toBe(360);
  await expect(pill).toHaveCSS('background-color', 'rgb(255, 255, 255)');
});

test('an empty search folds when focus leaves the pill', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
  await openSearch(page);
  await expect(page.locator('.console-search-pill')).toBeVisible();
  await page.getByRole('textbox', { name: /command or question/i }).focus();
  await expect(page.locator('.console-search-pill')).toHaveCount(0);
  await expect(
    page.getByRole('button', { name: 'Search in conversation' }),
  ).toBeVisible();
});

test('Escape clears the search from anywhere', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
  const input = await openSearch(page);
  await input.fill('oomkilled');
  await expect(page.locator('.console-search-count')).toBeVisible();
  await expect(page.locator('.console-search-pill')).toHaveClass(/active/);
  // Focus leaves the input when the user clicks a match or the transcript; Escape must
  // still clear the query and fold the controls away.
  await page.getByRole('textbox', { name: /command or question/i }).focus();
  await page.keyboard.press('Escape');
  await expect(page.locator('.console-search-pill')).toHaveCount(0);
  await expect(
    page.getByRole('button', { name: 'Search in conversation' }),
  ).toBeVisible();
});

test('Escape returns focus to where the search was opened from', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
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
  await page.goto(consoleHash);
  const composer = page.getByRole('textbox', { name: /command or question/i });
  const input = page.getByRole('textbox', { name: /search this conversation/i });
  await composer.focus();
  await page.keyboard.press('Control+f');
  await input.fill('oomkilled');
  await page.getByRole('button', { name: 'Close search' }).click();
  await expect(composer).toBeFocused();
});

test('closing a search opened from the toolbar focuses the composer', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
  const composer = page.getByRole('textbox', { name: /command or question/i });
  const input = await openSearch(page);
  await input.fill('oomkilled');
  await page.getByRole('button', { name: 'Close search' }).click();
  await expect(composer).toBeFocused();
});

test('Ctrl+F refocuses an open search after focus moved away', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
  const composer = page.getByRole('textbox', { name: /command or question/i });
  const input = await openSearch(page);
  await input.fill('oomkilled');
  await composer.focus();
  await page.keyboard.press('Control+f');
  await expect(input).toBeFocused();
});

test('Escape does not move focus that is already outside the search', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
  const composer = page.getByRole('textbox', { name: /command or question/i });
  const input = await openSearch(page);
  await input.fill('oomkilled');
  await composer.focus();
  await page.keyboard.press('Escape');
  await expect(page.locator('.console-search-pill')).toHaveCount(0);
  await expect(composer).toBeFocused();
});

test('counts matches in prose and inside command output', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
  await (await openSearch(page)).fill('oomkilled');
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
  await page.goto(consoleHash);
  await expect(page.locator('.md-table')).toBeVisible();
  await (await openSearch(page)).fill('default');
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
  await page.goto(consoleHash);
  await (await openSearch(page)).fill('oomkilled');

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
  await page.goto(consoleHash);
  await expect(page.locator('.console-msg')).toHaveCount(30);

  await (await openSearch(page)).fill('needle');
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
  await page.goto(consoleHash);
  // The card starts collapsed: its output is present but short.
  await (await openSearch(page)).fill('terminated');
  await expect(page.getByText('1 / 1')).toBeVisible();
  await expect(page.getByText(/Reason: OOMKilled/)).toBeVisible();
});

test('shows no matches for an absent term', async ({ page }) => {
  await signedIn(page);
  await page.goto(consoleHash);
  await (await openSearch(page)).fill('nonexistent');
  await expect(page.getByText('0 / 0')).toBeVisible();
});
