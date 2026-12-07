import { expect, test, type Page } from '@playwright/test';

const adminUser = {
  user: {
    id: 'u1',
    email: 'admin@example.com',
    display_name: 'Dana Admin',
    enabled: true,
    is_admin: true,
    must_change_password: false,
    sso_linked: false,
  },
  groups: ['platform-admins'],
  auth_method: 'local',
};

const memberUser = {
  user: {
    id: 'u2',
    email: 'member@example.com',
    display_name: 'Mo Member',
    enabled: true,
    is_admin: false,
    must_change_password: false,
    sso_linked: false,
  },
  groups: ['platform'],
  auth_method: 'local',
};

const emptySettings = { configured: false };

const storedSettings = {
  provider: 'anthropic',
  base_url: 'https://api.anthropic.com',
  model: 'claude-opus-5-5',
  max_output_tokens: 4096,
  timeout_seconds: 120,
  enabled: true,
  has_api_key: true,
  api_key_hint: 'sk-ant***1234',
  configured: true,
  updated_at: '2026-12-04T10:00:00Z',
};

type Options = {
  settings?: unknown;
  testResult?: unknown;
  saveStatus?: number;
  saveError?: string;
};

/** Serves the admin page's dependencies. PUTs and test bodies are recorded for assertions. */
async function asAdmin(page: Page, options: Options = {}) {
  const state = {
    settings: options.settings ?? storedSettings,
    puts: [] as unknown[],
    tests: [] as unknown[],
    gets: 0,
  };
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(adminUser) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/status', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ enabled: true, configured: true, console_available: true, ai_enabled: true }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/assistant/settings', async (route) => {
    if (route.request().method() === 'PUT') {
      const body = JSON.parse(route.request().postData() || '{}');
      state.puts.push(body);
      if (options.saveStatus && options.saveStatus >= 400) {
        return route.fulfill({
          status: options.saveStatus,
          contentType: 'application/json',
          body: JSON.stringify({ error: options.saveError ?? 'save failed' }),
        });
      }
      state.settings = { ...storedSettings, ...body, has_api_key: true, configured: true };
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(state.settings),
      });
    }
    state.gets += 1;
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(state.settings),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/assistant/test', (route) => {
    if (route.request().method() === 'POST') {
      state.tests.push(JSON.parse(route.request().postData() || '{}'));
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(options.testResult ?? { ok: true }),
    });
  });
  return state;
}

async function asMember(page: Page) {
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(memberUser) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/status', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ enabled: true, configured: true, console_available: true, ai_enabled: true }),
    }),
  );
}

test('an admin sees the AI provider entry and opens the page', async ({ page }) => {
  await asAdmin(page);
  await page.goto('/');
  await page.getByText('Settings', { exact: true }).click();
  const item = page.getByRole('menuitem', { name: /ai provider/i });
  await expect(item).toBeVisible();
  await item.click();
  await expect(page.getByRole('heading', { name: /ai provider/i })).toBeVisible();
});

test('a member cannot open the page', async ({ page }) => {
  await asMember(page);
  await page.goto('/#/settings/ai-provider');
  await expect(page).toHaveURL(/#\/access/);
  await expect(page.getByRole('heading', { name: /ai provider/i })).toHaveCount(0);
});

// ---- Task 3: the form ----

test('loads the stored settings without revealing the key', async ({ page }) => {
  await asAdmin(page);
  await page.goto('/#/admin/assistant');
  await expect(page.getByLabel(/model/i)).toHaveValue('claude-opus-5-5');
  const key = page.getByLabel(/api key/i);
  // The stored key is represented by its mask, shown as plain text in the box.
  await expect(key).toHaveValue('sk-ant***1234');
  await expect(key).toHaveAttribute('type', 'text');
  await expect(page.locator('.ant-input-password-icon')).toHaveCount(0);
  await expect(page.getByText(/sk-ant-api03-/)).toHaveCount(0);
});

test('loads the provider settings once', async ({ page }) => {
  // The page's load effect depends on the session-expired callback. If that callback is
  // recreated by every App render, the settings refetch and reset the form mid-edit —
  // which is how focusing the key field occasionally restored the mask immediately.
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant');
  await expect(page.getByLabel(/model/i)).toHaveValue('claude-opus-5-5');
  // Let the app's background fetches settle; none of them belongs to this page.
  await page.waitForTimeout(500);
  expect(state.gets).toBe(1);
});

test('focusing the mask clears it, and an empty blur restores it', async ({ page }) => {
  // The mask is not a key: typing must replace it, and looking at it must not risk
  // saving it as the key.
  await asAdmin(page);
  await page.goto('/#/admin/assistant');
  const key = page.getByLabel(/api key/i);
  await key.focus();
  await expect(key).toHaveValue('');
  await key.blur();
  await expect(key).toHaveValue('sk-ant***1234');
});

test('after save the key field says a key is stored', async ({ page }) => {
  // The reported bug: saving cleared the key field with no visible sign that the key was
  // kept, and the next save looked like it would wipe it.
  await asAdmin(page, { settings: emptySettings });
  await page.goto('/#/admin/assistant');
  await page.getByLabel(/base url/i).fill('https://api.anthropic.com');
  await page.getByLabel(/model/i).fill('claude-opus-5-5');
  const key = page.getByLabel(/api key/i);
  await key.fill('sk-ant-secret');
  // Before the save the full key is readable: no password dots, no eye icon.
  await expect(key).toHaveValue('sk-ant-secret');
  await page.getByRole('button', { name: /^save$/i }).click();

  // The save response carries the mask, so the box now shows which key is stored.
  await expect(key).toHaveValue('sk-ant***1234');

  // Coming back later: the mask survives a reload, and saving again keeps the key.
  // (Reload instead of a second immediate click: antd's loading icon lingers in the
  // accessibility tree just after a save, which makes an anchored button name flaky.)
  await page.reload();
  await expect(key).toHaveValue('sk-ant***1234');
  const put = page.waitForRequest((r) => r.method() === 'PUT');
  await page.getByRole('button', { name: /^save$/i }).click();
  const body = JSON.parse((await put).postData() || '{}');
  expect('api_key' in body).toBe(false);
});

test('saves without resending the stored key', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant');
  const put = page.waitForRequest((r) => r.method() === 'PUT');
  await page.getByLabel(/model/i).fill('claude-opus-5-5');
  await page.getByRole('button', { name: /^save$/i }).click();
  const body = JSON.parse((await put).postData() || '{}');
  expect('api_key' in body).toBe(false);
  expect(body.model).toBe('claude-opus-5-5');
  expect(state.puts.length).toBe(1);
});

test('turning AI off sends enabled false', async ({ page }) => {
  await asAdmin(page);
  await page.goto('/#/admin/assistant');
  const put = page.waitForRequest((r) => r.method() === 'PUT');
  await page.getByRole('switch', { name: /ai enabled/i }).click();
  await page.getByRole('button', { name: /^save$/i }).click();
  const body = JSON.parse((await put).postData() || '{}');
  expect(body.enabled).toBe(false);
});

test('test connection does not save', async ({ page }) => {
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant');
  const test = page.waitForRequest((r) => r.url().endsWith('/admin/assistant/test'));
  await page.getByRole('button', { name: /test connection/i }).click();
  await expect(page.getByText(/connection works/i)).toBeVisible();
  await test;
  expect(state.puts.length).toBe(0);
});

test('a failed test shows the provider error', async ({ page }) => {
  await asAdmin(page, { testResult: { ok: false, error: 'provider returned 401: invalid key' } });
  await page.goto('/#/admin/assistant');
  await page.getByRole('button', { name: /test connection/i }).click();
  await expect(page.getByText(/invalid key/i)).toBeVisible();
});

test('test connection sends the unsaved form values', async ({ page }) => {
  // The reported bug: the endpoint tested the stored row, so an edit could not be tested
  // without saving it first.
  const state = await asAdmin(page);
  await page.goto('/#/admin/assistant');
  await page.getByLabel(/model/i).fill('claude-sonnet-5-5');
  const posted = page.waitForRequest(
    (request) => request.method() === 'POST' && request.url().endsWith('/admin/assistant/test'),
  );
  await page.getByRole('button', { name: /test connection/i }).click();
  const body = JSON.parse((await posted).postData() || '{}');
  expect(body.model).toBe('claude-sonnet-5-5');
  // A blank key field keeps the stored key, so the body must omit it rather than send ''.
  expect('api_key' in body).toBe(false);
  // Testing must never write.
  expect(state.puts.length).toBe(0);
  await expect(page.getByText(/connection works/i)).toBeVisible();
});

test('test connection works before the first save', async ({ page }) => {
  const state = await asAdmin(page, { settings: emptySettings });
  await page.goto('/#/admin/assistant');
  // The form starts on Anthropic by default, so the three fields below are the whole config.
  await page.getByLabel(/base url/i).fill('https://api.anthropic.com');
  await page.getByLabel(/model/i).fill('claude-opus-5-5');
  await page.getByLabel(/api key/i).fill('sk-ant-unsaved');
  const posted = page.waitForRequest(
    (request) => request.method() === 'POST' && request.url().endsWith('/admin/assistant/test'),
  );
  await page.getByRole('button', { name: /test connection/i }).click();
  const body = JSON.parse((await posted).postData() || '{}');
  expect(body.api_key).toBe('sk-ant-unsaved');
  expect(body.model).toBe('claude-opus-5-5');
  expect(state.puts.length).toBe(0);
  await expect(page.getByText(/connection works/i)).toBeVisible();
});

test('a first save requires a key', async ({ page }) => {
  await asAdmin(page, {
    settings: emptySettings,
    saveStatus: 400,
    saveError: 'api_key is required on first save',
  });
  await page.goto('/#/admin/assistant');
  await page.getByLabel(/model/i).fill('claude-opus-5-5');
  await page.getByLabel(/base url/i).fill('https://api.anthropic.com');
  await page.getByRole('button', { name: /^save$/i }).click();
  await expect(page.getByText(/api_key is required/i)).toBeVisible();
});

test('trailing slash is normalised after save', async ({ page }) => {
  await asAdmin(page);
  await page.goto('/#/admin/assistant');
  const put = page.waitForRequest((r) => r.method() === 'PUT');
  await page.getByLabel(/base url/i).fill('https://api.example.com/');
  await page.getByRole('button', { name: /^save$/i }).click();
  const body = JSON.parse((await put).postData() || '{}');
  expect(body.base_url).toBe('https://api.example.com');
  await expect(page.getByLabel(/base url/i)).toHaveValue('https://api.example.com');
});

// ---- Task 4: the console's blocked state links admins here ----

async function consoleBlocked(page: Page, isAdmin: boolean) {
  const user = isAdmin ? adminUser : memberUser;
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(user) }),
  );
  await page.route('**/k8s-access/api/v1/me/access', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/status', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        enabled: false,
        configured: false,
        console_available: false,
        ai_enabled: false,
      }),
    }),
  );
  // The page fetches these even when the console is unavailable; leave them unstubbed and
  // the first Promise.all rejects, so the page never reaches the blocked state.
  await page.route('**/k8s-access/api/v1/me/assistant/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/assistant/settings', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(emptySettings),
    }),
  );
}

test('an admin can jump from the console to the provider settings', async ({ page }) => {
  await consoleBlocked(page, true);
  await page.goto('/#/console');
  await page.getByRole('link', { name: /configure the ai provider/i }).click();
  await expect(page).toHaveURL(/#\/settings\/ai-provider/);
  await expect(page.getByRole('heading', { name: /ai provider/i })).toBeVisible();
});

test('a member sees the explanation without the settings link', async ({ page }) => {
  await consoleBlocked(page, false);
  await page.goto('/#/console');
  await expect(page.getByText(/console is not configured/i)).toBeVisible();
  await expect(page.getByRole('link', { name: /configure the ai provider/i })).toHaveCount(0);
});
