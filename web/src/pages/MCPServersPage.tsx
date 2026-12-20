import { useCallback, useEffect, useState } from 'react';
import { Alert, Button, Card, Popconfirm, Space, Spin, Switch, Table, Tag, message } from 'antd';
import { PlusOutlined } from '@ant-design/icons';
import {
  ApiError,
  deleteAdminMCPServer,
  fetchAdminMCPServers,
  testAdminMCPServer,
  updateAdminMCPSettings,
  type AdminMCPServer,
} from '../api';
import PageHeader from '../components/PageHeader';
import { useT } from '../i18n';
import MCPAddModal from './MCPAddModal';

interface MCPServersPageProps {
  onSessionExpired: () => void;
}

function ClusterSummary({ row }: { row: AdminMCPServer }) {
  const t = useT();
  if (row.global) {
    return (
      <div className="mcp-clusters">
        <span className="mcp-cluster-line">{t.mcp.allClusters}</span>
        {row.overrides
          .filter((override) => !override.included)
          .map((override) => (
            <span key={override.id} className="mcp-cluster-line muted">
              {t.mcp.overrideOff(override.name)}
            </span>
          ))}
      </div>
    );
  }
  const picked = row.overrides.filter((override) => override.included);
  if (picked.length === 0) {
    return <span className="muted small">{t.mcp.notPicked}</span>;
  }
  return (
    <div className="mcp-clusters">
      {picked.map((override) => (
        <span key={override.id} className="mcp-cluster-line">
          {t.mcp.overridePicked(override.name)}
        </span>
      ))}
    </div>
  );
}

/** Admin page listing every MCP server with inline Enabled/Global switches. */
export default function MCPServersPage({ onSessionExpired }: MCPServersPageProps) {
  const t = useT();
  const [servers, setServers] = useState<AdminMCPServer[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [addOpen, setAddOpen] = useState(false);
  const [testingId, setTestingId] = useState('');

  const load = useCallback(async () => {
    try {
      const response = await fetchAdminMCPServers();
      setServers(response.servers ?? []);
      setError('');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setError(err instanceof Error ? err.message : t.mcp.loadFailed);
    } finally {
      setLoading(false);
    }
    // Load once; a language switch must not refetch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [onSessionExpired]);

  useEffect(() => {
    void load();
  }, [load]);

  const toggle = async (row: AdminMCPServer, field: 'enabled' | 'global', next: boolean) => {
    const settings = {
      enabled: field === 'enabled' ? next : row.enabled,
      global: field === 'global' ? next : row.global,
      auto_run: row.auto_run,
    };
    const previous = { enabled: row.enabled, global: row.global, auto_run: row.auto_run };
    setServers((current) =>
      current.map((item) => (item.id === row.id ? { ...item, ...settings } : item)),
    );
    try {
      const response = await updateAdminMCPSettings(row.id, settings);
      setServers((current) =>
        current.map((item) => (item.id === row.id ? response.server : item)),
      );
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setServers((current) =>
        current.map((item) => (item.id === row.id ? { ...item, ...previous } : item)),
      );
      message.error(err instanceof Error ? err.message : t.mcp.saveFailed);
    }
  };

  const testRow = async (row: AdminMCPServer) => {
    setTestingId(row.id);
    try {
      const response = await testAdminMCPServer({ id: row.id, url: row.url });
      message.success(t.mcp.testOk(response.tools.length));
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      message.error(err instanceof Error ? err.message : t.mcp.testFailed);
    } finally {
      setTestingId('');
    }
  };

  const remove = async (row: AdminMCPServer) => {
    try {
      await deleteAdminMCPServer(row.id);
      message.success(t.mcp.deleted);
      await load();
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      message.error(err instanceof Error ? err.message : t.mcp.saveFailed);
    }
  };

  const created = (server: AdminMCPServer) => {
    message.success(t.mcp.created);
    setAddOpen(false);
    setServers((current) => [...current, server].sort((a, b) => a.name.localeCompare(b.name)));
  };

  const columns = [
    {
      title: t.mcp.colServer,
      key: 'server',
      render: (_: unknown, row: AdminMCPServer) => (
        <div className="mcp-cell">
          <div className="mcp-name-row">
            <button
              type="button"
              className="mcp-link"
              onClick={() => {
                window.location.hash = `#/settings/mcp-servers/${row.id}`;
              }}
            >
              {row.name}
            </button>
          </div>
          {row.description ? <div className="mcp-row-desc">{row.description}</div> : null}
          <div className="mcp-row-url">{row.url}</div>
        </div>
      ),
    },
    {
      title: t.mcp.colTools,
      key: 'tools',
      render: (_: unknown, row: AdminMCPServer) => <span>{t.mcp.toolsCount(row.tools.length)}</span>,
    },
    {
      title: t.mcp.colToolCalls,
      key: 'tool-calls',
      render: (_: unknown, row: AdminMCPServer) =>
        row.auto_run ? (
          <Tag color="gold">{t.mcp.tagAutoRun}</Tag>
        ) : (
          <Tag color="blue">{t.mcp.tagAsksFirst}</Tag>
        ),
    },
    {
      title: t.mcp.colEnabled,
      key: 'enabled',
      render: (_: unknown, row: AdminMCPServer) => (
        <Space size={8}>
          <Switch
            size="small"
            checked={row.enabled}
            aria-label={t.mcp.toggleEnabled(row.name)}
            onChange={(checked) => void toggle(row, 'enabled', checked)}
          />
          <span className="mcp-switch-label">{row.enabled ? t.mcp.on : t.mcp.off}</span>
        </Space>
      ),
    },
    {
      title: t.mcp.colGlobal,
      key: 'global',
      render: (_: unknown, row: AdminMCPServer) => (
        <Space size={8}>
          <Switch
            size="small"
            checked={row.global}
            aria-label={t.mcp.toggleGlobal(row.name)}
            onChange={(checked) => void toggle(row, 'global', checked)}
          />
          <span className="mcp-switch-label">{row.global ? t.mcp.on : t.mcp.off}</span>
        </Space>
      ),
    },
    {
      title: t.mcp.colClusters,
      key: 'clusters',
      render: (_: unknown, row: AdminMCPServer) => <ClusterSummary row={row} />,
    },
    {
      title: '',
      key: 'actions',
      align: 'right' as const,
      render: (_: unknown, row: AdminMCPServer) => (
        <Space size={4}>
          <Button
            type="link"
            size="small"
            onClick={() => {
              window.location.hash = `#/settings/mcp-servers/${row.id}`;
            }}
          >
            {t.mcp.open}
          </Button>
          <Button
            type="link"
            size="small"
            loading={testingId === row.id}
            onClick={() => void testRow(row)}
          >
            {t.mcp.test}
          </Button>
          <Popconfirm
            title={t.mcp.deleteTitle(row.name)}
            description={t.mcp.deleteDescription}
            okText={t.common.delete}
            cancelText={t.common.cancel}
            okButtonProps={{ danger: true }}
            onConfirm={() => void remove(row)}
          >
            <Button type="link" size="small" danger>
              {t.mcp.delete}
            </Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <>
      <PageHeader
        kicker={t.nav.settings}
        title={t.nav.mcpServers}
        subtitle={t.mcp.subtitle}
        extra={
          <Button type="primary" icon={<PlusOutlined />} onClick={() => setAddOpen(true)}>
            {t.mcp.add}
          </Button>
        }
      />
      {loading ? (
        <div className="centered-loading">
          <Spin />
        </div>
      ) : error ? (
        <Alert type="error" showIcon message={error} />
      ) : (
        <>
          <Card>
            <Table<AdminMCPServer>
              rowKey="id"
              dataSource={servers}
              columns={columns}
              pagination={false}
              locale={{ emptyText: t.mcp.empty }}
              rowClassName={(row) => (row.enabled ? '' : 'mcp-row-off')}
            />
          </Card>
          <p className="mcp-footer-hint">{t.mcp.footerHint}</p>
        </>
      )}
      <MCPAddModal
        open={addOpen}
        onCancel={() => setAddOpen(false)}
        onCreated={created}
        onSessionExpired={onSessionExpired}
      />
    </>
  );
}
