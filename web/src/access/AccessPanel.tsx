import { useState } from 'react';
import {
  Button,
  Card,
  Form,
  Input,
  Modal,
  Popconfirm,
  Select,
  Table,
  Tag,
  message,
} from 'antd';
import type { ColumnsType } from 'antd/es/table';
import {
  CopyOutlined,
  DeleteOutlined,
  DownloadOutlined,
  PlusOutlined,
  ReloadOutlined,
} from '@ant-design/icons';
import ProfileTag from '../components/ProfileTag';
import {
  ApiError,
  copyText,
  createKubeconfig,
  deleteKubeconfig,
  downloadKubeconfig,
  downloadText,
  kubeconfigFilename,
  type ClusterAccess,
  type KubeconfigMetadata,
  type KubeconfigResult,
} from '../api';
import ClusterStatus from './ClusterStatus';

interface AccessPanelProps {
  cluster: ClusterAccess;
  onSessionExpired: () => void;
  onChange?: () => void;
}

interface ResultState {
  result: KubeconfigResult;
  filename: string;
}

function formatDate(value: string): string {
  return new Date(value).toLocaleString();
}

export default function AccessPanel({ cluster, onSessionExpired, onChange }: AccessPanelProps) {
  const [createOpen, setCreateOpen] = useState(false);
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

  const openCreate = () => {
    form.setFieldsValue({ label: '', expiry: 'never' });
    setCreateOpen(true);
  };

  const submitCreate = async () => {
    const values = await form.validateFields();
    const days = values.expiry === '30' ? 30 : values.expiry === '90' ? 90 : 0;
    const expiresAt = days
      ? new Date(Date.now() + days * 24 * 60 * 60 * 1000).toISOString()
      : undefined;
    setCreating(true);
    try {
      const created = await createKubeconfig(
        cluster.id,
        values.label?.trim() || '',
        expiresAt,
      );
      setResult({
        result: created,
        filename: kubeconfigFilename(cluster.name, created.kubeconfig.label),
      });
      setCreateOpen(false);
      form.resetFields();
      onChange?.();
    } catch (err) {
      handleError(err);
    } finally {
      setCreating(false);
    }
  };

  const downloadExisting = async (kubeconfig: KubeconfigMetadata) => {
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
      onChange?.();
    } catch (err) {
      handleError(err);
    }
  };

  const columns: ColumnsType<KubeconfigMetadata> = [
    {
      title: 'Kubeconfig',
      dataIndex: 'label',
      render: (value: string) =>
        value ? <span className="strong">{value}</span> : <span className="muted">no label</span>,
    },
    { title: 'Created', dataIndex: 'created_at', render: formatDate },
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
            onClick={() => void downloadExisting(record)}
          >
            Download
          </Button>
          <Popconfirm
            title="Delete kubeconfig"
            description="It stops working immediately. This cannot be undone."
            okText="Delete"
            okButtonProps={{ danger: true }}
            onConfirm={() => void remove(record)}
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
    <div className="access-panel">
      <div className="access-panel-head">
        <ClusterStatus
          validationState={cluster.validation_state}
          accessMode={cluster.access_mode}
          disabled={cluster.disabled}
        />
        {onChange ? (
          <Button icon={<ReloadOutlined />} onClick={onChange}>
            Refresh
          </Button>
        ) : null}
      </div>

      <Card className="access-card" title="Your access" styles={{ body: { padding: 0 } }}>
        {cluster.grants.length === 0 ? (
          <span className="muted">No grants on this cluster.</span>
        ) : (
          <div className="cluster-grants">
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
      </Card>

      <Card
        className="access-card"
        title="Kubeconfigs"
        extra={
          <Button
            type="primary"
            icon={<PlusOutlined />}
            disabled={!cluster.can_create}
            onClick={openCreate}
          >
            Create kubeconfig
          </Button>
        }
      >
        <Table
          size="small"
          rowKey="id"
          columns={columns}
          dataSource={cluster.kubeconfigs}
          pagination={false}
          locale={{ emptyText: 'No kubeconfigs yet. Create one for this cluster.' }}
          scroll={{ x: true }}
        />
      </Card>

      <Modal
        title={`Create kubeconfig for ${cluster.name}`}
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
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
    </div>
  );
}
