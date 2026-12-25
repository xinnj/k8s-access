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
  // The portal opens the first cluster's workspace, or My kubeconfigs when the account has
  // no clusters; the shell is the common landing surface.
  await expect(page.locator('.app-sider')).toBeVisible({
    // The first visit of a run can be slow (cold ingress, cold provider session).
    timeout: 60_000,
  });
}

/** The cluster id in a `#/cluster/<id>/...` hash, or '' for another route. */
function clusterFromHash(hash: string): string {
  const match = hash.match(/^#\/cluster\/([^/?]+)/);
  return match ? decodeURIComponent(match[1]) : '';
}

/**
 * One conversation per suite run, created on first use and removed by the last test.
 * A conversation per test would trip the retention cap (newest 20 per user per cluster)
 * once per test, pruning the account's real conversations; reusing the newest one would
 * let manual use of the account lock it ("the console is still working").
 */
let suiteConversation = { cluster: '', id: '' };

/** Signs in and opens the console on this suite run's conversation. */
async function openConsole(page: Page) {
  await signIn(page);
  // Bare console redirects to the first accessible cluster's Console tab.
  await page.goto(`${baseURL!}/#/console`);
  await expect(page.locator('.console-nav-cluster').first()).toBeVisible({ timeout: 30_000 });
  await expect(page.getByRole('textbox', { name: /command or question/i })).toBeVisible();
  await expect
    .poll(() => clusterFromHash(new URL(page.url()).hash), { timeout: 30_000 })
    .not.toBe('');
  const cluster = clusterFromHash(new URL(page.url()).hash);
  // Create the suite conversation directly: clicking "New conversation" here races the
  // page's initial load, and the suite shares one admin account with anyone else using
  // the deployment: a follow stream, or a mutation waiting for an approval nobody clicks,
  // locks the newest conversation ("the console is still working") for as long as it runs.
  if (!suiteConversation.id) {
    const created = await page.evaluate(async ({ basePath, cluster }) => {
      const csrf =
        document.cookie
          .split('; ')
          .find((value) => value.startsWith('k8s_access_csrf='))
          ?.slice('k8s_access_csrf='.length) ?? '';
      const response = await fetch(`${basePath}/api/v1/me/assistant/conversations`, {
        method: 'POST',
        credentials: 'same-origin',
        headers: { 'Content-Type': 'application/json', 'X-CSRF-Token': csrf },
        body: JSON.stringify({ cluster_id: cluster }),
      });
      if (!response.ok) return { cluster, id: '', error: `status ${response.status}` };
      const body = await response.json();
      return { cluster, id: body.conversation?.id ?? '' };
    }, { basePath, cluster });
    expect(created.id, `could not create a conversation: ${JSON.stringify(created)}`).toBeTruthy();
    suiteConversation = { cluster: created.cluster, id: created.id };
  }
  await page.goto(
    `${baseURL!}/#/cluster/${encodeURIComponent(suiteConversation.cluster)}/console?conversation=${encodeURIComponent(suiteConversation.id)}`,
  );
  await expect(page.getByRole('textbox', { name: /command or question/i })).toBeVisible();
  await page.waitForLoadState('networkidle');
}

/** Runs one command and returns the card once the run finished. */
async function runCommand(page: Page, command: string) {
  const before = await page.locator('div.cmd').count();
  await page.getByRole('textbox', { name: /command or question/i }).fill(command);
  await page.getByRole('button', { name: 'Run' }).click();
  await expect(page.locator('div.cmd')).toHaveCount(before + 1, { timeout: 60_000 });
  const card = page.locator('div.cmd').last();
  // Wait for the exit badge. Ending the test first would close the stream mid-run and
  // leave a stopped card in the conversation the rest of the suite shares.
  await expect(card).toContainText(/exit \d+/, { timeout: 60_000 });
  return card;
}

test('live portal: sign-in reaches the workspace', async ({ page }) => {
  await signIn(page);
});

test('live workspace: tabs, cluster status and My kubeconfigs', async ({ page }) => {
  test.setTimeout(120_000);
  await page.setViewportSize({ width: 1920, height: 1080 });
  await signIn(page);
  await page.goto(`${baseURL!}/#/`);

  // The home route opens a cluster: Access always exists; Manage exists only when
  // this deployment has it enabled and the sidecar is healthy.
  const manageStatusResponse = await page.request.get(
    `${baseURL!.replace(/\/+$/, '')}/api/v1/me/manage/status`
  );
  const manageStatus = manageStatusResponse.ok()
    ? await manageStatusResponse.json()
    : { enabled: false, available: false };
  const access = page.getByRole('tab', { name: 'Access' });
  await expect(access).toBeVisible({ timeout: 30_000 });
  if (manageStatus.enabled && manageStatus.available) {
    await expect(page.getByRole('tab', { name: 'Manage' })).toBeVisible();
  } else {
    await expect(page.getByRole('tab', { name: 'Manage' })).toHaveCount(0);
  }

  await access.click();
  await expect(page.locator('.cluster-status')).toBeVisible();
  await expect(page.locator('.cluster-status')).toContainText('Cluster status');
  await expect(page.locator('.cluster-status')).toContainText(/Connected|Pending|Degraded/);
  const panelWidth = await page
    .locator('.access-panel')
    .evaluate((element) => element.getBoundingClientRect().width);
  expect(panelWidth).toBeLessThanOrEqual(1200);

  // The avatar menu, not the sidebar, owns kubeconfig cleanup.
  await page.getByRole('button', { name: 'Open profile' }).click();
  await page.getByRole('link', { name: 'My kubeconfigs' }).click();
  await expect(page.getByRole('heading', { name: 'My kubeconfigs' })).toBeVisible();
  // This account has one active cluster and no cleanup items; the page must say so
  // instead of showing a header over an empty body.
  await expect(page.getByText('Nothing to clean up')).toBeVisible();
  const cleanupWidth = await page
    .locator('.my-kubeconfigs-page')
    .evaluate((element) => element.getBoundingClientRect().width);
  expect(cleanupWidth).toBeLessThanOrEqual(1200);
});

test('live sidebar: the rail footer fits and Settings submenus open', async ({ page }) => {
  test.setTimeout(120_000);
  await signIn(page);

  const sider = page.locator('.app-sider');
  await page.getByRole('button', { name: 'Collapse sidebar' }).click();
  await expect
    .poll(async () => Math.round((await sider.boundingBox())?.width ?? 0))
    .toBe(64);

  await expect(page.locator('.sider-user-text')).toBeHidden();
  const signOut = page.getByRole('button', { name: 'Sign out' });
  await expect(signOut).toBeVisible();
  const siderBox = await sider.boundingBox();
  const signOutBox = await signOut.boundingBox();
  expect(signOutBox!.x).toBeGreaterThanOrEqual(siderBox!.x - 1);
  expect(signOutBox!.x + signOutBox!.width).toBeLessThanOrEqual(
    siderBox!.x + siderBox!.width + 1,
  );

  const settings = sider.getByRole('menuitem', { name: /Settings/i });
  await settings.hover();
  await expect(page.getByRole('menuitem', { name: 'AI provider' })).toBeVisible();
  await expect(page.getByRole('menuitem', { name: 'Retention' })).toBeVisible();
});

test('live sidebar: the language lives in the profile popover', async ({ page }) => {
  test.setTimeout(120_000);
  await signIn(page);

  // The footer carries no globe button any more.
  await expect(page.locator('.sider-footer .sider-language')).toHaveCount(0);

  await page.getByRole('button', { name: 'Open profile' }).click();
  const profile = page.locator('.profile-popover');
  await expect(profile).toBeVisible();
  await expect(profile.getByText('Language')).toBeVisible();
  await profile.getByText('简体中文').click();
  await expect(page.locator('html')).toHaveAttribute('lang', 'zh-CN');

  // The popover stays open while switching, so the English option is still there.
  await expect(profile).toBeVisible();
  await profile.getByText('English').click();
  await expect(page.locator('html')).toHaveAttribute('lang', 'en');
});

test('live console: the workspace names the cluster and the AI state', async ({ page }) => {
  await openConsole(page);
  await expect(page.locator('.cluster-strip')).toContainText('Ready');
  await expect(page.locator('.console-mode')).toHaveText(/Ask the AI|AI off/);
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
  const mode = (await page.locator('.console-mode').innerText()).trim();
  test.skip(mode === 'Ask the AI', 'AI is enabled on this deployment; the off state is not exercised');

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
  const mode = (await page.locator('.console-mode').innerText()).trim();
  test.skip(mode === 'AI off — commands only', 'AI is disabled on this deployment; chat is refused by design');

  const assistantTurns = page.locator('.console-who', { hasText: 'Assistant' });
  const before = await assistantTurns.count();
  await page.getByRole('textbox', { name: /command or question/i }).fill('Reply with the single word: pong');
  await page.getByRole('button', { name: 'Send' }).click();

  // Wait for the turn to finish before the test ends. An assistant bubble appears as soon
  // as a step sentence does; ending then would cancel a running model command and leave
  // an interrupted card in the conversation the rest of the suite shares.
  const stop = page.getByRole('button', { name: /^stop$/i });
  await expect(stop).toBeVisible({ timeout: 30_000 });
  await expect(stop).toHaveCount(0, { timeout: 150_000 });
  // The answer is stored when the stream closes and then loaded into the transcript.
  await expect.poll(() => assistantTurns.count(), { timeout: 30_000 }).toBeGreaterThan(before);
  await expect(page.locator('.console-answer').last()).not.toBeEmpty();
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

test('live console: a namespace flag before the verb stays read-only', async ({ page }) => {
  test.setTimeout(120_000);
  await openConsole(page);
  // kubectl accepts global flags before the verb. The console must find `get`, not `-n`;
  // misreading it asks for approval and the command card never appears.
  const card = await runCommand(page, 'kubectl -n default get pods');
  await expect(card).toContainText('read-only');
  await expect(page.getByRole('alertdialog')).toHaveCount(0);
});

test('live console: a new conversation can be created and deleted', async ({ page }) => {
  test.setTimeout(120_000);
  await openConsole(page);
  const currentConversation = () =>
    new URLSearchParams(new URL(page.url()).hash.split('?')[1] ?? '').get('conversation') ?? '';
  const before = currentConversation();
  await page.getByRole('button', { name: /new conversation/i }).click();
  // The old id is already in the URL, so wait for the click's navigation to land.
  await expect.poll(currentConversation, { timeout: 30_000 }).not.toBe(before);

  const deleted = page.waitForRequest(
    (request) => request.method() === 'DELETE' && request.url().includes('/assistant/conversations/'),
  );
  // Delete the conversation the URL names, not whichever row carries .selected: the list
  // reloads asynchronously after New conversation, so .selected can still name the
  // previous one. The actions button is pointer-events: none until the row is hovered
  // and the list re-renders under the pointer, so its click is dispatched.
  const shown = currentConversation();
  expect(shown).not.toBe('');
  const row = page.locator(`.console-convo-row[data-conversation-id="${shown}"]`);
  await expect(row).toHaveClass(/selected/, { timeout: 30_000 });
  await row.hover();
  await row.getByRole('button', { name: /conversation actions/i }).dispatchEvent('click');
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

  await page.getByRole('button', { name: 'Search in conversation' }).click();
  const search = page.getByRole('textbox', { name: 'Search this conversation' });
  await search.fill('Kustomize');
  await expect(page.locator('.console-search-count')).not.toHaveText('0 / 0');
  await page.getByRole('button', { name: 'Close search' }).click();
  await expect(search).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Search in conversation' })).toBeVisible();
});

test('live console: a follow streams live output and Stop marks it stopped', async ({ page }) => {
  test.setTimeout(180_000);
  await openConsole(page);
  // A watch over an empty namespace prints nothing, so watch the deployment's own
  // namespace: its pod list streams as soon as the watch starts.
  const command = 'kubectl -n my get pods -w';
  const cardsBefore = await page.locator('div.cmd').count();
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill(command);
  await page.getByRole('button', { name: 'Run' }).click();

  // The live card exists before the stored row, and grows from the streamed chunks.
  await expect(page.locator('div.cmd')).toHaveCount(cardsBefore + 1, { timeout: 30_000 });
  const live = page.locator('div.cmd').last();
  await expect(live).toContainText(command);
  await expect(live).toContainText('running');
  // The list header proves chunks were appended before the run finished.
  await expect(live).toContainText('NAME', { timeout: 30_000 });

  await page.getByRole('button', { name: /^stop$/i }).click();
  // The stored row takes over: an interrupted run renders as stopped, with its output.
  // A fresh suite conversation holds no other interrupted run.
  const stopped = page.locator('div.cmd.cmd-stopped');
  await expect(stopped).toHaveCount(1, { timeout: 60_000 });
  await expect(stopped).toContainText(command);
  await expect(page.getByRole('button', { name: /^stop$/i })).toHaveCount(0);

  const run = await page.evaluate(
    async ({ basePath, needle }) => {
      const conversations = await (
        await fetch(`${basePath}/api/v1/me/assistant/conversations`)
      ).json();
      for (const conversation of conversations.conversations) {
        const detail = await (
          await fetch(`${basePath}/api/v1/me/assistant/conversations/${conversation.id}`)
        ).json();
        const hit = (detail.tool_runs ?? []).find(
          (r: { Command: string }) => r.Command === needle,
        );
        if (hit) return hit;
      }
      return null;
    },
    { basePath, needle: command },
  );
  expect(run).not.toBeNull();
  expect(run.Status).toBe('interrupted');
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

test('live console: a mutation asks for confirmation and Cancel runs nothing', async ({ page }) => {
  test.setTimeout(180_000);
  await openConsole(page);
  const hashQuery = new URL(page.url()).hash.split('?')[1] ?? '';
  const conversationId = new URLSearchParams(hashQuery).get('conversation') ?? '';
  expect(conversationId).not.toBe('');
  // The conversation is shared with the other tests, so compare counts, not zeros.
  const cardsBefore = await page.locator('div.cmd').count();
  const bubbles = page.locator('.console-thread').getByText(harmlessMutation);
  const bubblesBefore = await bubbles.count();

  // The client reloads twice after Cancel: once on the denial event and once when the
  // stream closes, after the server has deleted the command's message. Counting both
  // proves the transcript below shows the final server state.
  let detailReloads = 0;
  page.on('response', (response) => {
    if (
      response.request().method() === 'GET' &&
      response.url().includes(`/assistant/conversations/${conversationId}`)
    ) {
      detailReloads += 1;
    }
  });

  await page.getByRole('textbox', { name: /command or question/i }).fill(harmlessMutation);
  await page.getByRole('button', { name: 'Run' }).click();

  const card = page.getByRole('alertdialog', { name: /confirm command/i });
  await expect(card).toBeVisible({ timeout: 30_000 });
  await expect(card).toContainText('k8s-access-live-test-does-not-exist');
  await card.getByRole('button', { name: 'Cancel' }).click();
  await expect(card).toHaveCount(0);
  // The canceled command goes back into the composer so the user can refine it.
  await expect(page.getByRole('textbox', { name: /command or question/i })).toHaveValue(
    harmlessMutation,
  );
  await expect.poll(() => detailReloads, { timeout: 30_000 }).toBeGreaterThanOrEqual(2);
  // Nothing ran and nothing stays: no command card, no "you typed this" line.
  await expect(page.locator('div.cmd')).toHaveCount(cardsBefore);
  await expect(bubbles).toHaveCount(bubblesBefore);

  const found = await page.evaluate(
    async ({ basePath, conversation, needle }) => {
      const detail = await (
        await fetch(`${basePath}/api/v1/me/assistant/conversations/${conversation}`)
      ).json();
      const run = (detail.tool_runs ?? []).find((r: { Command: string }) =>
        r.Command.includes(needle),
      );
      const messageHasCommand = (detail.messages ?? []).some(
        (message: { Content: unknown }) =>
          JSON.stringify(message.Content ?? '').includes(needle),
      );
      return { run: run ?? null, messageHasCommand };
    },
    { basePath, conversation: conversationId, needle: 'k8s-access-live-test-does-not-exist' },
  );

  expect(found.run).not.toBeNull();
  expect(found.run.Status).toBe('denied');
  expect(found.run.Output).toBe('');
  // The server deleted the line it wrote for the canceled command.
  expect(found.messageHasCommand).toBe(false);
});

test('live console: approving a harmless mutation runs it', async ({ page }) => {
  test.setTimeout(180_000);
  await openConsole(page);
  const before = await page.locator('div.cmd').count();
  await page.getByRole('textbox', { name: /command or question/i }).fill(harmlessMutation);
  await page.getByRole('button', { name: 'Run' }).click();

  await page.getByRole('alertdialog').getByRole('button', { name: 'Approve' }).click();
  await expect(page.locator('div.cmd')).toHaveCount(before + 1, { timeout: 60_000 });
  const card = page.locator('div.cmd').last();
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
  await expect(page.locator('div.cmd', { hasText: 'exec web-0' })).toHaveCount(0);
  await expect(page.locator('div.cmd', { hasText: '--token=abc' })).toHaveCount(0);
});

test('live console: Ask the AI about this analyzes one run without changing its mode', async ({ page }) => {
  test.setTimeout(180_000);
  await openConsole(page);
  const mode = (await page.locator('.console-mode').innerText()).trim();
  test.skip(mode === 'AI off — commands only', 'AI is disabled on this deployment; the offer is hidden by design');

  const card = await runCommand(page, 'kubectl version');
  await expect(card).toContainText('exit 0', { timeout: 60_000 });

  const assistantTurns = page.locator('.console-who', { hasText: 'Assistant' });
  const before = await assistantTurns.count();
  await card.getByRole('button', { name: /ask the ai about this/i }).click();
  await expect(page.locator('.console-quote')).toBeVisible();
  const box = page.getByRole('textbox', { name: /command or question/i });
  await box.fill('What version is this cluster?');
  await page.getByRole('button', { name: 'Send' }).click();
  // Wait for the turn to finish: the model may run a command before answering. Ending the
  // test on the first step sentence would cancel that command and leave an interrupted
  // card in the suite conversation.
  const stop = page.getByRole('button', { name: /^stop$/i });
  await expect(stop).toBeVisible({ timeout: 30_000 });
  await expect(stop).toHaveCount(0, { timeout: 150_000 });
  await expect.poll(() => assistantTurns.count(), { timeout: 30_000 }).toBeGreaterThan(before);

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

// ---- suite cleanup, last: remove the conversation the tests used ----

test('live console: removes the suite conversation', async ({ page }) => {
  test.skip(suiteConversation.id === '', 'the suite never opened a conversation');
  await signIn(page);
  const token =
    (await page.context().cookies()).find((cookie) => cookie.name === 'k8s_access_csrf')
      ?.value ?? '';
  const response = await page.request.delete(
    `${baseURL!}/api/v1/me/assistant/conversations/${suiteConversation.id}`,
    { headers: { 'X-CSRF-Token': decodeURIComponent(token) } },
  );
  expect(response.status()).toBe(204);
});
