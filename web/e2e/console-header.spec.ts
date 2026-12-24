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

test('AI and Logs live in the composer and search is the top-right icon', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1/console?conversation=conv1');

  // D184: the list header carries no chips; the composer names the AI state and the
  // features this conversation can use.
  const listHeader = page.locator('.console-list-label');
  await expect(listHeader.locator('.console-logs-chip')).toHaveCount(0);
  await expect(listHeader.locator('.console-skills-chip')).toHaveCount(0);
  await expect(listHeader.locator('.console-mcp-chip')).toHaveCount(0);
  const composer = page.locator('.console-composer');
  await expect(composer.locator('.console-mode')).toHaveText('Ask the AI');
  await expect(composer.locator('.console-logs-chip')).toHaveText('Logs');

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

test('the feature chips stay inside the composer row', async ({ page }) => {
  await signedIn(page);
  await page.goto('/#/cluster/c1/console?conversation=conv1');

  // The list header is only the title row: nothing chips-like may reappear above it.
  const listOverflow = await page
    .locator('.console-list-label')
    .evaluate((element) => element.scrollWidth - element.clientWidth);
  expect(listOverflow).toBeLessThanOrEqual(0);

  const composerBox = await page.locator('.console-composer').boundingBox();
  const logsBox = await page.locator('.console-logs-chip').boundingBox();
  expect(composerBox && logsBox).toBeTruthy();
  expect(logsBox!.x + logsBox!.width).toBeLessThanOrEqual(composerBox!.x + composerBox!.width);
  expect(logsBox!.y).toBeGreaterThanOrEqual(composerBox!.y);
  // The mode chip and the Logs chip share the row, so neither wraps under the other.
  const modeBox = await page.locator('.console-mode').boundingBox();
  expect(modeBox && logsBox).toBeTruthy();
  expect(Math.abs(modeBox!.y - logsBox!.y)).toBeLessThanOrEqual(6);
  // The count still sits on the title line.
  const titleBox = await page
    .locator('.console-list-label')
    .getByText('Conversations', { exact: true })
    .boundingBox();
  const countBox = await page.locator('.console-count').boundingBox();
  expect(titleBox && countBox).toBeTruthy();
  const titleCenter = titleBox!.y + titleBox!.height / 2;
  const countCenter = countBox!.y + countBox!.height / 2;
  expect(Math.abs(titleCenter - countCenter)).toBeLessThanOrEqual(3);
});

test('the Logs, Skills and MCP chips share one shape', async ({ page }) => {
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

  const selectors = ['.console-logs-chip', '.console-skills-chip', '.console-mcp-chip'];
  for (const selector of selectors) {
    await expect(page.locator('.console-composer ' + selector)).toBeVisible();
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
  const [logs, skills, mcp] = styles;
  for (const style of styles) {
    expect(style.height, style.selector).toBe(logs.height);
    expect(style.padding, style.selector).toBe(logs.padding);
    expect(style.lineHeight, style.selector).toBe(logs.lineHeight);
  }
  // The Skills and MCP chips hold a label and a count, so their inner gap is shared too.
  expect(skills.gap).toBe('5px');
  expect(mcp.gap).toBe(skills.gap);
});

test('the Logs, Skills and MCP chips use the neutral pill with a colored dot', async ({ page }) => {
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

  const selectors = ['.console-logs-chip', '.console-skills-chip', '.console-mcp-chip'];
  for (const selector of selectors) {
    await expect(page.locator('.console-composer ' + selector)).toBeVisible();
  }
  const styles = await page.evaluate((sels) => {
    const mode = getComputedStyle(document.querySelector('.console-mode')!);
    return sels.map((selector) => {
      const el = document.querySelector(selector)!;
      const cs = getComputedStyle(el);
      const dot = el.querySelector('.console-chip-dot');
      return {
        selector,
        border: cs.borderTopColor,
        background: cs.backgroundColor,
        color: cs.color,
        dot: dot ? getComputedStyle(dot).backgroundColor : null,
        mode: {
          border: mode.borderTopColor,
          background: mode.backgroundColor,
          color: mode.color,
        },
      };
    });
  }, selectors);
  const expectedDots = ['rgb(6, 182, 212)', 'rgb(124, 58, 237)', 'rgb(37, 99, 235)'];
  styles.forEach((style, index) => {
    expect(style.border, style.selector).toBe(style.mode.border);
    expect(style.background, style.selector).toBe(style.mode.background);
    expect(style.color, style.selector).toBe(style.mode.color);
    expect(style.dot, style.selector).toBe(expectedDots[index]);
  });
});
