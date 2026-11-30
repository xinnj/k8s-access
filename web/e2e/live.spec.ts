import { expect, test } from '@playwright/test';

const baseURL = process.env.E2E_BASE_URL;
const email = process.env.E2E_EMAIL;
const password = process.env.E2E_PASSWORD;

test.skip(
  !baseURL || !email || !password,
  'set E2E_BASE_URL, E2E_EMAIL and E2E_PASSWORD to run the live smoke test',
);

test('live portal: local login reaches My access', async ({ page }) => {
  await page.goto(baseURL!);

  if (!page.url().startsWith(baseURL!)) {
    test.skip(true, 'the portal redirected to an identity provider; live SSO is not automated');
  }

  await page.getByLabel('Email').fill(email!);
  await page.getByLabel('Password').fill(password!);
  await page.getByRole('button', { name: 'Sign in' }).click();

  await expect(page.getByRole('heading', { name: 'My access' })).toBeVisible({
    timeout: 30_000,
  });
});
