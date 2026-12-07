import { expect, test, type Page } from '@playwright/test';

const baseURL = process.env.E2E_BASE_URL;
const email = process.env.E2E_EMAIL;
const password = process.env.E2E_PASSWORD;

test.skip(
  !baseURL || !email || !password,
  'set E2E_BASE_URL, E2E_EMAIL and E2E_PASSWORD to run the live smoke test',
);

const basePath = new URL(baseURL ?? 'http://127.0.0.1').pathname.replace(/\/$/, '');

/**
 * Signs in through whichever login the deployment offers: the portal's own form when it
 * is on the page, or the identity provider's form after the redirect.
 */
async function signIn(page: Page) {
  await page.goto(baseURL!);
  if (page.url().startsWith(baseURL!)) {
    await page.getByLabel('Email').fill(email!);
    await page.getByLabel('Password').fill(password!);
  } else {
    // Keycloak's login form; the deployment enables OIDC, which disables local login.
    // Address the inputs by id: getByLabel('Password') also matches the "Show password"
    // toggle button.
    await page.locator('input#username').fill(email!);
    await page.locator('input#password').fill(password!);
  }
  await page.getByRole('button', { name: /^sign in$/i }).click();
  await expect(page.getByRole('heading', { name: 'My access' })).toBeVisible({
    // The first visit of a run can be slow (cold ingress, cold provider session).
    timeout: 60_000,
  });
}

/** Signs in and opens the console, waiting for the sidebar clusters and the transcript. */
async function openConsole(page: Page) {
  await signIn(page);
  await page.goto(`${baseURL!}/#/console`);
  // D36: the clusters are indented children of the Cluster console menu item.
  await expect(page.locator('.console-nav-cluster').first()).toBeVisible({ timeout: 30_000 });
  await expect(page.getByRole('textbox', { name: /command or question/i })).toBeVisible();
  await page.waitForLoadState('networkidle');
}

/** Runs one command and returns the card that the transcript adds for it. */
async function runCommand(page: Page, command: string) {
  const before = await page.locator('.cmd').count();
  await page.getByRole('textbox', { name: /command or question/i }).fill(command);
  await page.getByRole('button', { name: 'Run' }).click();
  await expect(page.locator('.cmd')).toHaveCount(before + 1, { timeout: 60_000 });
  return page.locator('.cmd').last();
}

test('live portal: local login reaches My access', async ({ page }) => {
  await signIn(page);
});

test('live console: the title bar names the cluster and the AI state', async ({ page }) => {
  await openConsole(page);
  const bar = page.locator('.console-titlebar');
  await expect(bar.locator('.console-tb-cluster')).not.toBeEmpty();
  await expect(bar.getByText(/AI (on|off)/)).toBeVisible();
});

test('live console: a typed command runs and appears in the transcript', async ({ page }) => {
  test.setTimeout(120_000);
  await openConsole(page);

  // `kubectl version` needs no RBAC on namespaced objects, so it fails only when the
  // credential path itself is broken — exactly what this test is for.
  const card = await runCommand(page, 'kubectl version');
  await expect(card).toContainText('kubectl version');
  await expect(card).toContainText('exit 0', { timeout: 60_000 });
  // The gateway's 401 used to surface as this text, with nothing else to go on.
  await expect(card).not.toContainText('provide credentials');
  await expect(card).not.toContainText('You must be logged in');
});

test('live console: a question is refused while AI is off, commands still run', async ({ page }) => {
  await openConsole(page);
  const chip = (await page.locator('.ai-flag').innerText()).trim();
  test.skip(chip === 'AI on', 'AI is enabled on this deployment; the off state is not exercised');

  const box = page.getByRole('textbox', { name: /command or question/i });
  await expect(page.locator('.console-mode')).toHaveText('AI off — commands only');
  await box.fill('why is the api pod restarting?');
  // The chip carries the state; the composer must not add a long hint.
  await expect(page.locator('.console-composer .ant-alert')).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Send' })).toBeDisabled();

  // The same box still accepts a command.
  await box.fill('kubectl version');
  await expect(page.getByRole('button', { name: 'Run' })).toBeEnabled();
});

test('live console: a question reaches the model and the answer is stored', async ({ page }) => {
  test.setTimeout(180_000);
  await openConsole(page);
  const chip = (await page.locator('.ai-flag').innerText()).trim();
  test.skip(chip === 'AI off', 'AI is disabled on this deployment; chat is refused by design');

  const assistantTurns = page.locator('.console-who', { hasText: 'Assistant' });
  const before = await assistantTurns.count();
  await page.getByRole('textbox', { name: /command or question/i }).fill('Reply with the single word: pong');
  await page.getByRole('button', { name: 'Send' }).click();

  // The answer is stored when the stream closes and then loaded into the transcript.
  await expect(assistantTurns).toHaveCount(before + 1, { timeout: 120_000 });
  await expect(page.locator('.console-bubble').last()).not.toBeEmpty();
  await expect(page.getByText(/Connection lost/i)).toHaveCount(0);
});

test('live console: results are not credential failures for an ordinary read', async ({ page }) => {
  test.setTimeout(120_000);
  await openConsole(page);
  const card = await runCommand(page, 'kubectl get pods');
  // Either the user may read the namespace (exit 0) or RBAC refuses it (Forbidden), but
  // the command must reach the cluster with the user's identity either way.
  await expect(card).not.toContainText('provide credentials');
  await expect(card).not.toContainText('You must be logged in');
  await expect(card).toContainText(/exit \d+/);
  await expect(card).toContainText('read-only');
});

test('live console: a new conversation can be created and deleted', async ({ page }) => {
  test.setTimeout(120_000);
  await openConsole(page);
  await page.getByRole('button', { name: /new conversation/i }).click();
  await expect(page).toHaveURL(/conversation=/, { timeout: 30_000 });

  const deleted = page.waitForRequest(
    (request) => request.method() === 'DELETE' && request.url().includes('/assistant/conversations/'),
  );
  // The actions menu lives on the conversation row and appears on hover.
  const row = page.locator('.console-convo-row.selected');
  await row.hover();
  await row.getByRole('button', { name: /conversation actions/i }).click();
  await page.getByRole('menuitem', { name: /delete conversation/i }).click();
  await expect(page.getByRole('dialog')).toBeVisible();
  await page.getByRole('dialog').getByRole('button', { name: /^delete$/i }).click();
  await deleted;
  await expect(page).not.toHaveURL(/conversation=/);
});

test('live console: search finds text inside a command card', async ({ page }) => {
  test.setTimeout(120_000);
  await openConsole(page);
  const card = await runCommand(page, 'kubectl version');
  await expect(card).toContainText('exit 0', { timeout: 60_000 });

  await page.getByRole('button', { name: 'Search this conversation' }).click();
  const search = page.getByRole('textbox', { name: 'Search this conversation' });
  await search.fill('Kustomize');
  await expect(page.locator('.console-search-count')).not.toHaveText('0 / 0');
  await page.getByRole('button', { name: 'Close search' }).click();
  await expect(search).toHaveCount(0);
});

test('live console: hiding the conversation list survives a reload', async ({ page }) => {
  test.setTimeout(120_000);
  await openConsole(page);
  await page.getByRole('button', { name: /hide conversation list/i }).click();
  await expect(page.getByRole('complementary', { name: /conversations/i })).toHaveCount(0);
  await page.reload();
  await expect(page.getByRole('complementary', { name: /conversations/i })).toHaveCount(0);
  // Leave the browser-wide preference the way a user would expect to find it.
  await page.getByRole('button', { name: /show conversation list/i }).click();
});

// ---- mutations confirm before anything runs (D1, D2, D14) ----

const harmlessMutation = 'kubectl delete pod k8s-access-live-test-does-not-exist -n default';

test('live console: a mutation asks for confirmation and Deny runs nothing', async ({ page }) => {
  test.setTimeout(180_000);
  await openConsole(page);
  await page.getByRole('textbox', { name: /command or question/i }).fill(harmlessMutation);
  await page.getByRole('button', { name: 'Run' }).click();

  const card = page.getByRole('alertdialog', { name: /confirm command/i });
  await expect(card).toBeVisible({ timeout: 30_000 });
  await expect(card).toContainText('k8s-access-live-test-does-not-exist');
  await card.getByRole('button', { name: 'Deny' }).click();
  await expect(card).toHaveCount(0);
  // The transcript reloads when the denial arrives, which also proves the run was stored.
  await expect(page.locator('.cmd').last()).toContainText('k8s-access-live-test-does-not-exist', {
    timeout: 60_000,
  });

  const run = await page.evaluate(async ({ basePath, needle }) => {
    const conversations = await (
      await fetch(`${basePath}/api/v1/me/assistant/conversations`)
    ).json();
    for (const conversation of conversations.conversations) {
      const detail = await (
        await fetch(`${basePath}/api/v1/me/assistant/conversations/${conversation.id}`)
      ).json();
      const hit = (detail.tool_runs ?? []).find((r: { Command: string }) => r.Command.includes(needle));
      if (hit) return hit;
    }
    return null;
  }, { basePath, needle: 'k8s-access-live-test-does-not-exist' });

  expect(run).not.toBeNull();
  expect(run.Status).toBe('denied');
  expect(run.Output).toBe('');
});

test('live console: approving a harmless mutation runs it', async ({ page }) => {
  test.setTimeout(180_000);
  await openConsole(page);
  const before = await page.locator('.cmd').count();
  await page.getByRole('textbox', { name: /command or question/i }).fill(harmlessMutation);
  await page.getByRole('button', { name: 'Run' }).click();

  await page.getByRole('alertdialog').getByRole('button', { name: 'Approve' }).click();
  await expect(page.locator('.cmd')).toHaveCount(before + 1, { timeout: 60_000 });
  const card = page.locator('.cmd').last();
  await expect(card).toContainText('k8s-access-live-test-does-not-exist', { timeout: 60_000 });
  // The command really ran: the API answered with NotFound (no such pod) or Forbidden
  // (this user cannot delete pods there). Either way it is an API-server answer, not a
  // credential failure, and nothing was deleted.
  await expect(card).toContainText(/NotFound|Forbidden/, { timeout: 60_000 });
  await expect(card).toContainText('exit 1');
  await expect(card).not.toContainText('provide credentials');
});

test('live console: exec and identity flags are rejected before running', async ({ page }) => {
  test.setTimeout(120_000);
  await openConsole(page);
  const box = page.getByRole('textbox', { name: /command or question/i });

  await box.fill('kubectl exec web-0 -- ls');
  await page.getByRole('button', { name: 'Run' }).click();
  await expect(page.getByText(/command is not allowed/i)).toBeVisible({ timeout: 30_000 });

  await box.fill('kubectl get pods --token=abc');
  await page.getByRole('button', { name: 'Run' }).click();
  await expect(page.getByText(/flag is not allowed/i)).toBeVisible({ timeout: 30_000 });

  // Rejected input never becomes a command card. Assert by text, not by count: the
  // transcript can refresh while the assertions run.
  await expect(page.locator('.cmd', { hasText: 'exec web-0' })).toHaveCount(0);
  await expect(page.locator('.cmd', { hasText: '--token=abc' })).toHaveCount(0);
});

test('live console: Ask the AI about this analyzes one run without changing its mode', async ({ page }) => {
  test.setTimeout(180_000);
  await openConsole(page);
  const chip = (await page.locator('.ai-flag').innerText()).trim();
  test.skip(chip === 'AI off', 'AI is disabled on this deployment; the offer is hidden by design');

  const card = await runCommand(page, 'kubectl version');
  await expect(card).toContainText('exit 0', { timeout: 60_000 });

  const assistantTurns = page.locator('.console-who', { hasText: 'Assistant' });
  const before = await assistantTurns.count();
  await card.getByRole('button', { name: /ask the ai about this/i }).click();
  await expect(page.locator('.console-quote')).toBeVisible();
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('What version is this cluster?');
  await page.getByRole('button', { name: 'Send' }).click();
  await expect(assistantTurns).toHaveCount(before + 1, { timeout: 120_000 });

  // D39: the excerpt enters the conversation once; the stored run stays in display mode.
  const run = await page.evaluate(async ({ basePath }) => {
    const conversations = await (
      await fetch(`${basePath}/api/v1/me/assistant/conversations`)
    ).json();
    for (const conversation of conversations.conversations) {
      const detail = await (
        await fetch(`${basePath}/api/v1/me/assistant/conversations/${conversation.id}`)
      ).json();
      const hit = (detail.tool_runs ?? []).find(
        (r: { Command: string }) => r.Command === 'kubectl version' && r.Status === 'finished',
      );
      if (hit) return hit;
    }
    return null;
  }, { basePath });
  expect(run).not.toBeNull();
  expect(run.Mode).toBe('display');
});

// ---- the admin provider page, read-only (§5) ----

test('live admin: the provider page loads and tests the connection', async ({ page }) => {
  test.setTimeout(120_000);
  await signIn(page);
  await page.goto(`${baseURL!}/#/admin/assistant`);
  await expect(page.getByRole('heading', { name: /ai provider/i })).toBeVisible({
    timeout: 30_000,
  });

  const key = page.getByLabel(/api key/i);
  // A saved key is shown as a mask in the box; no provider means an empty box.
  const shown = await key.inputValue();
  test.skip(!/\*{3}\w{4}/.test(shown), 'no provider is saved on this deployment');

  await page.getByRole('button', { name: /test connection/i }).click();
  await expect(page.getByText(/connection works/i)).toBeVisible({ timeout: 60_000 });
});
