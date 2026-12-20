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

const cluster = {
  id: 'c1',
  name: 'prod',
  description: 'Production',
  logs_available: true,
};

const conversation = {
  id: 'conv1',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'Check the payment pods',
  status: 'active',
  last_activity_at: '2026-12-04T10:00:00Z',
};

const detail = {
  conversation,
  messages: [
    {
      ID: 'm1',
      Role: 'user',
      Seq: 1,
      CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', text: 'Why is payment-api restarting?' }],
    },
  ],
  tool_runs: [],
  log_searches: [],
};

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
        ai_allowed: true,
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
    const body = url.endsWith('/conv1') ? detail : { conversations: [conversation] };
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(body),
    });
  });
}

test('AI and Logs live in the list header and search is the top-right icon', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1/console?conversation=conv1');

  const listHeader = page.locator('.console-list-label');
  await expect(listHeader.getByText(/AI/)).toBeVisible();
  await expect(listHeader.getByText('Logs')).toBeVisible();

  const search = page.getByRole('button', { name: 'Search in conversation' });
  await expect(search).toBeVisible();
  await expect(search).toHaveCSS('width', '40px');

  await search.hover();
  await expect(page.getByText('Search in conversation')).toBeVisible();

  await search.click();
  await expect(page.getByRole('textbox', { name: 'Search this conversation' })).toBeFocused();
  await expect(page.getByText('Check the payment pods')).toHaveCount(1);
});

test('the search floats on the conversation and the list toggle lives in the list', async ({
  page,
}) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1/console?conversation=conv1');

  // No toolbar/title bar row: both controls sit inside their own panel.
  await expect(page.locator('.console-toolbar')).toHaveCount(0);
  const list = page.locator('.console-list');
  const main = page.locator('.console-main');
  const hide = main.getByRole('button', { name: 'Hide conversation list' });
  await expect(hide).toBeVisible();
  const search = main.getByRole('button', { name: 'Search in conversation' });
  await expect(search).toBeVisible();

  // Clear the transcript scrollbar, which runs along the panel's right edge.
  const mainBox = await main.boundingBox();
  const searchBox = await search.boundingBox();
  expect(mainBox && searchBox).toBeTruthy();
  expect(mainBox!.x + mainBox!.width - (searchBox!.x + searchBox!.width)).toBeGreaterThanOrEqual(
    34,
  );

  await hide.click();
  await expect(list).toHaveCount(0);
  const show = main.getByRole('button', { name: 'Show conversation list' });
  await expect(show).toBeVisible();
  await show.click();
  await expect(page.locator('.console-list')).toBeVisible();
});

test('the Logs chip stays inside the conversation list header', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1/console?conversation=conv1');

  const listBox = await page.locator('.console-list').boundingBox();
  const logsBox = await page.locator('.console-logs-chip').boundingBox();
  expect(listBox && logsBox).toBeTruthy();
  expect(logsBox!.x + logsBox!.width).toBeLessThanOrEqual(listBox!.x + listBox!.width);
  const overflow = await page
    .locator('.console-list-label')
    .evaluate((element) => element.scrollWidth - element.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);

  // The AI and Logs chips sit above the panel title.
  const flagsBox = await page.locator('.console-list-flags').boundingBox();
  const titleBox = await page
    .locator('.console-list-label')
    .getByText('Conversations', { exact: true })
    .boundingBox();
  expect(flagsBox && titleBox).toBeTruthy();
  expect(flagsBox!.y + flagsBox!.height).toBeLessThanOrEqual(titleBox!.y + 1);
  // The two chips align left with the title, and the count moves onto the title line.
  expect(Math.abs(flagsBox!.x - titleBox!.x)).toBeLessThanOrEqual(1);
  const countBox = await page.locator('.console-count').boundingBox();
  expect(countBox).toBeTruthy();
  const titleCenter = titleBox!.y + titleBox!.height / 2;
  const countCenter = countBox!.y + countBox!.height / 2;
  expect(Math.abs(titleCenter - countCenter)).toBeLessThanOrEqual(3);
});

test('the AI, Logs, Skills and MCP chips share one shape', async ({ page }) => {
  await signedIn(page);
  await page.route('**/k8s-access/api/v1/me/assistant/clusters/c1/skills', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        enabled: true,
        skills: [{ name: 'checkout', description: 'Troubleshoot checkout.' }],
      }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters/c1/mcp-servers', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        enabled: true,
        servers: [
          {
            name: 'support',
            description: 'Support agent',
            auto_run: true,
            tools: [{ name: 'ask_agent', description: 'Ask the agent' }],
          },
        ],
      }),
    }),
  );
  await page.goto('/#/cluster/c1/console?conversation=conv1');

  const selectors = ['.ai-flag', '.console-logs-chip', '.console-skills-chip', '.console-mcp-chip'];
  for (const selector of selectors) {
    await expect(page.locator(selector)).toBeVisible();
  }
  const styles = await page.evaluate((sels) => {
    return sels.map((selector) => {
      const el = document.querySelector(selector)!;
      const cs = getComputedStyle(el);
      return {
        selector,
        height: Math.round(el.getBoundingClientRect().height),
        padding: `${cs.paddingTop} ${cs.paddingRight} ${cs.paddingBottom} ${cs.paddingLeft}`,
        lineHeight: cs.lineHeight,
        gap: cs.gap,
      };
    });
  }, selectors);
  const [ai, , skills, mcp] = styles;
  for (const style of styles) {
    expect(style.height, style.selector).toBe(ai.height);
    expect(style.padding, style.selector).toBe(ai.padding);
    expect(style.lineHeight, style.selector).toBe(ai.lineHeight);
  }
  // The AI, Skills and MCP chips have an icon and a label, so their inner gap is shared too.
  expect(ai.gap).toBe('5px');
  expect(skills.gap).toBe(ai.gap);
  expect(mcp.gap).toBe(ai.gap);
});
