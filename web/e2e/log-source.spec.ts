import { expect, test, type Locator, type Page } from '@playwright/test';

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

const cluster = {
  id: 'cluster-1',
  name: 'prod-eu',
  description: 'Production EU',
  access_mode: 'tunnel',
  tunnel_host: 'tunnel.example.com',
  tunnel_user: 'tunnel',
  disabled: false,
  validation_state: 'Ready',
  rbac_state: 'Applied',
  rbac_message: '',
  has_tunnel_prefix: true,
  has_tunnel_password: true,
  has_tunnel_ca: false,
  has_direct_ca: false,
};

const VL_URL = 'http://vlsingle-victoria-logs.logging.svc:9428';
const ES_URL = 'http://elasticsearch.logging.svc:9200';

// The API's zero-value response for a cluster with no source still carries
// enabled: false; the modal must treat a new source as enabled regardless.
const emptySource = {
  configured: false,
  enabled: false,
  kind: '',
  access_mode: '',
  url: '',
  index_pattern: '',
  auth_type: '',
  username: '',
  has_secret: false,
  ca_pem: '',
  field_map: null,
  updated_at: '',
  log_reader_manifest: '',
};

const proxySource = {
  configured: true,
  enabled: true,
  kind: 'elasticsearch',
  access_mode: 'api_proxy',
  url: ES_URL,
  index_pattern: 'logstash-*',
  auth_type: 'none',
  username: '',
  has_secret: false,
  ca_pem: '',
  field_map: {},
  updated_at: '2026-12-04T10:00:00Z',
  log_reader_manifest:
    'apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: k8s-access:log-reader\n  namespace: logging\n---\napiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\nmetadata:\n  name: k8s-access:log-reader\n  namespace: logging\n',
};

const vlSource = {
  ...proxySource,
  kind: 'victorialogs',
  url: VL_URL,
  index_pattern: '',
  log_reader_manifest:
    'apiVersion: rbac.authorization.k8s.io/v1\nkind: Role\nmetadata:\n  name: k8s-access:log-reader\n  namespace: logging\n  labels:\n    app.kubernetes.io/managed-by: k8s-access\nrules:\n- apiGroups:\n  - ""\n  resources:\n  - services/proxy\n  resourceNames:\n  - vlsingle-victoria-logs:9428\n  verbs:\n  - get\n  - create\n---\napiVersion: rbac.authorization.k8s.io/v1\nkind: RoleBinding\nmetadata:\n  name: k8s-access:log-reader\n  namespace: logging\n',
};

const vlTestResult = {
  ok: true,
  product: 'victorialogs',
  version: 'v1.56.0',
  status: 'ok',
  indices: 0,
};

const esTestResult = {
  ok: true,
  product: 'Elasticsearch',
  version: '9.1.0',
  status: 'green',
  indices: 47,
};

type SourceState = Record<string, unknown>;

type Options = {
  source?: SourceState;
  testResult?: unknown;
};

/** Serves the Clusters page and its log-source API. PUT and test bodies are recorded. */
async function asAdmin(page: Page, options: Options = {}) {
  const state = {
    source: (options.source ?? emptySource) as SourceState,
    puts: [] as Record<string, unknown>[],
    tests: [] as Record<string, unknown>[],
    deletes: 0,
  };
  await page.route('**/k8s-access/api/v1/me', (route) =>
    route.fulfill({ status: 200, contentType: 'application/json', body: JSON.stringify(adminUser) }),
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
  await page.route('**/k8s-access/api/v1/admin/clusters', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [cluster] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/policies', (route) =>
    route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    }),
  );
  await page.route('**/k8s-access/api/v1/admin/clusters/cluster-1/log-source', async (route) => {
    const method = route.request().method();
    if (method === 'PUT') {
      const body = (route.request().postDataJSON() ?? {}) as Record<string, unknown>;
      state.puts.push(body);
      state.source = {
        configured: true,
        kind: 'elasticsearch',
        has_secret: false,
        updated_at: '2026-12-04T10:00:00Z',
        field_map: {},
        ...body,
      };
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(state.source),
      });
    }
    if (method === 'DELETE') {
      state.deletes += 1;
      state.source = { configured: false };
      return route.fulfill({ status: 204, body: '' });
    }
    return route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify(state.source),
    });
  });
  await page.route(
    '**/k8s-access/api/v1/admin/clusters/cluster-1/log-source/test',
    (route) => {
      state.tests.push((route.request().postDataJSON() ?? {}) as Record<string, unknown>);
      return route.fulfill({
        status: 200,
        contentType: 'application/json',
        body: JSON.stringify(options.testResult ?? vlTestResult),
      });
    },
  );
  return state;
}

async function expectModalBodyFits(page: Page) {
  const bodyOverflow = await page
    .locator('.ant-modal-body')
    .evaluate((element) => element.scrollHeight - element.clientHeight);
  expect(bodyOverflow).toBeLessThanOrEqual(1);
}

async function openModal(page: Page) {
  // A common laptop height; the log-source form with its manifest must fit at this size.
  await page.setViewportSize({ width: 1280, height: 800 });
  await page.goto('/#/admin/clusters');
  await expect(page.getByRole('heading', { name: 'Clusters', exact: true })).toBeVisible();
  await page.getByRole('button', { name: 'Configure logs', exact: true }).click();
  const modal = page.getByRole('dialog', { name: /Configure logs: prod-eu/ });
  await expect(modal).toBeVisible();
  // The modal fits the viewport: only its body scrolls, never the whole overlay.
  const overflow = await page
    .locator('.ant-modal-wrap')
    .evaluate((element) => element.scrollHeight - element.clientHeight);
  expect(overflow).toBeLessThanOrEqual(1);
  // By default the form fits: the modal body itself shows no scrollbar. Only optional
  // sections opened by the admin (Advanced, the manifest) can make it scroll.
  await expectModalBodyFits(page);
  return modal;
}

async function chooseKind(page: Page, modal: Locator, label: string) {
  await modal.locator('.log-source-top-row .ant-select-selector').click();
  await page
    .locator('.ant-select-dropdown:not(.ant-select-dropdown-hidden) .ant-select-item-option')
    .filter({ hasText: label })
    .click();
}

test('a new source defaults to VictoriaLogs and saves the exact body', async ({ page }) => {
  const state = await asAdmin(page);
  const modal = await openModal(page);

  // An unconfigured GET is just {configured: false}; the modal starts with VictoriaLogs
  // and its conventional api_proxy address.
  await expect(modal.getByText('Log search is off for this cluster.')).toBeVisible();
  await expect(modal.getByLabel('URL', { exact: true })).toHaveValue(VL_URL);
  await expect(modal.getByText('for example')).toHaveCount(0);
  await expect(modal.locator('.ant-select-selection-item')).toHaveText('VictoriaLogs');
  await expect(modal.getByLabel('Index pattern')).toHaveCount(0);
  await expect(modal.getByRole('switch', { name: 'Enabled' })).toHaveAttribute(
    'aria-checked',
    'true',
  );

  await modal.getByRole('button', { name: 'Save' }).click();

  await expect.poll(() => state.puts.length).toBe(1);
  expect(state.puts[0]).toEqual({
    kind: 'victorialogs',
    access_mode: 'api_proxy',
    url: VL_URL,
    auth_type: 'none',
    enabled: true,
  });
  expect('index_pattern' in state.puts[0]).toBe(false);
  await expect(modal.getByText('Log search is on for this cluster.')).toBeVisible();
});

test('switching to Elasticsearch shows its fields and keeps the modal body scroll-free', async ({
  page,
}) => {
  const state = await asAdmin(page);
  const modal = await openModal(page);

  await chooseKind(page, modal, 'Elasticsearch / OpenSearch');
  await expect(modal.getByLabel('URL', { exact: true })).toHaveValue(ES_URL);
  await expect(modal.getByLabel('Index pattern')).toHaveValue('logstash-*');
  await expect(modal.locator('.ant-select-selection-item')).toHaveText(
    'Elasticsearch / OpenSearch',
  );
  await expectModalBodyFits(page);

  // Switching back hides the index pattern and restores the VictoriaLogs address.
  await chooseKind(page, modal, 'VictoriaLogs');
  await expect(modal.getByLabel('URL', { exact: true })).toHaveValue(VL_URL);
  await expect(modal.getByLabel('Index pattern')).toHaveCount(0);

  await chooseKind(page, modal, 'Elasticsearch / OpenSearch');
  await expect(modal.getByLabel('Index pattern')).toHaveValue('logstash-*');
  await modal.getByRole('button', { name: 'Save' }).click();

  await expect.poll(() => state.puts.length).toBe(1);
  expect(state.puts[0]).toEqual({
    kind: 'elasticsearch',
    access_mode: 'api_proxy',
    url: ES_URL,
    index_pattern: 'logstash-*',
    auth_type: 'none',
    enabled: true,
  });
});

test('switching kind keeps a custom URL and clears field-map overrides', async ({ page }) => {
  await asAdmin(page, { source: { ...proxySource, field_map: { message: 'log' } } });
  const modal = await openModal(page);

  await modal.getByLabel('URL', { exact: true }).fill('http://custom.logging.svc:9200');
  await modal.getByText('Advanced', { exact: true }).click();
  const fieldMapBox = modal.getByLabel('Field map (JSON, optional)');
  await expect(fieldMapBox).toHaveValue(/"message": "log"/);
  await expect(fieldMapBox).toHaveAttribute('placeholder', /@timestamp/);

  await chooseKind(page, modal, 'VictoriaLogs');
  await expect(modal.getByLabel('URL', { exact: true })).toHaveValue(
    'http://custom.logging.svc:9200',
  );
  await expect(modal.getByLabel('Index pattern')).toHaveCount(0);
  await expect(fieldMapBox).toHaveValue('');
  await expect(fieldMapBox).toHaveAttribute('placeholder', /_msg/);
});

test('direct mode shows the auth fields and api_proxy hides them', async ({ page }) => {
  const state = await asAdmin(page);
  const modal = await openModal(page);

  await expect(modal.getByLabel('Auth type')).toHaveCount(0);
  await expect(modal.getByLabel('Username')).toHaveCount(0);
  await expect(modal.getByLabel('Secret')).toHaveCount(0);

  await modal.getByText('Direct', { exact: true }).click();
  await expect(modal.getByLabel('Auth type')).toBeVisible();
  await expect(modal.getByLabel('Username')).toBeVisible();
  await expect(modal.getByLabel('Secret')).toBeVisible();

  // Credentials typed in direct mode must not survive the switch back.
  await modal.getByLabel('Username').fill('elastic');
  await modal.getByLabel('Secret').fill('hunter2');

  await modal.getByText('API proxy', { exact: true }).click();
  await expect(modal.getByLabel('Auth type')).toHaveCount(0);
  await expect(modal.getByLabel('Username')).toHaveCount(0);
  await expect(modal.getByLabel('Secret')).toHaveCount(0);

  await modal.getByRole('button', { name: 'Save' }).click();

  await expect.poll(() => state.puts.length).toBe(1);
  const body = state.puts[0];
  expect(body).toEqual({
    kind: 'victorialogs',
    access_mode: 'api_proxy',
    url: VL_URL,
    auth_type: 'none',
    enabled: true,
  });
  expect('username' in body).toBe(false);
  expect('secret' in body).toBe(false);
});

test('test connection sends the typed URL and hides indices for VictoriaLogs', async ({
  page,
}) => {
  const state = await asAdmin(page);
  const modal = await openModal(page);

  await modal.getByRole('button', { name: 'Test connection' }).click();

  await expect.poll(() => state.tests.length).toBe(1);
  expect(state.tests[0]).toEqual({
    kind: 'victorialogs',
    access_mode: 'api_proxy',
    url: VL_URL,
    auth_type: 'none',
    enabled: true,
  });
  // Testing must never write.
  expect(state.puts.length).toBe(0);

  await expect(modal.getByText('victorialogs v1.56.0')).toBeVisible();
  await expect(modal.getByText('ok', { exact: true })).toBeVisible();
  await expect(modal.getByText('matching indices')).toHaveCount(0);
});

test('test connection shows matching indices for Elasticsearch', async ({ page }) => {
  const state = await asAdmin(page, { testResult: esTestResult });
  const modal = await openModal(page);

  await chooseKind(page, modal, 'Elasticsearch / OpenSearch');
  await modal.getByRole('button', { name: 'Test connection' }).click();

  await expect.poll(() => state.tests.length).toBe(1);
  expect(state.tests[0].kind).toBe('elasticsearch');
  expect(state.tests[0].url).toBe(ES_URL);

  await expect(modal.getByText('Elasticsearch 9.1.0')).toBeVisible();
  await expect(modal.getByText('green')).toBeVisible();
  await expect(modal.getByText('47')).toBeVisible();
  await expect(modal.getByText('matching indices')).toBeVisible();
});

test('shows the log-reader manifest for an api_proxy Elasticsearch source', async ({
  page,
}) => {
  // The backend omits cluster_id from the response; the modal fills it from the cluster prop.
  await asAdmin(page, { source: proxySource });
  const modal = await openModal(page);

  await expect(modal.getByLabel('URL', { exact: true })).toHaveValue(ES_URL);
  await expect(modal.locator('.ant-select-selection-item')).toHaveText(
    'Elasticsearch / OpenSearch',
  );
  await expect(modal.getByLabel('Index pattern')).toHaveValue('logstash-*');
  await expect(modal.getByText('Log search is on for this cluster.')).toBeVisible();
  // The manifest stays visible, but its script box is short and scrolls internally.
  await expect(modal.getByText('Log-reader manifest', { exact: true })).toBeVisible();
  const manifest = modal.locator('pre');
  await expect(manifest).toContainText('k8s-access:log-reader');
  expect(await manifest.evaluate((element) => element.clientHeight)).toBeLessThanOrEqual(90);
  expect(await manifest.evaluate((element) => element.scrollHeight > element.clientHeight)).toBe(
    true,
  );
});

test('shows the log-reader manifest for an api_proxy VictoriaLogs source', async ({
  page,
}) => {
  await asAdmin(page, { source: vlSource });
  const modal = await openModal(page);

  await expect(modal.getByLabel('URL', { exact: true })).toHaveValue(VL_URL);
  await expect(modal.locator('.ant-select-selection-item')).toHaveText('VictoriaLogs');
  await expect(modal.getByLabel('Index pattern')).toHaveCount(0);
  await expect(modal.getByText('Log-reader manifest', { exact: true })).toBeVisible();
  const manifest = modal.locator('pre');
  await expect(manifest).toContainText('vlsingle-victoria-logs:9428');
  expect(await manifest.evaluate((element) => element.clientHeight)).toBeLessThanOrEqual(90);
  expect(await manifest.evaluate((element) => element.scrollHeight > element.clientHeight)).toBe(
    true,
  );
});
