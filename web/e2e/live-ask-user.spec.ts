import { expect, test, type Page } from '@playwright/test';

// Live smoke test for the ask_user tool on a ci deployment:
// - a temporary skill tells the model to call ask_user with a question and options
// - the question card shows the question and options, and the Answer button works
// - the answer is posted to the questions/{toolCallID}/answer endpoint
// - the run continues and the stored conversation carries the question and the answer
// - the mutation confirmation card shows the "changes the cluster" reason
// It creates a temporary skill and conversation and removes both in the finally block.

const baseURL = process.env.E2E_BASE_URL;
const email = process.env.E2E_EMAIL;
const password = process.env.E2E_PASSWORD;

test.skip(
  !baseURL || !email || !password,
  'set E2E_BASE_URL, E2E_EMAIL and E2E_PASSWORD to run the live ask_user smoke test',
);

const basePath = new URL(baseURL ?? 'http://127.0.0.1').pathname.replace(/\/$/, '');
const skillName = `ask-user-smoke-${Date.now().toString(36)}`;
const questionText = 'Which pod should I describe?';
const answerCode = 'ANSWER_OK_4207';
const skillMarkdown = `---
name: ${skillName}
description: Live smoke skill that asks the user one question before answering.
---

# Live smoke

Call the ask_user tool with the question "${questionText}" and the options "web-0" and "web-1".
After the user answers, reply with the single word ${answerCode}, then the answer text.`;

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

test('live ask_user: the question card shows, the answer is posted, and the run continues', async ({
  page,
}) => {
  test.setTimeout(300_000);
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

    // Pin the skill so the model follows its instruction to call ask_user.
    await box.fill('/');
    const menu = page.getByRole('listbox');
    await expect(menu).toBeVisible();
    await menu.getByRole('option', { name: new RegExp(skillName) }).click();
    await expect(page.locator('.composer-pinned-tag')).toContainText(skillName);

    const answerRequest = page.waitForRequest(
      (request) =>
        request.method() === 'POST' &&
        request.url().includes(`/conversations/${conversationId}/questions/`) &&
        request.url().endsWith('/answer'),
    );

    await box.fill('Ask me the question, then answer.');
    await page.getByRole('button', { name: 'Send' }).click();

    const card = page.locator('.console-question');
    await expect(card).toBeVisible({ timeout: 90_000 });
    await expect(card).toContainText(questionText);
    await expect(card.getByRole('radio', { name: 'web-0' })).toBeVisible();
    await expect(card.getByRole('radio', { name: 'web-1' })).toBeVisible();
    // The live transcript shows the pending question.
    await expect(page.locator('.console-ask-line')).toContainText(questionText);

    await card.getByRole('radio', { name: 'web-1' }).check();
    await card.getByRole('button', { name: 'Answer' }).click();
    const answered = await answerRequest;
    expect(JSON.parse(answered.postData() || '{}')).toEqual({ answer: 'web-1' });
    await expect(card).toHaveCount(0, { timeout: 30_000 });

    // The run continues after the answer: wait for it to finish, then check the stored
    // conversation carries the question and the answer and the assistant's reply.
    const stop = page.getByRole('button', { name: /^stop$/i });
    await expect(stop).toBeVisible({ timeout: 30_000 });
    await expect(stop).toHaveCount(0, { timeout: 180_000 });
    await expect.poll(
      async () => {
        const detail = await page.evaluate(
          async ({ basePath, conversationId }) => {
            const response = await fetch(
              `${basePath}/api/v1/me/assistant/conversations/${conversationId}`,
            );
            return response.ok ? JSON.stringify(await response.json()) : '';
          },
          { basePath, conversationId },
        );
        return detail.includes('user answered: web-1');
      },
      { timeout: 30_000 },
    ).toBe(true);

    const stored = await page.evaluate(
      async ({ basePath, conversationId, questionText, answerCode }) => {
        const response = await fetch(
          `${basePath}/api/v1/me/assistant/conversations/${conversationId}`,
        );
        const detail = await response.json();
        const text = JSON.stringify(detail);
        return {
          hasAskCall: text.includes('ask_user'),
          hasQuestion: text.includes(questionText),
          hasAnswer: text.includes('user answered: web-1'),
          hasReply: text.includes(answerCode),
        };
      },
      { basePath, conversationId, questionText, answerCode },
    );
    expect(stored.hasAskCall).toBe(true);
    expect(stored.hasQuestion).toBe(true);
    expect(stored.hasAnswer).toBe(true);
    expect(stored.hasReply).toBe(true);

    // After a reload the transcript shows the question and the chosen answer.
    await page.reload();
    await expect(page.locator('.console-ask-line')).toContainText(questionText, {
      timeout: 30_000,
    });
    await expect(page.locator('.console-ask-line')).toContainText('You answered: web-1');
  } finally {
    if (conversationId) await deleteConversation(page, conversationId);
    if (skillId) await deleteSkill(page, skillId);
  }
});

test('live ask_user: an unknown mutating verb shows the cluster-change reason', async ({ page }) => {
  test.setTimeout(120_000);
  await signIn(page);

  let conversationId = '';
  let clusterId = '';
  try {
    await page.goto(`${baseURL}/#/console`);
    await expect(page.locator('.console-nav-cluster').first()).toBeVisible({ timeout: 30_000 });
    await expect(page.getByRole('textbox', { name: /command or question/i })).toBeVisible();
    await expect
      .poll(() => {
        const match = new URL(page.url()).hash.match(/^#\/cluster\/([^/?]+)/);
        return match ? decodeURIComponent(match[1]) : '';
      }, { timeout: 30_000 })
      .not.toBe('');
    const match = new URL(page.url()).hash.match(/^#\/cluster\/([^/?]+)/);
    clusterId = match ? decodeURIComponent(match[1]) : '';
    conversationId = await createConversation(page, clusterId);
    expect(conversationId).toBeTruthy();
    await page.goto(
      `${baseURL}/#/cluster/${encodeURIComponent(clusterId)}/console?conversation=${encodeURIComponent(conversationId)}`,
    );
    const box = page.getByRole('textbox', { name: /command or question/i });
    await expect(box).toBeVisible({ timeout: 30_000 });

    // A typed mutation on a deployment that does not exist: the card asks, shows the
    // known-mutation reason, and Cancel runs nothing.
    await box.fill('kubectl scale deployment k8s-access-live-test-does-not-exist --replicas=0');
    await page.getByRole('button', { name: 'Run' }).click();
    const card = page.getByRole('alertdialog', { name: /confirm command/i });
    await expect(card).toBeVisible({ timeout: 30_000 });
    await expect(card).toContainText('changes the cluster');
    await expect(card).not.toContainText('unknown verb');
    await card.getByRole('button', { name: 'Cancel' }).click();
    await expect(card).toHaveCount(0);
  } finally {
    if (conversationId) await deleteConversation(page, conversationId);
  }
});
