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

test('live portal: local login reaches My access', async ({ page }) => {
  await signIn(page);
});

test('live console: the title bar names the cluster and the AI state', async ({ page }) => {
  await signIn(page);
  await page.goto(`${baseURL!}/#/console`);
  // Clusters come from the user's grants; wait for the first tab rather than a fixed name.
  await expect(page.getByRole('tab').first()).toBeVisible({ timeout: 30_000 });
  const bar = page.locator('.console-titlebar');
  await expect(bar.locator('.console-tb-cluster')).not.toBeEmpty();
  await expect(bar.getByText(/AI (on|off)/)).toBeVisible();
});

test('live console: a typed command runs and appears in the transcript', async ({ page }) => {
  // Live commands cross the ingress and may take longer than the default per-test budget.
  test.setTimeout(120_000);
  await signIn(page);
  await page.goto(`${baseURL!}/#/console`);
  await expect(page.getByRole('tab').first()).toBeVisible({ timeout: 30_000 });
  // Let the conversation detail load so the "before" count is stable.
  await page.waitForLoadState('networkidle');

  // `kubectl version` needs no RBAC on namespaced objects, so it fails only when the
  // credential path itself is broken — exactly what this test is for.
  const before = await page.locator('.cmd').count();
  await page.getByRole('textbox', { name: /command or question/i }).fill('kubectl version');
  await page.getByRole('button', { name: 'Run' }).click();

  const card = page.locator('.cmd').last();
  await expect(page.locator('.cmd')).toHaveCount(before + 1, { timeout: 60_000 });
  await expect(card).toContainText('kubectl version');
  await expect(card).toContainText('exit 0', { timeout: 60_000 });
  // The gateway's 401 used to surface as this text, with nothing else to go on.
  await expect(card).not.toContainText('provide credentials');
  await expect(card).not.toContainText('You must be logged in');
});
