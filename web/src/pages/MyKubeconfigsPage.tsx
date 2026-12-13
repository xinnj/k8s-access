import { useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Empty,
  Popconfirm,
  Spin,
  Table,
  Tag,
  message,
} from 'antd';
import { DeleteOutlined, ReloadOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import PageHeader from '../components/PageHeader';
import {
  ApiError,
  deleteKubeconfig,
  fetchAccess,
  fetchConsoleStatus,
  type AccessResponse,
  type ClusterAccess,
  type ConsoleStatus,
  type KubeconfigMetadata,
} from '../api';

interface MyKubeconfigsPageProps {
  onSessionExpired: () => void;
  /** Admins get the Settings → AI provider link when the console is unavailable. */
  isAdmin?: boolean;
}

/**
 * Cleanup for kubeconfigs whose cluster cannot open a workspace: disabled clusters and
 * clusters the user no longer has a grant on. There is no create or download here; each
 * cluster's Access tab owns those.
 */
export default function MyKubeconfigsPage({
  onSessionExpired,
  isAdmin = false,
}: MyKubeconfigsPageProps) {
  const [data, setData] = useState<AccessResponse | null>(null);
  const [status, setStatus] = useState<ConsoleStatus | null>(null);
  const [loading, setLoading] = useState(true);

  const handleError = (err: unknown) => {
    if (err instanceof ApiError && err.status === 401) {
      onSessionExpired();
      return;
    }
    message.error(err instanceof Error ? err.message : 'request failed');
  };

  const load = async () => {
    setLoading(true);
    try {
      const [access, consoleStatus] = await Promise.all([
        fetchAccess(),
        fetchConsoleStatus().catch(() => null),
      ]);
      setData(access);
      setStatus(consoleStatus);
    } catch (err) {
      handleError(err);
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const remove = async (kubeconfig: KubeconfigMetadata) => {
    try {
      await deleteKubeconfig(kubeconfig.id);
      message.success(
        `${kubeconfig.label || 'Kubeconfig'} deleted. It stops working immediately.`,
      );
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const disabledClusters = (data?.clusters ?? []).filter(
    (cluster) => cluster.has_access && cluster.disabled,
  );
  const accessibleClusters = (data?.clusters ?? []).filter(
    (cluster) => cluster.has_access && !cluster.disabled,
  );
  const orphanedClusters = data?.orphaned_clusters ?? [];
  const consoleMissing = status !== null && !status.console_available;

  return (
    <div className="my-kubeconfigs-page">
      <PageHeader
        kicker="Workspace"
        title="My kubeconfigs"
        subtitle="Clean up kubeconfigs for clusters you cannot open. Deleting one makes it stop working immediately."
        extra={
          <Button icon={<ReloadOutlined />} onClick={() => void load()}>
            Refresh
          </Button>
        }
      />
      {loading ? (
        <div className="centered-loading">
          <Spin />
        </div>
      ) : !data ? (
        <Empty description="Could not load your kubeconfigs." />
      ) : (
        <div className="my-kubeconfigs">
          {consoleMissing ? (
            <Alert
              type="info"
              showIcon
              message="The cluster console is not configured"
              description={
                isAdmin ? (
                  <>
                    Configure the executor and gateway before commands can run.{' '}
                    <a href="#/settings/ai-provider">Configure the AI provider</a>
                  </>
                ) : (
                  'An administrator must configure the executor and gateway before commands can run.'
                )
              }
            />
          ) : null}

          {disabledClusters.length === 0 && orphanedClusters.length === 0 ? (
            <Alert
              type="info"
              showIcon
              message={
                accessibleClusters.length === 0 ? 'No cluster access yet' : 'Nothing to clean up'
              }
              description={
                accessibleClusters.length === 0
                  ? 'Ask an administrator to add you to a group with a cluster grant.'
                  : "You have no disabled or orphaned kubeconfigs. Manage active kubeconfigs from each cluster's Access tab."
              }
            />
          ) : null}

          {disabledClusters.length > 0 ? (
            <section>
              <div className="section-heading">
                <h2>Disabled clusters</h2>
                <span>Their kubeconfigs no longer work; delete them when no longer needed</span>
              </div>
              <div className="cluster-stack">
                {disabledClusters.map((cluster) => (
                  <CleanupCard
                    key={cluster.id}
                    cluster={cluster}
                    warningMessage="This cluster is disabled"
                    warningText="Existing kubeconfigs no longer work; delete them when no longer needed."
                    onDelete={(kubeconfig) => void remove(kubeconfig)}
                  />
                ))}
              </div>
            </section>
          ) : null}

          {orphanedClusters.length > 0 ? (
            <section>
              <div className="section-heading">
                <h2>No current access</h2>
                <span>Existing kubeconfigs are inactive; delete them when no longer needed</span>
              </div>
              <div className="cluster-stack">
                {orphanedClusters.map((cluster) => (
                  <CleanupCard
                    key={cluster.id}
                    cluster={cluster}
                    warningMessage="No current access"
                    warningText="You no longer have a grant on this cluster. Existing kubeconfigs no longer work; delete them when no longer needed."
                    onDelete={(kubeconfig) => void remove(kubeconfig)}
                  />
                ))}
              </div>
            </section>
          ) : null}
        </div>
      )}
    </div>
  );
}

interface CleanupCardProps {
  cluster: ClusterAccess;
  warningMessage: string;
  warningText: string;
  onDelete: (kubeconfig: KubeconfigMetadata) => void;
}

function CleanupCard({ cluster, warningMessage, warningText, onDelete }: CleanupCardProps) {
  const columns: ColumnsType<KubeconfigMetadata> = [
    {
      title: 'Kubeconfig',
      dataIndex: 'label',
      render: (value: string) =>
        value ? <span className="strong">{value}</span> : <span className="muted">no label</span>,
    },
    {
      title: 'Created',
      dataIndex: 'created_at',
      render: (value: string) => formatDate(value),
    },
    {
      title: 'Last used',
      dataIndex: 'last_used_at',
      render: (value?: string) => (value ? formatDate(value) : 'Never'),
    },
    {
      title: 'Expires',
      dataIndex: 'expires_at',
      render: (value?: string) => (value ? formatDate(value) : 'Never'),
    },
    {
      title: 'Status',
      dataIndex: 'status',
      render: (value: string) => (
        <Tag color={value === 'Active' ? 'green' : 'default'}>{value}</Tag>
      ),
    },
    {
      title: '',
      key: 'actions',
      align: 'right',
      render: (_: unknown, record) => (
        <div className="row-actions">
          <Popconfirm
            title="Delete kubeconfig"
            description="It stops working immediately. This cannot be undone."
            okText="Delete"
            okButtonProps={{ danger: true }}
            onConfirm={() => onDelete(record)}
          >
            <Button size="small" danger icon={<DeleteOutlined />}>
              Delete
            </Button>
          </Popconfirm>
        </div>
      ),
    },
  ];

  return (
    <Card
      className="cluster-card cluster-orphan"
      title={
        <div className="cluster-title">
          <div className="cluster-title-main">
            <span className="cluster-name">{cluster.name}</span>
            {cluster.description ? (
              <span className="cluster-description muted">{cluster.description}</span>
            ) : null}
          </div>
          <Tag color={cluster.access_mode === 'tunnel' ? 'cyan' : 'blue'}>
            {cluster.access_mode}
          </Tag>
          <Tag color={cluster.validation_state === 'Ready' ? 'green' : 'gold'}>
            {cluster.validation_state}
          </Tag>
          {cluster.disabled ? <Tag>Disabled</Tag> : null}
        </div>
      }
    >
      <Alert
        type="warning"
        showIcon
        className="cluster-alert"
        message={warningMessage}
        description={warningText}
      />
      <div className="cluster-kubeconfigs">
        <div className="cluster-label">Kubeconfigs</div>
        <Table
          size="small"
          rowKey="id"
          columns={columns}
          dataSource={cluster.kubeconfigs}
          pagination={false}
          locale={{ emptyText: 'No kubeconfigs.' }}
          scroll={{ x: true }}
        />
      </div>
    </Card>
  );
}

function formatDate(value: string): string {
  return new Date(value).toLocaleString();
}
