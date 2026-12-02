import { expect, test } from '@playwright/test';

const admin = {
  id: 'user-1',
  email: 'admin@example.com',
  display_name: 'Dana Admin',
  enabled: true,
  is_admin: true,
  must_change_password: false,
};

const cluster = {
  id: 'cluster-1',
  name: 'prod-eu',
  access_mode: 'tunnel',
  validation_state: 'Ready',
  disabled: false,
  has_access: true,
  can_create: true,
  grants: [
    {
      group: 'platform-admins',
      profile: 'read',
      namespaces: ['*'],
    },
  ],
  kubeconfigs: [],
};

const kubeconfig = {
  id: 'kubeconfig-1',
  label: 'laptop',
  cluster_id: cluster.id,
  cluster_name: cluster.name,
  created_at: '2026-11-27T12:00:00Z',
  status: 'Active',
};

test('shows the local login page without the default-admin hint', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 401,
      contentType: 'application/json',
      body: JSON.stringify({ error: 'authentication required' }),
    });
  });
  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  await expect(page.getByText('A default admin is created by Helm')).toHaveCount(0);
});

test('shows the brand logo on the login page, sidebar and favicon', async ({ page }) => {
  let signedIn = false;

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    if (!signedIn) {
      await route.fulfill({
        status: 401,
        contentType: 'application/json',
        body: JSON.stringify({ error: 'authentication required' }),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/access', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    });
  });

  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'Sign in' })).toBeVisible();
  await expect(page.locator('.login-brand .brand-logo')).toBeVisible();
  const favicon = await page.locator('link[rel="icon"]').getAttribute('href');
  expect(favicon).toContain('data:image/svg+xml');

  signedIn = true;
  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'My access' })).toBeVisible();
  await expect(page.locator('.app-sider .brand-logo')).toBeVisible();
});

test('creates, downloads and deletes a kubeconfig through the API', async ({ page }) => {
  let created = false;

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });

  await page.route('**/k8s-access/api/v1/me/access', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [{ ...cluster, kubeconfigs: created ? [kubeconfig] : [] }],
        orphaned_clusters: [],
      }),
    });
  });

  await page.route('**/k8s-access/api/v1/me/kubeconfigs', async (route) => {
    if (route.request().method() !== 'POST') {
      await route.fallback();
      return;
    }
    created = true;
    await route.fulfill({
      status: 201,
      contentType: 'application/json',
      body: JSON.stringify({
        kubeconfig,
        yaml: `apiVersion: v1\nkind: Config\nusers:\n- name: admin@example.com\n  user:\n    token: demo-token\n`,
        token: 'demo-token',
      }),
    });
  });

  await page.route('**/k8s-access/api/v1/me/kubeconfigs/*/download', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        kubeconfig,
        yaml: `apiVersion: v1\nkind: Config\nusers:\n- name: admin@example.com\n  user:\n    token: demo-token\n`,
        token: 'demo-token',
      }),
    });
  });

  await page.route('**/k8s-access/api/v1/me/kubeconfigs/*', async (route) => {
    if (route.request().method() !== 'DELETE') {
      await route.fallback();
      return;
    }
    await route.fulfill({ status: 204 });
  });

  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'My access' })).toBeVisible();
  await expect(page.getByText('prod-eu').first()).toBeVisible();

  await page.getByRole('button', { name: 'Create kubeconfig' }).first().click();
  const dialog = page.getByRole('dialog', { name: /Create kubeconfig for prod-eu/ });
  await dialog.getByLabel('Label (optional)').fill('laptop');
  const createRequest = page.waitForRequest(
    (request) =>
      request.url().includes('/k8s-access/api/v1/me/kubeconfigs') &&
      request.method() === 'POST',
  );
  await dialog.getByRole('button', { name: 'Create kubeconfig' }).click();

  expect((await createRequest).postDataJSON()).toMatchObject({
    cluster_id: cluster.id,
    label: 'laptop',
  });
  const resultDialog = page.getByRole('dialog', { name: 'Kubeconfig: laptop' });
  await expect(resultDialog).toBeVisible();
  await expect(resultDialog.getByText('You can download it again')).toHaveCount(0);
  await resultDialog.getByRole('button', { name: 'Done' }).click();
  await expect(resultDialog).toBeHidden();

  // The card already draws the bottom edge. The table's last-row border would
  // sit 4px above it and read as a second line.
  await expect(
    page
      .locator('.cluster-kubeconfigs .ant-table-tbody > tr:last-child > td')
      .first(),
  ).toHaveCSS('border-bottom-width', '0px');

  const downloadRequest = page.waitForRequest(
    '**/k8s-access/api/v1/me/kubeconfigs/*/download',
  );
  await page.locator('.cluster-kubeconfigs').getByRole('button', { name: 'Download' }).click();
  expect((await downloadRequest).url()).toContain(
    '/api/v1/me/kubeconfigs/kubeconfig-1/download',
  );
  await expect(resultDialog).toBeVisible();

  const [download] = await Promise.all([
    page.waitForEvent('download'),
    page.getByRole('dialog').getByRole('button', { name: 'Download' }).click(),
  ]);
  expect(download.suggestedFilename()).toBe('prod-eu-laptop.yaml');

  await resultDialog.getByRole('button', { name: 'Done' }).click();
  await expect(resultDialog).toBeHidden();
  await page.locator('.cluster-kubeconfigs').getByRole('button', { name: 'Delete' }).click();
  const deleteRequest = page.waitForRequest(
    (request) =>
      request.url().includes('/k8s-access/api/v1/me/kubeconfigs/kubeconfig-1') &&
      request.method() === 'DELETE',
  );
  await page.getByRole('button', { name: 'Delete', exact: true }).last().click();
  expect((await deleteRequest).url()).toContain(
    '/api/v1/me/kubeconfigs/kubeconfig-1',
  );
});

test('labels grant columns and explains profiles on My access', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['test'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/access', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'cluster-1',
            name: 'prod-eu',
            access_mode: 'direct',
            validation_state: 'Ready',
            disabled: false,
            has_access: true,
            can_create: true,
            grants: [
              { group: 'test', profile: 'execute', namespaces: ['my'] },
              { group: 'test', profile: 'read', namespaces: ['my'] },
            ],
            kubeconfigs: [],
          },
        ],
        orphaned_clusters: [],
      }),
    });
  });

  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'My access' })).toBeVisible();

  const grants = page.locator('.cluster-grants');
  const card = page.locator('.cluster-card').first();
  await expect(card).toHaveCSS('border-top-color', 'rgb(213, 222, 232)');
  await expect(card).toHaveCSS('box-shadow', /rgba\(15, 23, 42, 0\.06\) 0px 1px 3px/);
  await expect(grants).toHaveCSS('background-color', 'rgb(238, 242, 247)');
  await expect(grants.getByText('Profile', { exact: true })).toBeVisible();
  await expect(grants.getByText('Namespaces', { exact: true })).toBeVisible();
  await expect(grants.getByText('Group', { exact: true })).toBeVisible();

  const executeRow = grants.locator('.grant-row').filter({ hasText: 'execute' });
  await expect(executeRow.getByText('my', { exact: true })).toBeVisible();
  await expect(executeRow.getByText('test', { exact: true })).toBeVisible();

  await executeRow.getByText('execute', { exact: true }).hover();
  await expect(page.locator('.ant-tooltip')).toContainText('Secret listing for helm ls');
});

test('keeps a long profile name inside its tag border', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/access', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            ...cluster,
            grants: [{ group: 'platform-admins', profile: 'cluster-admin', namespaces: ['*'] }],
          },
        ],
        orphaned_clusters: [],
      }),
    });
  });

  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'My access' })).toBeVisible();

  const profileTag = page.locator('.grant-row .ant-tag').filter({ hasText: 'cluster-admin' });
  await expect(profileTag).toBeVisible();
  const overflow = await profileTag.evaluate((el) => el.scrollWidth - el.clientWidth);
  expect(overflow).toBeLessThanOrEqual(0);
});

test('shows the cluster description on the access page', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/access', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [{ ...cluster, description: '生产环境 EU 集群 — 由平台团队维护' }],
        orphaned_clusters: [],
      }),
    });
  });

  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'My access' })).toBeVisible();
  const headerDescription = page.locator('.ant-card-head .cluster-description');
  await expect(headerDescription).toHaveText('生产环境 EU 集群 — 由平台团队维护');
  const nameBox = await page.locator('.ant-card-head .cluster-name').first().boundingBox();
  const descriptionBox = await headerDescription.first().boundingBox();
  expect(descriptionBox!.x).toBeCloseTo(nameBox!.x, 0);
  expect(descriptionBox!.y).toBeGreaterThan(nameBox!.y);
});

test('creates a kubeconfig with no label when the label is blank', async ({ page }) => {
  let createBody: Record<string, unknown> | undefined;
  let created = false;

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/access', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          { ...cluster, kubeconfigs: created ? [{ ...kubeconfig, label: '' }] : [] },
        ],
        orphaned_clusters: [],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/kubeconfigs', async (route) => {
    createBody = route.request().postDataJSON() as Record<string, unknown>;
    created = true;
    await route.fulfill({
      status: 201,
      contentType: 'application/json',
      body: JSON.stringify({
        kubeconfig: { ...kubeconfig, label: '' },
        yaml: `apiVersion: v1\nkind: Config\nusers:\n- name: admin@example.com\n  user:\n    token: demo-token\n`,
        token: 'demo-token',
      }),
    });
  });

  await page.goto('/');
  await page.getByRole('button', { name: 'Create kubeconfig' }).first().click();
  const dialog = page.getByRole('dialog', { name: /Create kubeconfig for prod-eu/ });
  await dialog.getByRole('button', { name: 'Create kubeconfig' }).click();

  await expect.poll(() => createBody).toBeTruthy();
  expect(createBody).toMatchObject({ cluster_id: cluster.id, label: '' });
  const resultDialog = page.getByRole('dialog', { name: 'Kubeconfig: no label' });
  await expect(resultDialog).toBeVisible();
  const [download] = await Promise.all([
    page.waitForEvent('download'),
    resultDialog.getByRole('button', { name: 'Download' }).click(),
  ]);
  expect(download.suggestedFilename()).toBe('prod-eu.yaml');

  await resultDialog.getByRole('button', { name: 'Done' }).click();
  const noLabel = page.locator('.cluster-kubeconfigs').getByText('no label', { exact: true });
  await expect(noLabel).toHaveClass(/muted/);
});

test('loads rotate and cleanup scripts through the API', async ({ page }) => {
  let rotateURL = '';
  let cleanupURL = '';

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'cluster-1',
            name: 'prod-eu',
            access_mode: 'direct',
            disabled: false,
            validation_state: 'Ready',
            rbac_state: 'Applied',
            rbac_message: '',
            has_tunnel_prefix: false,
            has_tunnel_password: false,
            has_tunnel_ca: false,
            has_direct_ca: true,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters/cluster-1/rotate-script', async (route) => {
    rotateURL = route.request().url();
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        script: '#!/bin/sh\necho rotate-script\n',
        script_hash: 'a'.repeat(64),
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters/cluster-1/cleanup-script', async (route) => {
    cleanupURL = route.request().url();
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ script: '#!/bin/sh\necho cleanup-script\n' }),
    });
  });

  await page.goto('/#/admin/clusters');
  await expect(page.getByRole('heading', { name: 'Clusters', exact: true })).toBeVisible();

  await page.getByRole('button', { name: 'Rotate', exact: true }).click();
  expect(rotateURL).toContain('/api/v1/admin/clusters/cluster-1/rotate-script');
  const rotateDialog = page.getByRole('dialog', { name: 'Rotate credentials: prod-eu' });
  await expect(rotateDialog).toBeVisible();
  await expect(rotateDialog.locator('pre')).toContainText('echo rotate-script');
  await rotateDialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(rotateDialog).toBeHidden();

  await page.getByRole('button', { name: 'Cleanup', exact: true }).click();
  expect(cleanupURL).toContain('/api/v1/admin/clusters/cluster-1/cleanup-script');
  const cleanupDialog = page.getByRole('dialog', { name: 'Cleanup script: prod-eu' });
  await expect(cleanupDialog).toBeVisible();
  await expect(cleanupDialog.locator('pre')).toContainText('echo cleanup-script');
});

test('prefills connection defaults in the add-cluster form', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    });
  });

  await page.goto('/#/admin/clusters');
  await page.getByRole('button', { name: 'Add cluster' }).click();
  const dialog = page.getByRole('dialog', { name: 'Add cluster' });

  await expect(dialog.getByRole('radio', { name: 'Tunnel' })).toBeChecked();
  await expect(dialog.getByLabel('Tunnel user')).toHaveValue('tunnel');

  await dialog.getByText('Direct', { exact: true }).click();
  await expect(dialog.getByLabel('TLS server name (optional)')).toHaveValue('kubernetes');
});

test('adds a direct cluster with an API URL and no CA field', async ({ page }) => {
  let createBody: Record<string, unknown> | undefined;
  let created = false;

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    if (route.request().method() === 'POST') {
      createBody = route.request().postDataJSON() as Record<string, unknown>;
      created = true;
      await route.fulfill({
        status: 201,
        contentType: 'application/json',
        body: JSON.stringify({
          id: 'cluster-new',
          name: 'remote-eu',
          description: '生产环境 EU 集群 — 由平台团队维护',
          access_mode: 'direct',
          direct_url: 'https://10.184.101.51:6443',
          validation_state: 'Pending',
          rbac_state: 'Pending',
          disabled: false,
          has_direct_ca: false,
        }),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: created
          ? [
              {
                id: 'cluster-new',
                name: 'remote-eu',
                description: '生产环境 EU 集群 — 由平台团队维护',
                access_mode: 'direct',
                direct_url: 'https://10.184.101.51:6443',
                validation_state: 'Pending',
                rbac_state: 'Pending',
                disabled: false,
                has_direct_ca: false,
              },
            ]
          : [],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    });
  });

  await page.goto('/#/admin/clusters');
  await page.getByRole('button', { name: 'Add cluster' }).click();
  const dialog = page.getByRole('dialog', { name: 'Add cluster' });
  await dialog.getByLabel('Cluster name').fill('remote-eu');
  await dialog
    .getByLabel('Description (optional)')
    .fill('生产环境 EU 集群 — 由平台团队维护');
  await dialog.getByText('Direct', { exact: true }).click();
  await expect(dialog.getByRole('radio', { name: 'Direct' })).toBeChecked();
  await expect(dialog.getByLabel('API server URL')).toBeVisible();
  await expect(dialog.getByLabel('Cluster CA (PEM, optional)')).toHaveCount(0);

  await expect(dialog.getByText('Advanced TLS settings')).toHaveCount(0);
  const tlsServerName = dialog.getByLabel('TLS server name (optional)');
  await expect(tlsServerName).toBeVisible();
  await expect(tlsServerName).toHaveAttribute('placeholder', 'kubernetes');
  await expect(tlsServerName).toHaveValue('kubernetes');

  await dialog.getByLabel('API server URL').fill('https://10.184.101.51:6443');
  await dialog.getByRole('button', { name: 'Add cluster' }).click();

  await expect.poll(() => createBody).toBeTruthy();
  expect(createBody).toMatchObject({
    name: 'remote-eu',
    access_mode: 'direct',
    direct_url: 'https://10.184.101.51:6443',
    tls_server_name: 'kubernetes',
    description: '生产环境 EU 集群 — 由平台团队维护',
  });
  expect(createBody).not.toHaveProperty('direct_ca_pem');
  await expect(
    page.locator('.cell-stack').getByText('生产环境 EU 集群 — 由平台团队维护'),
  ).toBeVisible();
});

test('edits a cluster description from the admin list', async ({ page }) => {
  let patchBody: Record<string, unknown> | undefined;
  let patchURL = '';
  let updated = false;

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters/cluster-1', async (route) => {
    if (route.request().method() === 'PATCH') {
      patchURL = route.request().url();
      patchBody = route.request().postDataJSON() as Record<string, unknown>;
      updated = true;
      await route.fulfill({ status: 204, body: '' });
      return;
    }
    await route.fulfill({ status: 200, contentType: 'application/json', body: '{}' });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'cluster-1',
            name: 'prod-eu',
            description: updated ? '新的描述' : '旧描述',
            access_mode: 'direct',
            direct_url: 'https://api.prod-eu.example:6443',
            validation_state: 'Ready',
            rbac_state: 'Applied',
            disabled: false,
            has_direct_ca: true,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    });
  });

  await page.goto('/#/admin/clusters');
  await expect(page.getByText('旧描述')).toBeVisible();
  await page.getByRole('button', { name: 'Edit description' }).click();
  const dialog = page.getByRole('dialog', { name: 'Edit description: prod-eu' });
  await expect(dialog).toBeVisible();
  await dialog.getByLabel('Description').fill('新的描述');
  await dialog.getByRole('button', { name: 'Save description' }).click();

  await expect.poll(() => patchBody).toBeTruthy();
  expect(patchURL).toContain('/api/v1/admin/clusters/cluster-1');
  expect(patchBody).toMatchObject({ description: '新的描述' });
  await expect(page.getByText('新的描述')).toBeVisible();
});

test('edits a pending direct cluster connection', async ({ page }) => {
  let patchBody: Record<string, unknown> | undefined;
  const pendingCluster = {
    id: 'cluster-1',
    name: 'prod-eu',
    access_mode: 'direct',
    direct_url: 'https://old.example:6443',
    tls_server_name: 'old.example',
    disabled: false,
    validation_state: 'Pending',
    rbac_state: 'Pending',
    rbac_message: '',
    has_tunnel_prefix: false,
    has_tunnel_password: false,
    has_tunnel_ca: false,
    has_direct_ca: false,
  };

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [pendingCluster] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters/cluster-1/connection', async (route) => {
    patchBody = route.request().postDataJSON() as Record<string, unknown>;
    await route.fulfill({ status: 204 });
  });

  await page.goto('/#/admin/clusters');
  await page.getByRole('button', { name: 'Edit connection' }).click();
  const dialog = page.getByRole('dialog', { name: 'Edit connection: prod-eu' });
  await dialog.getByLabel('API server URL').fill('https://10.184.101.51:6443');
  await dialog.getByRole('button', { name: 'Save connection' }).click();

  await expect.poll(() => patchBody).toBeTruthy();
  expect(patchBody).toMatchObject({
    direct_url: 'https://10.184.101.51:6443',
    tls_server_name: 'old.example',
  });
});

test('refreshes RBAC status automatically while pending', async ({ page }) => {
  let calls = 0;

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    calls += 1;
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'cluster-1',
            name: 'prod-eu',
            access_mode: 'direct',
            direct_url: 'https://10.184.101.50:6443',
            tls_server_name: '',
            disabled: false,
            validation_state: 'Ready',
            rbac_state: calls === 1 ? 'Pending' : 'Applied',
            rbac_message: '',
            has_tunnel_prefix: false,
            has_tunnel_password: false,
            has_tunnel_ca: false,
            has_direct_ca: true,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    });
  });

  await page.goto('/#/admin/clusters');
  await expect(page.getByText('Pending', { exact: true })).toBeVisible();
  await expect(page.getByText('Applied', { exact: true })).toBeVisible({ timeout: 10_000 });
  expect(calls).toBeGreaterThan(1);
});

test('groups policies by cluster and shows clusters without grants', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ groups: [{ id: 'group-1', name: 'platform-admins' }] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'cluster-1',
            name: 'prod-eu',
            access_mode: 'direct',
            disabled: false,
            validation_state: 'Ready',
            rbac_state: 'Applied',
            rbac_message: '',
            has_tunnel_prefix: false,
            has_tunnel_password: false,
            has_tunnel_ca: false,
            has_direct_ca: true,
          },
          {
            id: 'cluster-2',
            name: 'staging',
            access_mode: 'tunnel',
            disabled: false,
            validation_state: 'Pending',
            rbac_state: 'Pending',
            rbac_message: '',
            has_tunnel_prefix: true,
            has_tunnel_password: true,
            has_tunnel_ca: false,
            has_direct_ca: false,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        policies: [
          {
            id: 'policy-1',
            group_id: 'group-1',
            group_name: 'platform-admins',
            cluster_id: 'cluster-1',
            cluster_name: 'prod-eu',
            profile: 'read',
            namespaces: ['default'],
            created_at: '2026-11-30T00:00:00Z',
            updated_at: '2026-11-30T00:00:00Z',
          },
        ],
      }),
    });
  });

  await page.goto('/#/admin/policies');
  await expect(page.getByRole('heading', { name: 'Policies', exact: true })).toBeVisible();
  const prodCard = page.locator('.cluster-card', { hasText: 'prod-eu' });
  const stagingCard = page.locator('.cluster-card', { hasText: 'staging' });
  await expect(prodCard.getByText('platform-admins')).toBeVisible();
  await expect(prodCard.getByText('default')).toBeVisible();
  await expect(stagingCard.getByText('No grants yet')).toBeVisible();

  await expect(prodCard).toHaveCSS('border-top-color', 'rgb(213, 222, 232)');
  await expect(prodCard.locator('.ant-table-thead th').first()).toHaveCSS(
    'background-color',
    'rgb(238, 242, 247)',
  );

  await expect(
    page.locator('.page-actions').getByRole('button', { name: 'New grant' }),
  ).toHaveCount(0);
  await expect(prodCard.getByRole('button', { name: 'New grant' })).toBeVisible();
  await expect(stagingCard.getByRole('button', { name: 'New grant' })).toBeVisible();

  await prodCard.getByRole('button', { name: 'Edit' }).click();
  const editDialog = page.getByRole('dialog');
  await expect(editDialog.locator('.ant-modal-title')).toHaveText('Edit grant · prod-eu');
  await expect(editDialog.getByLabel('Cluster')).toHaveCount(0);
  await editDialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(editDialog).toBeHidden();

  const filter = page
    .locator('.ant-select')
    .filter({ has: page.getByRole('combobox', { name: 'Filter by cluster' }) });
  await filter.click();
  await page.locator('.ant-select-dropdown').getByText('staging', { exact: true }).click();
  await expect(prodCard).toHaveCount(0);
  await expect(stagingCard.getByText('No grants yet')).toBeVisible();

  await filter.click();
  await page.locator('.ant-select-dropdown').getByText('All clusters', { exact: true }).click();
  await expect(prodCard).toBeVisible();
  await expect(stagingCard).toBeVisible();
});

test('creates and edits a grant from its cluster card without a cluster field', async ({ page }) => {
  const posted: Array<{
    group_id: string;
    cluster_id: string;
    profile: string;
    namespaces: string[];
  }> = [];
  let policies: Array<Record<string, unknown>> = [];

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ groups: [{ id: 'group-1', name: 'platform-admins' }] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'cluster-1',
            name: 'prod-eu',
            access_mode: 'direct',
            disabled: false,
            validation_state: 'Ready',
            rbac_state: 'Applied',
            rbac_message: '',
            has_tunnel_prefix: false,
            has_tunnel_password: false,
            has_tunnel_ca: false,
            has_direct_ca: true,
          },
          {
            id: 'cluster-2',
            name: 'staging',
            access_mode: 'tunnel',
            disabled: false,
            validation_state: 'Pending',
            rbac_state: 'Pending',
            rbac_message: '',
            has_tunnel_prefix: true,
            has_tunnel_password: true,
            has_tunnel_ca: false,
            has_direct_ca: false,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON() as {
        group_id: string;
        cluster_id: string;
        profile: string;
        namespaces: string[];
      };
      posted.push(body);
      const record = {
        id: 'policy-new',
        group_id: body.group_id,
        group_name: 'platform-admins',
        cluster_id: body.cluster_id,
        cluster_name: 'prod-eu',
        profile: body.profile,
        namespaces: body.namespaces,
        created_at: '2026-12-02T00:00:00Z',
        updated_at: '2026-12-02T00:00:00Z',
      };
      policies = [record];
      await route.fulfill({
        status: 201,
        contentType: 'application/json',
        body: JSON.stringify(record),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies }),
    });
  });

  await page.goto('/#/admin/policies');
  const prodCard = page.locator('.cluster-card', { hasText: 'prod-eu' });
  const stagingCard = page.locator('.cluster-card', { hasText: 'staging' });

  // An empty card still offers the button, and it targets that card's cluster.
  await stagingCard.getByRole('button', { name: 'New grant' }).click();
  const dialog = page.getByRole('dialog');
  await expect(dialog.locator('.ant-modal-title')).toHaveText('New grant · staging');
  await expect(dialog.getByLabel('Cluster')).toHaveCount(0);
  await dialog.getByRole('button', { name: 'Cancel' }).click();
  await expect(dialog).toBeHidden();

  // After cancelling staging, prod-eu's button must target prod-eu.
  await prodCard.getByRole('button', { name: 'New grant' }).click();
  await expect(dialog.locator('.ant-modal-title')).toHaveText('New grant · prod-eu');
  await dialog.getByRole('combobox', { name: 'Group' }).click();
  await page.locator('.ant-select-dropdown').getByText('platform-admins', { exact: true }).click();
  await dialog.getByLabel('Namespaces').fill('default');
  await dialog.getByRole('button', { name: 'Save grant' }).click();

  await expect.poll(() => posted).toEqual([
    { group_id: 'group-1', cluster_id: 'cluster-1', profile: 'read', namespaces: ['default'] },
  ]);
  await expect(prodCard.getByText('default')).toBeVisible();

  // Editing keeps the same cluster and shows no Cluster field.
  await prodCard.getByRole('button', { name: 'Edit' }).click();
  await expect(dialog.locator('.ant-modal-title')).toHaveText('Edit grant · prod-eu');
  await expect(dialog.getByLabel('Cluster')).toHaveCount(0);
  await dialog.getByLabel('Namespaces').fill('default, payments');
  await dialog.getByRole('button', { name: 'Save grant' }).click();

  await expect.poll(() => posted).toEqual([
    { group_id: 'group-1', cluster_id: 'cluster-1', profile: 'read', namespaces: ['default'] },
    {
      group_id: 'group-1',
      cluster_id: 'cluster-1',
      profile: 'read',
      namespaces: ['default', 'payments'],
    },
  ]);
});

test('shows grant counts and links to the pre-filtered policies page', async ({ page }) => {
  let policiesUrl = '';

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ groups: [{ id: 'group-1', name: 'platform-admins' }] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'cluster-1',
            name: 'prod-eu',
            access_mode: 'direct',
            disabled: false,
            validation_state: 'Ready',
            rbac_state: 'Applied',
            rbac_message: '',
            has_tunnel_prefix: false,
            has_tunnel_password: false,
            has_tunnel_ca: false,
            has_direct_ca: true,
          },
          {
            id: 'cluster-2',
            name: 'staging',
            access_mode: 'tunnel',
            disabled: false,
            validation_state: 'Pending',
            rbac_state: 'Pending',
            rbac_message: '',
            has_tunnel_prefix: true,
            has_tunnel_password: true,
            has_tunnel_ca: false,
            has_direct_ca: false,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    policiesUrl = route.request().url();
    const policy = (id: string, clusterId: string, clusterName: string, profile: string) => ({
      id,
      group_id: 'group-1',
      group_name: 'platform-admins',
      cluster_id: clusterId,
      cluster_name: clusterName,
      profile,
      namespaces: ['default'],
      created_at: '2026-11-30T00:00:00Z',
      updated_at: '2026-11-30T00:00:00Z',
    });
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        policies: [
          policy('policy-1', 'cluster-1', 'prod-eu', 'read'),
          policy('policy-2', 'cluster-1', 'prod-eu', 'write'),
          policy('policy-3', 'cluster-2', 'staging', 'read'),
        ],
      }),
    });
  });

  await page.goto('/#/admin/clusters');
  const prodRow = page.getByRole('row', { name: /prod-eu/ });
  const stagingRow = page.getByRole('row', { name: /staging/ });
  await expect(prodRow.getByText('2 grants')).toBeVisible();
  await expect(stagingRow.getByText('1 grant')).toBeVisible();
  expect(new URL(policiesUrl).pathname).toBe('/k8s-access/api/v1/admin/policies');

  await prodRow.getByRole('link', { name: 'Manage grants' }).click();
  await expect(page).toHaveURL(/#\/admin\/policies\?cluster=cluster-1/);

  await expect(page.getByRole('heading', { name: 'Policies', exact: true })).toBeVisible();
  await expect(page.locator('.cluster-card', { hasText: 'prod-eu' })).toBeVisible();
  await expect(page.locator('.cluster-card', { hasText: 'staging' })).toHaveCount(0);
});

test('shows the current user groups in the profile popover', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins', 'payments'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/access', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ clusters: [], orphaned_clusters: [] }),
    });
  });

  await page.goto('/');
  await expect(page.getByRole('heading', { name: 'My access' })).toBeVisible();
  await page.getByRole('button', { name: 'Open profile' }).click();
  const profile = page.locator('.profile-popover');
  await expect(profile).toBeVisible();
  await expect(profile.getByText('admin@example.com')).toBeVisible();
  await expect(profile.getByText('platform-admins')).toBeVisible();
  await expect(profile.getByText('payments')).toBeVisible();
  await expect(profile.getByText('Local password')).toBeVisible();
  await expect(profile.getByText('Administrator')).toBeVisible();
});

test('shows a user profile from the admin Users page', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/users', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        users: [
          {
            id: 'user-2',
            email: 'member@example.com',
            display_name: 'Member User',
            enabled: true,
            is_admin: false,
            must_change_password: false,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/users/user-2/profile', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: {
          id: 'user-2',
          email: 'member@example.com',
          display_name: 'Member User',
          enabled: true,
          is_admin: false,
          must_change_password: false,
        },
        groups: ['payments'],
      }),
    });
  });

  await page.goto('/#/admin/users');
  await page.getByRole('button', { name: 'Profile', exact: true }).click();
  const dialog = page.getByRole('dialog', { name: 'Profile: Member User' });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByText('member@example.com')).toBeVisible();
  await expect(dialog.getByText('payments')).toBeVisible();
  await expect(dialog.getByText('Member', { exact: true })).toBeVisible();
});

test('searches and batch-adds group members', async ({ page }) => {
  const addedUsers: string[] = [];

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ groups: [{ id: 'group-1', name: 'platform-admins' }] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/users', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        users: [
          {
            id: 'user-alice',
            email: 'alice@example.com',
            display_name: 'Alice',
            enabled: true,
            is_admin: false,
            must_change_password: false,
          },
          {
            id: 'user-bob',
            email: 'bob@example.com',
            display_name: 'Bob',
            enabled: true,
            is_admin: false,
            must_change_password: false,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups/group-1/members', async (route) => {
    if (route.request().method() === 'POST') {
      const body = route.request().postDataJSON() as { user_id: string };
      addedUsers.push(body.user_id);
      await route.fulfill({ status: 204 });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ users: [] }),
    });
  });

  await page.goto('/#/admin/groups');
  await page.getByRole('button', { name: 'Members' }).click();
  const dialog = page.getByRole('dialog', { name: 'Group: platform-admins' });
  const combo = dialog.getByRole('combobox');
  await combo.click();
  await combo.fill('ali');
  const alice = page.locator('.ant-select-dropdown').getByText('Alice · alice@example.com');
  await expect(alice).toBeVisible();
  await alice.click();

  await combo.fill('bob');
  const bob = page.locator('.ant-select-dropdown').getByText('Bob · bob@example.com');
  await expect(bob).toBeVisible();
  await bob.click();

  await dialog.getByRole('button', { name: 'Add selected' }).click();
  await expect.poll(() => addedUsers).toEqual(['user-alice', 'user-bob']);
});

test('keeps the member select width stable and clears it on close', async ({ page }) => {
  const bizUsers = [
    {
      id: 'user-wei',
      email: 'wei@bizconf.cn',
      display_name: 'Wei Zhang',
      enabled: true,
      is_admin: false,
      must_change_password: false,
    },
    {
      id: 'user-li',
      email: 'li@bizconf.cn',
      display_name: 'Li Wang',
      enabled: true,
      is_admin: false,
      must_change_password: false,
    },
  ];
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ groups: [{ id: 'group-1', name: 'platform-admins' }] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/users', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ users: bizUsers }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups/group-1/members', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ users: [] }),
    });
  });

  await page.goto('/#/admin/groups');
  await page.getByRole('button', { name: 'Members' }).click();
  const dialog = page.getByRole('dialog', { name: 'Group: platform-admins' });
  await expect(dialog).toBeVisible();
  await page.waitForTimeout(400); // modal zoom-in animation

  const select = dialog.locator('.member-select .ant-select');
  const addButton = dialog.getByRole('button', { name: 'Add selected' });
  const measure = async () => ({
    width: (await select.boundingBox())?.width ?? 0,
    buttonX: (await addButton.boundingBox())?.x ?? 0,
  });
  const expectStable = async (baseline: { width: number; buttonX: number }) => {
    const current = await measure();
    expect(Math.abs(current.width - baseline.width)).toBeLessThan(1);
    expect(Math.abs(current.buttonX - baseline.buttonX)).toBeLessThan(1);
  };

  // The select fills the row instead of collapsing to its content width.
  const initial = await measure();
  expect(initial.width).toBeGreaterThan(250);

  // Validation feedback must not resize the select or move the button.
  await addButton.click();
  await expect(dialog.getByText('Select at least one user')).toBeVisible();
  await expectStable(initial);

  // Selected tags must not resize the select or move the button either.
  const combo = dialog.getByRole('combobox');
  await combo.click();
  await combo.fill('biz');
  const wei = page.locator('.ant-select-dropdown').getByText('Wei Zhang · wei@bizconf.cn');
  await expect(wei).toBeVisible();
  await wei.click();
  await page.waitForTimeout(200);
  await expectStable(initial);

  await combo.click();
  await combo.fill('li');
  const li = page.locator('.ant-select-dropdown').getByText('Li Wang · li@bizconf.cn');
  await expect(li).toBeVisible();
  await li.click();
  await page.waitForTimeout(200);
  await expectStable(initial);

  // Closing discards the pending selection; reopening starts empty.
  await dialog.locator('.ant-modal-footer').getByRole('button', { name: 'Close' }).click();
  await expect(dialog).toBeHidden();
  await page.getByRole('button', { name: 'Members' }).click();
  const reopened = page.getByRole('dialog', { name: 'Group: platform-admins' });
  await expect(reopened).toBeVisible();
  await expect(reopened.locator('.ant-select-selection-item')).toHaveCount(0);
  await expect(reopened.getByText('Search by name or email')).toBeVisible();
});

test('keeps the member dropdown usable when it opens during the modal animation', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ groups: [{ id: 'group-1', name: 'platform-admins' }] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/users', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        users: [
          {
            id: 'user-alice',
            email: 'alice@example.com',
            display_name: 'Alice',
            enabled: true,
            is_admin: false,
            must_change_password: false,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups/group-1/members', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ users: [] }),
    });
  });

  await page.goto('/#/admin/groups');
  await page.getByRole('button', { name: 'Members' }).click();
  const dialog = page.getByRole('dialog', { name: 'Group: platform-admins' });
  await expect(dialog).toBeVisible();

  // Regression: the Modal zoom-in scales the trigger while the dropdown opens.
  // antd latches the popup width from that scaled rect (about 0.2x), so the
  // option text collapses to zero width and becomes invisible. Reproduce the
  // race deterministically by opening the select while the modal is scaled.
  await page.evaluate(() => {
    const modal = document.querySelector('.ant-modal');
    if (modal instanceof HTMLElement) {
      modal.style.transform = 'scale(0.2)';
    }
    const selector = document.querySelector('.member-select .ant-select-selector');
    selector?.dispatchEvent(new MouseEvent('mousedown', { bubbles: true, button: 0 }));
  });
  await page.waitForTimeout(300);
  await page.evaluate(() => {
    const modal = document.querySelector('.ant-modal');
    if (modal instanceof HTMLElement) {
      modal.style.transform = '';
    }
  });

  await expect(
    page.locator('.ant-select-dropdown').getByText('Alice · alice@example.com'),
  ).toBeVisible();
});

test('loads the admin pages without runtime errors', async ({ page }) => {
  const pageErrors: string[] = [];
  page.on('pageerror', (error) => pageErrors.push(error.message));

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/users', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ users: [admin] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/groups', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ groups: [{ id: 'group-1', name: 'platform-admins' }] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'cluster-1',
            name: 'prod-eu',
            access_mode: 'direct',
            disabled: false,
            validation_state: 'Ready',
            rbac_state: 'Applied',
            rbac_message: '',
            has_tunnel_prefix: false,
            has_tunnel_password: false,
            has_tunnel_ca: false,
            has_direct_ca: true,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/audit', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ events: [] }),
    });
  });

  for (const [path, heading] of [
    ['/#/admin/users', 'Users'],
    ['/#/admin/groups', 'Groups'],
    ['/#/admin/policies', 'Policies'],
    ['/#/admin/clusters', 'Clusters'],
    ['/#/admin/audit', 'Audit'],
  ]) {
    await page.goto(path);
    await expect(page.getByRole('heading', { name: heading, exact: true })).toBeVisible();
  }

  expect(pageErrors).toEqual([]);
});

test('shows an orphaned kubeconfig with Delete only', async ({ page }) => {
  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/me/access', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [],
        orphaned_clusters: [
          {
            ...cluster,
            has_access: false,
            can_create: false,
            grants: [],
            kubeconfigs: [{ ...kubeconfig, status: 'Expired' }],
          },
        ],
      }),
    });
  });

  await page.goto('/');
  await expect(page.getByText('No current access').first()).toBeVisible();
  await expect(page.getByRole('button', { name: 'Create kubeconfig' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Download' })).toBeDisabled();
  await expect(page.getByRole('button', { name: 'Delete' })).toBeVisible();
});

test('marks SSO-linked accounts and pre-creates users without a password', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(window, '__K8S_ACCESS_OIDC_ENABLED__', {
      configurable: true,
      get: () => 'true',
      set: () => undefined,
    });
  });

  let createdBody: Record<string, unknown> | undefined;
  const oidcAdmin = { ...admin, sso_linked: true };
  const localOnly = {
    id: 'user-local',
    email: 'admin@k8s-access.local',
    display_name: 'Local Admin',
    enabled: true,
    is_admin: true,
    must_change_password: false,
    sso_linked: false,
  };

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ user: oidcAdmin, groups: [], auth_method: 'oidc' }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/users', async (route) => {
    if (route.request().method() === 'POST') {
      createdBody = route.request().postDataJSON() as Record<string, unknown>;
      await route.fulfill({
        status: 201,
        contentType: 'application/json',
        body: JSON.stringify({
          id: 'user-new',
          email: 'new@example.com',
          display_name: 'New User',
          enabled: true,
          is_admin: false,
          must_change_password: false,
          sso_linked: false,
        }),
      });
      return;
    }
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ users: [oidcAdmin, localOnly] }),
    });
  });

  await page.goto('/#/admin/users');
  await expect(page.getByRole('columnheader', { name: 'Authentication' })).toBeVisible();
  await expect(page.getByText('SSO linked')).toBeVisible();
  await expect(page.getByText('Local only')).toBeVisible();
  await expect(page.getByRole('columnheader', { name: 'Password' })).toHaveCount(0);
  await expect(page.getByRole('columnheader', { name: 'Role' })).toHaveCount(0);
  await expect(page.getByRole('button', { name: 'Reset password' })).toHaveCount(0);

  await page.getByRole('button', { name: 'Add user' }).click();
  const dialog = page.getByRole('dialog', { name: 'Add user' });
  await expect(dialog).toBeVisible();
  await expect(dialog.getByLabel('Temporary password')).toHaveCount(0);
  await expect(dialog.getByText('Linked by email on first SSO login')).toBeVisible();
  await dialog.getByLabel('Email').fill('new@example.com');
  await dialog.getByRole('button', { name: 'Add user' }).click();

  await expect.poll(() => createdBody).toBeTruthy();
  expect(createdBody).toMatchObject({ email: 'new@example.com' });
  expect(createdBody).not.toHaveProperty('password');
});

test('shows the RBAC failure reason on degraded clusters', async ({ page }) => {
  const reason = [
    'apply RoleBinding AI/k8s-access-b2a2780f4e-execute: namespace "AI" does not exist',
    'apply RoleBinding AI/k8s-access-b2a2780f4e-read: namespace "AI" does not exist',
  ].join('\n');
  let clustersURL = '';

  await page.route('**/k8s-access/api/v1/me', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        user: admin,
        groups: ['platform-admins'],
        auth_method: 'local',
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/clusters', async (route) => {
    clustersURL = route.request().url();
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        clusters: [
          {
            id: 'cluster-degraded',
            name: 'baize-prod',
            access_mode: 'direct',
            disabled: false,
            validation_state: 'Ready',
            rbac_state: 'Degraded',
            rbac_message: reason,
            rbac_synced_at: '2026-12-02T03:00:00Z',
            has_tunnel_prefix: false,
            has_tunnel_password: false,
            has_tunnel_ca: false,
            has_direct_ca: true,
          },
          {
            id: 'cluster-empty',
            name: 'next-qa',
            access_mode: 'direct',
            disabled: false,
            validation_state: 'Ready',
            rbac_state: 'Degraded',
            rbac_message: '',
            has_tunnel_prefix: false,
            has_tunnel_password: false,
            has_tunnel_ca: false,
            has_direct_ca: true,
          },
        ],
      }),
    });
  });
  await page.route('**/k8s-access/api/v1/admin/policies', async (route) => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({ policies: [] }),
    });
  });

  await page.goto('/#/admin/clusters');
  await expect(page.getByRole('heading', { name: 'Clusters', exact: true })).toBeVisible();

  const message = page.locator('.rbac-message');
  await expect(message).toHaveCount(1);
  await expect(message).toContainText('namespace "AI" does not exist');
  await expect(message).toHaveCSS('white-space', 'pre-wrap');

  const emptyRow = page.locator('tr', { hasText: 'next-qa' });
  await expect(emptyRow.getByText('Degraded', { exact: true })).toBeVisible();

  expect(clustersURL).toBe('http://127.0.0.1:4173/k8s-access/api/v1/admin/clusters');

  await message.hover();
  const tooltip = page.getByRole('tooltip');
  await expect(tooltip).toContainText('namespace "AI" does not exist');
  await expect(tooltip).toContainText('last synced');
  await expect(tooltip.locator('span')).toHaveCSS('white-space', 'pre-wrap');
});
