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

const aiOn = {
  enabled: true,
  configured: true,
  console_available: true,
  ai_enabled: true,
};

const conversation = {
  id: 'conv-skill',
  cluster_id: 'c1',
  cluster_name: 'prod',
  title: 'Checkout question',
  created_at: '2026-12-19T09:00:00Z',
  last_activity_at: '2026-12-19T10:00:00Z',
};

const storedMessages = [
  {
    ID: 'm1',
    Role: 'user',
    Seq: 1,
    CreatedAt: '2026-12-19T10:00:00Z',
    Content: [{ type: 'text', text: 'why is checkout failing?', skill: 'checkout' }],
  },
  {
    ID: 'm2',
    Role: 'assistant',
    Seq: 2,
    CreatedAt: '2026-12-19T10:00:01Z',
    Content: [
      {
        Type: 'tool_call',
        ToolCallID: 'tc1',
        ToolName: 'load_skill',
        Input: { name: 'checkout', file: '' },
      },
    ],
  },
  {
    ID: 'm3',
    Role: 'user',
    Seq: 3,
    CreatedAt: '2026-12-19T10:00:02Z',
    Content: [{ Type: 'tool_result', ToolCallID: 'tc1', Text: '# Checkout body', IsError: false }],
  },
  {
    ID: 'm4',
    Role: 'assistant',
    Seq: 4,
    CreatedAt: '2026-12-19T10:00:03Z',
    Content: [{ Type: 'text', Text: 'Try the checkout skill.' }],
  },
];

function sse(events: unknown[]): string {
  return events.map((event) => `data: ${JSON.stringify(event)}\n\n`).join('');
}

async function shell(page: Page, skills: unknown) {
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
  await page.route('**/k8s-access/api/v1/me/assistant/status**', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(aiOn) }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/clusters**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [{ id: 'c1', name: 'prod', description: 'Production', logs_available: false }],
      }),
    }),
  );
  // Registered after the generic clusters route, so it matches this path first.
  await page.route('**/k8s-access/api/v1/me/assistant/clusters/c1/skills', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(skills),
    }),
  );
  await page.route('**/k8s-access/api/v1/me/assistant/conversations/*/predict**', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ prediction: '' }),
    }),
  );
}

test('the slash picker pins a skill, sends it, and the transcript shows skill lines', async ({
  page,
}) => {
  await shell(page, {
    enabled: true,
    skills: [
      { name: 'checkout', description: 'Troubleshoot checkout.' },
      { name: 'database', description: 'Postgres checks.' },
    ],
  });
  let sent = false;
  const bodies: Record<string, unknown>[] = [];
  await page.route(/\/api\/v1\/me\/assistant\/conversations(\?.*)?$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [conversation] }),
    }),
  );
  await page.route(/\/api\/v1\/me\/assistant\/conversations\/conv-skill$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        conversation,
        messages: sent ? storedMessages : [],
        tool_runs: [],
        log_searches: [],
      }),
    }),
  );
  await page.route(/\/api\/v1\/me\/assistant\/conversations\/conv-skill\/messages$/, (route) => {
    bodies.push(JSON.parse(route.request().postData() || '{}'));
    sent = true;
    return route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      body: sse([
        { type: 'text_delta', text: 'Try the checkout skill.' },
        { type: 'skill_loaded', tool_call_id: 'tc1', skill: 'checkout' },
        { type: 'run_finished' },
      ]),
    });
  });

  await page.goto('/#/cluster/c1/console?conversation=conv-skill');
  const textbox = page.getByRole('textbox', { name: /command or question/i });
  await expect(textbox).toBeVisible();

  const chip = page.locator('.console-skills-chip');
  await expect(chip).toBeVisible();
  await expect(chip).toContainText('Skills');
  await expect(chip).toContainText('2');
  await chip.hover();
  await expect(page.getByText('Troubleshoot checkout.')).toBeVisible();

  await textbox.fill('/');
  const menu = page.getByRole('listbox');
  await expect(menu).toBeVisible();
  await expect(menu.getByRole('option')).toHaveCount(2);
  await menu.getByRole('option', { name: /checkout/ }).click();
  await expect(page.locator('.composer-pinned-tag')).toBeVisible();
  await expect(page.locator('.composer-pinned-tag')).toContainText('checkout');
  await expect(textbox).toHaveValue('');

  await textbox.fill('why is checkout failing?');
  await page.getByRole('button', { name: 'Send' }).click();

  await expect.poll(() => bodies.length).toBeGreaterThan(0);
  expect(bodies[0].skill).toBe('checkout');
  expect(bodies[0].content).toBe('why is checkout failing?');

  const skillLine = page.locator('.console-skill-line');
  await expect(skillLine).toContainText('Skill loaded: checkout');
  const userChip = page.locator('.console-user-skill');
  // The chip shows the name only; the tooltip says "Used skill: checkout".
  await expect(userChip).toContainText('checkout');
  await expect(userChip).not.toContainText('Skill:');
  await expect(userChip).toHaveAttribute('aria-label', 'Used skill: checkout');
  // After the stream reloads the stored transcript, the user chip and one skill line remain.
  await expect(skillLine).toHaveCount(1);
  await expect(userChip).toHaveCount(1);
});

test('a user without skills sees no chip and no menu', async ({ page }) => {
  await shell(page, { enabled: false, skills: [] });
  await page.route(/\/api\/v1\/me\/assistant\/conversations(\?.*)?$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversations: [conversation] }),
    }),
  );
  await page.route(/\/api\/v1\/me\/assistant\/conversations\/conv-skill$/, (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ conversation, messages: [], tool_runs: [], log_searches: [] }),
    }),
  );

  await page.goto('/#/cluster/c1/console?conversation=conv-skill');
  const textbox = page.getByRole('textbox', { name: /command or question/i });
  await expect(textbox).toBeVisible();
  await expect(page.locator('.console-skills-chip')).toHaveCount(0);
  await textbox.fill('/');
  await expect(page.getByRole('listbox')).toHaveCount(0);
});
