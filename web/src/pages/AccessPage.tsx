import { useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Empty,
  Form,
  Input,
  Modal,
  Popconfirm,
  Select,
  Spin,
  Table,
  Tag,
  message,
} from 'antd';
import {
  CopyOutlined,
  DeleteOutlined,
  DownloadOutlined,
  PlusOutlined,
  ReloadOutlined,
} from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import PageHeader from '../components/PageHeader';
import ProfileTag from '../components/ProfileTag';
import {
  ApiError,
  copyText,
  createKubeconfig,
  deleteKubeconfig,
  downloadKubeconfig,
  downloadText,
  fetchAccess,
  kubeconfigFilename,
  type AccessResponse,
  type ClusterAccess,
  type KubeconfigMetadata,
  type KubeconfigResult,
} from '../api';

interface AccessPageProps {
  onSessionExpired: () => void;
}

interface ResultState {
  result: KubeconfigResult;
  filename: string;
}

export default function AccessPage({ onSessionExpired }: AccessPageProps) {
  const [data, setData] = useState<AccessResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [createFor, setCreateFor] = useState<ClusterAccess | null>(null);
  const [creating, setCreating] = useState(false);
  const [result, setResult] = useState<ResultState | null>(null);
  const [form] = Form.useForm();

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
      setData(await fetchAccess());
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

  const openCreate = (cluster: ClusterAccess) => {
    form.setFieldsValue({ label: '', expiry: 'never' });
    setCreateFor(cluster);
  };

  const submitCreate = async () => {
    if (!createFor) return;
    const values = await form.validateFields();
    const days = values.expiry === '30' ? 30 : values.expiry === '90' ? 90 : 0;
    const expiresAt = days
      ? new Date(Date.now() + days * 24 * 60 * 60 * 1000).toISOString()
      : undefined;
    setCreating(true);
    try {
      const created = await createKubeconfig(createFor.id, values.label?.trim() || '', expiresAt);
      setResult({
        result: created,
        filename: kubeconfigFilename(createFor.name, created.kubeconfig.label),
      });
      setCreateFor(null);
      form.resetFields();
      await load();
    } catch (err) {
      handleError(err);
    } finally {
      setCreating(false);
    }
  };

  const downloadExisting = async (cluster: ClusterAccess, kubeconfig: KubeconfigMetadata) => {
    try {
      const downloaded = await downloadKubeconfig(kubeconfig.id);
      setResult({
        result: downloaded,
        filename: kubeconfigFilename(cluster.name, downloaded.kubeconfig.label),
      });
    } catch (err) {
      handleError(err);
    }
  };

  const remove = async (kubeconfig: KubeconfigMetadata) => {
    try {
      await deleteKubeconfig(kubeconfig.id);
      message.success(`${kubeconfig.label || 'Kubeconfig'} deleted. It stops working immediately.`);
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  return (
    <>
      <PageHeader
        kicker="Workspace"
        title="My access"
        subtitle="Your clusters, grants and kubeconfigs in one place. Download a kubeconfig again or delete it to invalidate it immediately."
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
        <Empty description="Could not load your access." />
      ) : (
        <>
          {data.clusters.length === 0 ? (
            <Alert
              type="info"
              showIcon
              message="No cluster access yet"
              description="Ask an administrator to add you to a group with a cluster grant."
            />
          ) : (
            <div className="cluster-stack">
              {data.clusters.map((cluster) => (
                <ClusterCard
                  key={cluster.id}
                  cluster={cluster}
                  onCreate={() => openCreate(cluster)}
                  onDownload={(kubeconfig) => void downloadExisting(cluster, kubeconfig)}
                  onDelete={(kubeconfig) => void remove(kubeconfig)}
                />
              ))}
            </div>
          )}
          {data.orphaned_clusters.length > 0 ? (
            <>
              <div className="section-heading">
                <h2>No current access</h2>
                <span>Existing kubeconfigs are inactive; delete them when no longer needed</span>
              </div>
              <div className="cluster-stack">
                {data.orphaned_clusters.map((cluster) => (
                  <ClusterCard
                    key={cluster.id}
                    cluster={cluster}
                    orphaned
                    onCreate={() => undefined}
                    onDownload={() => undefined}
                    onDelete={(kubeconfig) => void remove(kubeconfig)}
                  />
                ))}
              </div>
            </>
          ) : null}
        </>
      )}

      <Modal
        title={createFor ? `Create kubeconfig for ${createFor.name}` : 'Create kubeconfig'}
        open={Boolean(createFor)}
        onCancel={() => setCreateFor(null)}
        onOk={() => void submitCreate()}
        confirmLoading={creating}
        okText="Create kubeconfig"
        destroyOnClose
      >
        <Form form={form} layout="vertical" requiredMark={false}>
          <Form.Item
            label="Label (optional)"
            name="label"
            extra="Used in the downloaded file name. Leave blank for <cluster>.yaml."
          >
            <Input placeholder="e.g. laptop" />
          </Form.Item>
          <Form.Item label="Expiry" name="expiry">
            <Select
              options={[
                { value: 'never', label: 'Never' },
                { value: '30', label: '30 days' },
                { value: '90', label: '90 days' },
              ]}
            />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={result ? `Kubeconfig: ${result.result.kubeconfig.label || 'no label'}` : 'Kubeconfig'}
        open={Boolean(result)}
        onCancel={() => setResult(null)}
        width={760}
        footer={
          result ? (
            <>
              <Button
                type="primary"
                icon={<DownloadOutlined />}
                onClick={() => downloadText(result.filename, result.result.yaml)}
              >
                Download
              </Button>
              <Button
                icon={<CopyOutlined />}
                onClick={() => {
                  void copyText(result.result.yaml).then(() =>
                    message.success('Copied to clipboard.'),
                  );
                }}
              >
                Copy YAML
              </Button>
              <Button onClick={() => setResult(null)}>Done</Button>
            </>
          ) : null
        }
      >
        {result ? <pre className="kubeconfig-preview">{result.result.yaml}</pre> : null}
      </Modal>
    </>
  );
}

interface ClusterCardProps {
  cluster: ClusterAccess;
  orphaned?: boolean;
  onCreate: () => void;
  onDownload: (kubeconfig: KubeconfigMetadata) => void;
  onDelete: (kubeconfig: KubeconfigMetadata) => void;
}

function ClusterCard({ cluster, orphaned, onCreate, onDownload, onDelete }: ClusterCardProps) {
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
          <Button
            size="small"
            icon={<DownloadOutlined />}
            disabled={record.status !== 'Active' || !cluster.has_access}
            onClick={() => onDownload(record)}
          >
            Download
          </Button>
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
      className={`cluster-card${orphaned ? ' cluster-orphan' : ''}`}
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
      extra={
        !orphaned ? (
          <Button
            type="primary"
            size="small"
            icon={<PlusOutlined />}
            disabled={!cluster.can_create}
            onClick={onCreate}
          >
            Create kubeconfig
          </Button>
        ) : null
      }
    >
      {orphaned ? (
        <Alert
          type="warning"
          showIcon
          className="cluster-alert"
          message="No current access"
          description="You no longer have a grant on this cluster. Existing kubeconfigs no longer work; delete them when no longer needed."
        />
      ) : (
        <div className="cluster-grants">
          <div className="cluster-label">Your access</div>
          <div className="grant-head">
            <span>Profile</span>
            <span>Namespaces</span>
            <span>Group</span>
          </div>
          {cluster.grants.map((grant, index) => (
            <div className="grant-row" key={`${grant.group}-${grant.profile}-${index}`}>
              <ProfileTag profile={grant.profile} />
              <span className="grant-namespaces">
                {grant.namespaces.map((namespace) => (
                  <Tag key={namespace} className="namespace-tag">
                    {namespace === '*' ? 'all namespaces' : namespace}
                  </Tag>
                ))}
              </span>
              <span className="grant-via">{grant.group}</span>
            </div>
          ))}
        </div>
      )}
      <div className="cluster-kubeconfigs">
        <div className="cluster-label">Kubeconfigs</div>
        <Table
          size="small"
          rowKey="id"
          columns={columns}
          dataSource={cluster.kubeconfigs}
          pagination={false}
          locale={{ emptyText: 'No kubeconfigs yet. Create one for this cluster.' }}
          scroll={{ x: true }}
        />
      </div>
    </Card>
  );
}

function formatDate(value: string): string {
  return new Date(value).toLocaleString();
}
