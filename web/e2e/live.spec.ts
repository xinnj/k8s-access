import { expect, test, type Page } from '@playwright/test';

const baseURL = process.env.E2E_BASE_URL;
const email = process.env.E2E_EMAIL;
const password = process.env.E2E_PASSWORD;

test.skip(
  !baseURL || !email || !password,
  'set E2E_BASE_URL, E2E_EMAIL and E2E_PASSWORD to run the live smoke test',
);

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
    timeout: 30_000,
  });
}

/** Signs in and opens the console, waiting for the cluster tabs and the transcript. */
async function openConsole(page: Page) {
  await signIn(page);
  await page.goto(`${baseURL!}/#/console`);
  await expect(page.getByRole('tab').first()).toBeVisible({ timeout: 30_000 });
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
  await box.fill('why is the api pod restarting?');
  await expect(page.getByText(/AI is not available on this deployment/i)).toBeVisible();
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
  await expect(card.locator('.badge.done, .badge.mut').first()).toBeVisible();
});

test('live console: a new conversation can be created and deleted', async ({ page }) => {
  test.setTimeout(120_000);
  await openConsole(page);
  await page.getByRole('button', { name: /new conversation/i }).click();
  await expect(page).toHaveURL(/conversation=/, { timeout: 30_000 });

  const deleted = page.waitForRequest(
    (request) => request.method() === 'DELETE' && request.url().includes('/assistant/conversations/'),
  );
  await page.getByRole('button', { name: /conversation actions/i }).click();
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
