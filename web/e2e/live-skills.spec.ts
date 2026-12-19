import { expect, test, type Page } from '@playwright/test';

const baseURL = process.env.E2E_BASE_URL;
const email = process.env.E2E_EMAIL;
const password = process.env.E2E_PASSWORD;

test.skip(
  !baseURL || !email || !password,
  'set E2E_BASE_URL, E2E_EMAIL and E2E_PASSWORD to run the live skills smoke test',
);

const basePath = new URL(baseURL ?? 'http://127.0.0.1').pathname.replace(/\/$/, '');
const skillName = `live-smoke-${Date.now().toString(36)}`;
const skillCode = 'SKILL_OK_7319';
const skillMarkdown = `---
name: ${skillName}
description: Live smoke skill for the assistant skills feature.
---

# Live smoke

When this skill is used, reply with the single word ${skillCode}.`;

async function signIn(page: Page) {
  await page.goto(baseURL!);
  if (page.url().startsWith(baseURL!)) {
    await page.getByLabel('Email').fill(email!);
    await page.getByLabel('Password').fill(password!);
  } else {
    await page.locator('input#username').fill(email!);
    await page.locator('input#password').fill(password!);
  }
  await page.getByRole('button', { name: /^sign in$/i }).click();
  await expect(page.locator('.app-sider')).toBeVisible({ timeout: 60_000 });
}

async function csrfHeaders(page: Page): Promise<Record<string, string>> {
  return page.evaluate(() => {
    const raw =
      document.cookie
        .split('; ')
        .find((value) => value.startsWith('k8s_access_csrf='))
        ?.slice('k8s_access_csrf='.length) ?? '';
    return { 'X-CSRF-Token': decodeURIComponent(raw) };
  });
}

async function uploadSkill(page: Page) {
  const headers = await csrfHeaders(page);
  return page.evaluate(
    async ({ basePath, markdown, headers }) => {
      const form = new FormData();
      form.append('content', markdown);
      const response = await fetch(`${basePath}/api/v1/admin/skills`, {
        method: 'POST',
        credentials: 'same-origin',
        headers,
        body: form,
      });
      return { status: response.status, body: await response.text() };
    },
    { basePath, markdown: skillMarkdown, headers },
  );
}

async function putSkillSettings(page: Page, skillId: string, enabled: boolean, global: boolean) {
  const headers = { ...(await csrfHeaders(page)), 'Content-Type': 'application/json' };
  return page.evaluate(
    async ({ basePath, skillId, enabled, global, headers }) => {
      const response = await fetch(`${basePath}/api/v1/admin/skills/${skillId}/settings`, {
        method: 'PUT',
        credentials: 'same-origin',
        headers,
        body: JSON.stringify({ enabled, global }),
      });
      return { status: response.status, body: await response.text() };
    },
    { basePath, skillId, enabled, global, headers },
  );
}

async function deleteSkill(page: Page, skillId: string) {
  const headers = await csrfHeaders(page);
  await page.evaluate(
    async ({ basePath, skillId, headers }) => {
      await fetch(`${basePath}/api/v1/admin/skills/${skillId}`, {
        method: 'DELETE',
        credentials: 'same-origin',
        headers,
      });
    },
    { basePath, skillId, headers },
  );
}

async function createConversation(page: Page, cluster: string) {
  const headers = { ...(await csrfHeaders(page)), 'Content-Type': 'application/json' };
  return page.evaluate(
    async ({ basePath, cluster, headers }) => {
      const response = await fetch(`${basePath}/api/v1/me/assistant/conversations`, {
        method: 'POST',
        credentials: 'same-origin',
        headers,
        body: JSON.stringify({ cluster_id: cluster }),
      });
      if (!response.ok) return '';
      const body = await response.json();
      return body.conversation?.id ?? '';
    },
    { basePath, cluster, headers },
  );
}

async function deleteConversation(page: Page, conversationId: string) {
  const headers = await csrfHeaders(page);
  await page.evaluate(
    async ({ basePath, conversationId, headers }) => {
      await fetch(`${basePath}/api/v1/me/assistant/conversations/${conversationId}`, {
        method: 'DELETE',
        credentials: 'same-origin',
        headers,
      });
    },
    { basePath, conversationId, headers },
  );
}

test('live skills: upload a skill, pin it in the console, and the model answers with it', async ({
  page,
}) => {
  test.setTimeout(240_000);
  await signIn(page);

  let skillId = '';
  let conversationId = '';
  let clusterId = '';
  try {
    const uploaded = await uploadSkill(page);
    expect(uploaded.status, uploaded.body).toBe(201);
    const created = JSON.parse(uploaded.body) as { skill: { id: string; name: string } };
    skillId = created.skill.id;
    expect(created.skill.name).toBe(skillName);

    const settings = await putSkillSettings(page, skillId, true, true);
    expect(settings.status, settings.body).toBe(200);

    const skillRow = page.locator('.skill-link', { hasText: skillName });
    await page.goto(`${baseURL}/#/settings/skills`);
    await expect(page.getByRole('heading', { name: 'Skills' })).toBeVisible({ timeout: 30_000 });
    await expect(skillRow).toBeVisible({ timeout: 30_000 });

    const clusters = await page.evaluate(async (basePath) => {
      const response = await fetch(`${basePath}/api/v1/me/assistant/clusters`, {
        credentials: 'same-origin',
      });
      const body = await response.json();
      return body.clusters ?? [];
    }, basePath);
    expect(clusters.length).toBeGreaterThan(0);
    clusterId = clusters[0].id;
    conversationId = await createConversation(page, clusterId);
    expect(conversationId).toBeTruthy();

    await page.goto(
      `${baseURL}/#/cluster/${encodeURIComponent(clusterId)}/console?conversation=${encodeURIComponent(conversationId)}`,
    );
    const box = page.getByRole('textbox', { name: /command or question/i });
    await expect(box).toBeVisible({ timeout: 30_000 });

    const chip = page.locator('.console-skills-chip');
    await expect(chip).toBeVisible({ timeout: 30_000 });
    await expect(chip).toContainText('Skills');

    await box.fill('/');
    const menu = page.getByRole('listbox');
    await expect(menu).toBeVisible();
    await menu.getByRole('option', { name: new RegExp(skillName) }).click();
    await expect(page.locator('.composer-pinned-tag')).toContainText(skillName);

    await box.fill('Use the skill and answer as instructed.');
    await page.getByRole('button', { name: 'Send' }).click();
    await expect(page.locator('.console-user-skill')).toContainText(`Skill: ${skillName}`, {
      timeout: 30_000,
    });
    const stop = page.getByRole('button', { name: /^stop$/i });
    await expect(stop).toBeVisible({ timeout: 30_000 });
    await expect(stop).toHaveCount(0, { timeout: 150_000 });
    await expect(page.locator('.console-answer').last()).toContainText(skillCode, {
      timeout: 30_000,
    });
  } finally {
    if (conversationId) await deleteConversation(page, conversationId);
    if (skillId) await deleteSkill(page, skillId);
  }
});
