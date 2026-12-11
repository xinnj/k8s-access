import { useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Form,
  Input,
  Modal,
  Popconfirm,
  Radio,
  Space,
  Table,
  Tag,
  Tooltip,
  message,
} from 'antd';
import { PlusOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import PageHeader from '../components/PageHeader';
import LogSourceModal from './LogSourceModal';
import { ApiError, api, copyText, type Cluster, type Policy } from '../api';

interface ClustersPageProps {
  onSessionExpired: () => void;
}

interface CredentialScript {
  script: string;
  script_hash?: string;
}

type ScriptMode = 'bootstrap' | 'rotate' | 'cleanup';

const scriptEndpoints: Record<ScriptMode, string> = {
  bootstrap: 'bootstrap-script',
  rotate: 'rotate-script',
  cleanup: 'cleanup-script',
};

export default function ClustersPage({ onSessionExpired }: ClustersPageProps) {
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [grantCounts, setGrantCounts] = useState<Record<string, number>>({});
  const [loading, setLoading] = useState(true);
  const [creating, setCreating] = useState(false);
  const [scriptFor, setScriptFor] = useState<Cluster | null>(null);
  const [scriptMode, setScriptMode] = useState<ScriptMode>('bootstrap');
  const [credentialScript, setCredentialScript] = useState<CredentialScript | null>(null);
  const [scriptLoading, setScriptLoading] = useState(false);
  const [scriptResult, setScriptResult] = useState('');
  const [submittingScript, setSubmittingScript] = useState(false);
  const [editingConnection, setEditingConnection] = useState<Cluster | null>(null);
  const [savingConnection, setSavingConnection] = useState(false);
  const [editingDescription, setEditingDescription] = useState<Cluster | null>(null);
  const [savingDescription, setSavingDescription] = useState(false);
  const [logsFor, setLogsFor] = useState<Cluster | null>(null);
  const [form] = Form.useForm();
  const [connectionForm] = Form.useForm();
  const [descriptionForm] = Form.useForm();
  const accessMode = Form.useWatch('access_mode', form) || 'tunnel';

  const handleError = (err: unknown) => {
    if (err instanceof ApiError && err.status === 401) {
      onSessionExpired();
      return;
    }
    message.error(err instanceof Error ? err.message : 'request failed');
  };

  const load = async (showLoading = true) => {
    if (showLoading) setLoading(true);
    try {
      const [clusterResponse, policyResponse] = await Promise.all([
        api<{ clusters: Cluster[] }>('/api/v1/admin/clusters'),
        api<{ policies: Policy[] }>('/api/v1/admin/policies'),
      ]);
      setClusters(clusterResponse.clusters);
      const counts: Record<string, number> = {};
      for (const policy of policyResponse.policies) {
        counts[policy.cluster_id] = (counts[policy.cluster_id] ?? 0) + 1;
      }
      setGrantCounts(counts);
    } catch (err) {
      handleError(err);
    } finally {
      if (showLoading) setLoading(false);
    }
  };

  useEffect(() => {
    void load();
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // The reconciler applies RBAC asynchronously after bootstrap. Keep the table
  // current while it is working instead of requiring a manual reload.
  useEffect(() => {
    if (loading) return;
    const waitingForRBAC = clusters.some(
      (cluster) => cluster.validation_state === 'Ready' && cluster.rbac_state === 'Pending',
    );
    if (!waitingForRBAC) return;
    const timer = window.setTimeout(() => {
      void load(false);
    }, 3000);
    return () => window.clearTimeout(timer);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [clusters, loading]);

  const openCreate = () => {
    form.resetFields();
    form.setFieldsValue({
      access_mode: 'tunnel',
      tunnel_user: 'tunnel',
      tls_server_name: 'kubernetes',
    });
    setCreating(true);
  };

  const submitCreate = async () => {
    const values = await form.validateFields();
    try {
      await api<Cluster>('/api/v1/admin/clusters', {
        method: 'POST',
        body: JSON.stringify({
          name: values.name,
          description: values.description || '',
          access_mode: values.access_mode,
          tunnel_host: values.tunnel_host || '',
          tunnel_prefix: values.tunnel_prefix || '',
          tunnel_user: values.tunnel_user || '',
          tunnel_password: values.tunnel_password || '',
          tunnel_ca_pem: values.tunnel_ca_pem || '',
          direct_url: values.direct_url || '',
          tls_server_name: values.tls_server_name || '',
        }),
      });
      message.success('Cluster added. Run the bootstrap script to validate it.');
      setCreating(false);
      form.resetFields();
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const openEditConnection = (cluster: Cluster) => {
    setEditingConnection(cluster);
    connectionForm.setFieldsValue({
      direct_url: cluster.direct_url || '',
      tls_server_name: cluster.tls_server_name || '',
    });
  };

  const openEditDescription = (cluster: Cluster) => {
    setEditingDescription(cluster);
    descriptionForm.setFieldsValue({ description: cluster.description || '' });
  };

  const submitDescription = async () => {
    if (!editingDescription) return;
    const values = await descriptionForm.validateFields();
    setSavingDescription(true);
    try {
      await api<void>(`/api/v1/admin/clusters/${editingDescription.id}`, {
        method: 'PATCH',
        body: JSON.stringify({ description: values.description || '' }),
      });
      message.success('Description updated.');
      setEditingDescription(null);
      await load();
    } catch (err) {
      handleError(err);
    } finally {
      setSavingDescription(false);
    }
  };

  const submitConnection = async () => {
    if (!editingConnection) return;
    const values = await connectionForm.validateFields();
    setSavingConnection(true);
    try {
      await api<void>(`/api/v1/admin/clusters/${editingConnection.id}/connection`, {
        method: 'PATCH',
        body: JSON.stringify({
          direct_url: values.direct_url,
          tls_server_name: values.tls_server_name || '',
        }),
      });
      message.success('Connection updated. Run Bootstrap to validate it.');
      setEditingConnection(null);
      await load();
    } catch (err) {
      handleError(err);
    } finally {
      setSavingConnection(false);
    }
  };

  const openScript = async (cluster: Cluster, mode: ScriptMode) => {
    setScriptFor(cluster);
    setScriptMode(mode);
    setCredentialScript(null);
    setScriptResult('');
    setScriptLoading(true);
    try {
      setCredentialScript(
        await api<CredentialScript>(
          `/api/v1/admin/clusters/${cluster.id}/${scriptEndpoints[mode]}`,
        ),
      );
    } catch (err) {
      handleError(err);
    } finally {
      setScriptLoading(false);
    }
  };

  const submitScriptResult = async () => {
    if (!scriptFor) return;
    if (!scriptResult.trim()) {
      message.error('Paste the result line from the script.');
      return;
    }
    setSubmittingScript(true);
    try {
      await api<{ validation_state: string }>(
        `/api/v1/admin/clusters/${scriptFor.id}/bootstrap-result`,
        {
          method: 'POST',
          body: JSON.stringify({ result: scriptResult }),
        },
      );
      message.success(
        scriptMode === 'rotate'
          ? 'Credentials rotated and validated.'
          : 'Bootstrap validated. Credentials stored; RBAC is applying.',
      );
      setScriptFor(null);
      await load();
    } catch (err) {
      handleError(err);
    } finally {
      setSubmittingScript(false);
    }
  };

  const toggleCluster = async (cluster: Cluster) => {
    try {
      const action = cluster.disabled ? 'enable' : 'disable';
      await api<void>(`/api/v1/admin/clusters/${cluster.id}/${action}`, { method: 'POST' });
      message.success(`Cluster ${action}d.`);
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const columns: ColumnsType<Cluster> = [
    {
      title: 'Cluster',
      key: 'cluster',
      render: (_: unknown, cluster) => (
        <div className="cell-stack">
          <span className="strong">{cluster.name}</span>
          {cluster.description ? (
            <span className="muted small">{cluster.description}</span>
          ) : null}
          <span className="muted small">
            {cluster.access_mode === 'direct' ? cluster.direct_url : cluster.tunnel_host}
          </span>
        </div>
      ),
    },
    {
      title: 'Mode',
      dataIndex: 'access_mode',
      render: (value: string) => (
        <Tag color={value === 'tunnel' ? 'cyan' : 'blue'}>{value}</Tag>
      ),
    },
    {
      title: 'Validation',
      dataIndex: 'validation_state',
      render: (value: string) => (
        <Tag color={value === 'Ready' ? 'green' : value === 'Degraded' ? 'red' : 'gold'}>
          {value}
        </Tag>
      ),
    },
    {
      title: 'RBAC',
      dataIndex: 'rbac_state',
      render: (value: string, cluster: Cluster) => {
        const tag = (
          <Tag color={value === 'Applied' ? 'green' : value === 'Degraded' ? 'red' : 'gold'}>
            {value}
          </Tag>
        );
        if (value !== 'Degraded' || !cluster.rbac_message) {
          return tag;
        }
        const synced = cluster.rbac_synced_at
          ? ` (last synced ${new Date(cluster.rbac_synced_at).toLocaleString()})`
          : '';
        return (
          <div className="cell-stack">
            {tag}
            <Tooltip
              title={<span style={{ whiteSpace: 'pre-wrap' }}>{`${cluster.rbac_message}${synced}`}</span>}
            >
              <span className="rbac-message">{cluster.rbac_message}</span>
            </Tooltip>
          </div>
        );
      },
    },
    {
      title: 'Status',
      dataIndex: 'disabled',
      render: (disabled: boolean) => (
        <Tag color={disabled ? 'default' : 'green'}>{disabled ? 'Disabled' : 'Enabled'}</Tag>
      ),
    },
    {
      title: 'Grants',
      key: 'grants',
      render: (_: unknown, cluster) => {
        const count = grantCounts[cluster.id] ?? 0;
        return (
          <Space size={4}>
            <span className="muted small">{count === 1 ? '1 grant' : `${count} grants`}</span>
            <Button
              type="link"
              size="small"
              href={`#/admin/policies?cluster=${encodeURIComponent(cluster.id)}`}
            >
              Manage grants
            </Button>
          </Space>
        );
      },
    },
    {
      title: '',
      key: 'actions',
      align: 'right',
      render: (_: unknown, cluster) => (
        <Space size={4} wrap>
          <Button size="small" onClick={() => void openScript(cluster, 'bootstrap')}>
            {cluster.validation_state === 'Ready' ? 'Re-bootstrap' : 'Bootstrap'}
          </Button>
          <Button size="small" onClick={() => setLogsFor(cluster)}>
            Configure logs
          </Button>
          {cluster.access_mode === 'direct' && cluster.validation_state !== 'Ready' ? (
            <Button size="small" onClick={() => openEditConnection(cluster)}>
              Edit connection
            </Button>
          ) : null}
          <Button size="small" onClick={() => openEditDescription(cluster)}>
            Edit description
          </Button>
          {cluster.validation_state === 'Ready' ? (
            <Button size="small" onClick={() => void openScript(cluster, 'rotate')}>
              Rotate
            </Button>
          ) : null}
          <Button size="small" onClick={() => void openScript(cluster, 'cleanup')}>
            Cleanup
          </Button>
          <Button size="small" onClick={() => void toggleCluster(cluster)}>
            {cluster.disabled ? 'Enable' : 'Disable'}
          </Button>
          <Popconfirm
            title="Delete cluster"
            description="Managed backend RBAC is removed first. Policies and kubeconfigs for this cluster are deleted."
            okText="Delete"
            okButtonProps={{ danger: true }}
            onConfirm={async () => {
              try {
                await api<void>(`/api/v1/admin/clusters/${cluster.id}`, { method: 'DELETE' });
                message.success('Cluster deleted.');
                await load();
              } catch (err) {
                handleError(err);
              }
            }}
          >
            <Button size="small" danger>
              Delete
            </Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <>
      <PageHeader
        kicker="Administration"
        title="Clusters"
        subtitle="Tunnel or direct access. Bootstrap once, then the reconciler keeps managed RBAC in sync."
        extra={
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            Add cluster
          </Button>
        }
      />
      <Alert
        className="page-alert"
        type="info"
        showIcon
        message="No per-cluster Kubernetes objects in the front cluster"
        description="Adding a cluster is a database change. The gateway starts a tunnel client or uses a direct TLS connection; no Helm upgrade is needed."
      />
      <Card>
        <Table
          rowKey="id"
          size="small"
          loading={loading}
          columns={columns}
          dataSource={clusters}
          pagination={false}
          scroll={{ x: true }}
        />
      </Card>

      <Modal
        title="Add cluster"
        open={creating}
        onCancel={() => setCreating(false)}
        onOk={() => void submitCreate()}
        okText="Add cluster"
        width={720}
        destroyOnClose
      >
        <Form form={form} layout="vertical" requiredMark={false}>
          <Form.Item
            label="Cluster name"
            name="name"
            rules={[
              { required: true, message: 'Enter a cluster name' },
              {
                pattern: /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/,
                message: 'Use lowercase DNS-style characters',
              },
            ]}
          >
            <Input placeholder="prod-eu" />
          </Form.Item>
          <Form.Item
            label="Description (optional)"
            name="description"
            extra="Shown to administrators and to users with access to this cluster. Do not include secrets."
          >
            <Input
              maxLength={200}
              showCount
              placeholder="Production EU cluster — owned by platform team"
            />
          </Form.Item>
          <Form.Item label="Access mode" name="access_mode">
            <Radio.Group optionType="button">
              <Radio.Button value="tunnel">Tunnel</Radio.Button>
              <Radio.Button value="direct">Direct</Radio.Button>
            </Radio.Group>
          </Form.Item>
          {accessMode === 'tunnel' ? (
            <>
              <div className="form-grid">
                <Form.Item
                  label="Tunnel host"
                  name="tunnel_host"
                  rules={[{ required: true, message: 'Enter the tunnel host' }]}
                >
                  <Input placeholder="tunnel.example.com" />
                </Form.Item>
                <Form.Item
                  label="HTTP upgrade prefix"
                  name="tunnel_prefix"
                  rules={[{ required: true, message: 'Enter the prefix' }]}
                >
                  <Input />
                </Form.Item>
              </div>
              <div className="form-grid">
                <Form.Item
                  label="Tunnel user"
                  name="tunnel_user"
                  rules={[{ required: true, message: 'Enter the tunnel user' }]}
                >
                  <Input />
                </Form.Item>
                <Form.Item
                  label="Tunnel password"
                  name="tunnel_password"
                  rules={[{ required: true, message: 'Enter the tunnel password' }]}
                >
                  <Input.Password />
                </Form.Item>
              </div>
              <Form.Item label="Private CA (PEM, optional)" name="tunnel_ca_pem">
                <Input.TextArea rows={3} />
              </Form.Item>
            </>
          ) : (
            <>
              <Form.Item
                label="API server URL"
                name="direct_url"
                extra="Use the API server address from the cluster kubeconfig or from the cluster administrator. It must be reachable from the portal and gateway pods."
                rules={[
                  { required: true, message: 'Enter the API server URL' },
                  { pattern: /^https:\/\//, message: 'Use an https:// URL' },
                ]}
              >
                <Input placeholder="https://api.example.com:6443" />
              </Form.Item>
              <Form.Item
                label="TLS server name (optional)"
                name="tls_server_name"
                extra="For kubeadm clusters, use kubernetes. Leave blank to verify the URL host. TLS verification is never skipped."
              >
                <Input placeholder="kubernetes" />
              </Form.Item>
            </>
          )}
          <Alert
            type="info"
            showIcon
            message={
              accessMode === 'direct'
                ? 'The cluster CA is read from the validated bootstrap result and stored encrypted. TLS verification cannot be disabled.'
                : 'Tunnel secrets are encrypted at rest and never returned by the API.'
            }
          />
        </Form>
      </Modal>

      <Modal
        title={editingConnection ? `Edit connection: ${editingConnection.name}` : 'Edit connection'}
        open={Boolean(editingConnection)}
        onCancel={() => setEditingConnection(null)}
        onOk={() => void submitConnection()}
        okText="Save connection"
        confirmLoading={savingConnection}
        width={640}
        destroyOnClose
      >
        <Form form={connectionForm} layout="vertical" requiredMark={false}>
          <Form.Item
            label="API server URL"
            name="direct_url"
            extra="Use an address reachable from the portal and gateway pods."
            rules={[
              { required: true, message: 'Enter the API server URL' },
              { pattern: /^https:\/\//, message: 'Use an https:// URL' },
            ]}
          >
            <Input placeholder="https://api.example.com:6443" />
          </Form.Item>
          <Form.Item
            label="TLS server name (optional)"
            name="tls_server_name"
            extra="For kubeadm clusters, use kubernetes. Leave blank to verify the URL host. TLS verification is never skipped."
          >
            <Input placeholder="kubernetes" />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={
          editingDescription ? `Edit description: ${editingDescription.name}` : 'Edit description'
        }
        open={Boolean(editingDescription)}
        onCancel={() => setEditingDescription(null)}
        onOk={() => void submitDescription()}
        okText="Save description"
        confirmLoading={savingDescription}
        width={480}
        destroyOnClose
      >
        <Form form={descriptionForm} layout="vertical" requiredMark={false}>
          <Form.Item
            label="Description"
            name="description"
            extra="Shown to administrators and to users with access. Do not include secrets."
          >
            <Input
              maxLength={200}
              showCount
              placeholder="Production EU cluster — owned by platform team"
            />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={
          scriptFor
            ? scriptMode === 'cleanup'
              ? `Cleanup script: ${scriptFor.name}`
              : scriptMode === 'rotate'
                ? `Rotate credentials: ${scriptFor.name}`
                : `Bootstrap ${scriptFor.name}`
            : 'Cluster credentials'
        }
        open={Boolean(scriptFor)}
        onCancel={() => setScriptFor(null)}
        onOk={scriptMode === 'cleanup' ? undefined : () => void submitScriptResult()}
        okText={scriptMode === 'rotate' ? 'Validate rotated credentials' : 'Validate result'}
        confirmLoading={submittingScript}
        footer={scriptMode === 'cleanup' ? null : undefined}
        width={820}
        destroyOnClose
      >
        <Alert
          type={scriptMode === 'cleanup' ? 'warning' : 'info'}
          showIcon
          className="modal-alert"
          message={
            scriptMode === 'cleanup'
              ? 'Remove the platform objects from the backend cluster'
              : scriptMode === 'rotate'
                ? 'Rotating replaces both ServiceAccounts'
                : 'No cluster-admin credential reaches the platform'
          }
          description={
            scriptMode === 'cleanup'
              ? 'Run this before decommissioning a backend. It removes the two ServiceAccounts, their tokens, the profile ClusterRoles and every managed binding. It does not delete the cluster row in the portal.'
              : scriptMode === 'rotate'
                ? 'The old tokens stop working immediately. The portal and gateway lose backend access until you paste and validate the new result line.'
                : 'The portal generates a paste-and-run script. It creates two ServiceAccounts and five profile ClusterRoles in kube-system.'
          }
        />
        <div className="script-heading">
          <strong>
            {scriptMode === 'cleanup'
              ? 'Copy the contents below and run them in the target cluster'
              : '1. Copy the contents below and run them in the target cluster'}
          </strong>
          <Button
            size="small"
            onClick={() => {
              if (credentialScript) {
                void copyText(credentialScript.script).then(() =>
                  message.success('Script copied.'),
                );
              }
            }}
          >
            Copy
          </Button>
        </div>
        <pre className="kubeconfig-preview">
          {scriptLoading ? 'Loading script…' : credentialScript?.script || ''}
        </pre>
        {scriptMode === 'cleanup' ? null : (
          <>
            <div className="script-heading">
              <strong>2. Paste the result line printed by the script</strong>
            </div>
            <Input.TextArea
              rows={4}
              value={scriptResult}
              onChange={(event) => setScriptResult(event.target.value)}
              placeholder="K8S_ACCESS_RESULT_BEGIN:...:K8S_ACCESS_RESULT_END"
            />
          </>
        )}
      </Modal>

      <LogSourceModal
        cluster={logsFor}
        onClose={() => setLogsFor(null)}
        onSessionExpired={onSessionExpired}
        onSaved={() => void load(false)}
      />
    </>
  );
}
