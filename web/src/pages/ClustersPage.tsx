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
import ClusterSkillsModal from './ClusterSkillsModal';
import ClusterMCPModal from './ClusterMCPModal';
import { ApiError, api, copyText, type Cluster, type Policy } from '../api';
import { useLanguage, useT } from '../i18n';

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
  const t = useT();
  const { language } = useLanguage();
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
  const [skillsFor, setSkillsFor] = useState<Cluster | null>(null);
  const [mcpFor, setMcpFor] = useState<Cluster | null>(null);
  const [form] = Form.useForm();
  const [connectionForm] = Form.useForm();
  const [descriptionForm] = Form.useForm();
  const accessMode = Form.useWatch('access_mode', form) || 'tunnel';

  const handleError = (err: unknown) => {
    if (err instanceof ApiError && err.status === 401) {
      onSessionExpired();
      return;
    }
    message.error(err instanceof Error ? err.message : t.common.requestFailed);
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
      message.success(t.clusters.created);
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
      message.success(t.clusters.descriptionUpdated);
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
      message.success(t.clusters.connectionUpdated);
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
      message.error(t.clusters.pasteResultRequired);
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
        scriptMode === 'rotate' ? t.clusters.rotateDone : t.clusters.bootstrapDone,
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
      message.success(cluster.disabled ? t.clusters.clusterEnabled : t.clusters.clusterDisabled);
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const columns: ColumnsType<Cluster> = [
    {
      title: t.clusters.columnCluster,
      key: 'cluster',
      render: (_: unknown, cluster) => (
        <div className="cell-stack">
          <span className="strong">{cluster.name}</span>
          {cluster.description ? (
            <span className="muted small">{cluster.description}</span>
          ) : null}
          {cluster.access_mode !== 'local' ? (
            <span className="muted small">
              {cluster.access_mode === 'direct' ? cluster.direct_url : cluster.tunnel_host}
            </span>
          ) : null}
        </div>
      ),
    },
    {
      title: t.clusters.columnMode,
      dataIndex: 'access_mode',
      render: (value: string) => (
        <Tag color={value === 'tunnel' ? 'cyan' : value === 'local' ? 'purple' : 'blue'}>
          {value}
        </Tag>
      ),
    },
    {
      title: t.clusters.columnValidation,
      dataIndex: 'validation_state',
      render: (value: string) => (
        <Tag color={value === 'Ready' ? 'green' : value === 'Degraded' ? 'red' : 'gold'}>
          {value}
        </Tag>
      ),
    },
    {
      title: t.clusters.columnRbac,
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
          ? t.clusters.lastSynced(new Date(cluster.rbac_synced_at).toLocaleString(language))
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
      title: t.common.status,
      dataIndex: 'disabled',
      render: (disabled: boolean) => (
        <Tag color={disabled ? 'default' : 'green'}>{disabled ? t.common.disabled : t.common.enabled}</Tag>
      ),
    },
    {
      title: t.clusters.columnGrants,
      key: 'grants',
      render: (_: unknown, cluster) => {
        const count = grantCounts[cluster.id] ?? 0;
        return (
          <Space size={4}>
            <span className="muted small">{t.clusters.grants(count)}</span>
            <Button
              type="link"
              size="small"
              href={`#/admin/policies?cluster=${encodeURIComponent(cluster.id)}`}
            >
              {t.clusters.manageGrants}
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
          {cluster.access_mode !== 'local' ? (
            <Button size="small" onClick={() => void openScript(cluster, 'bootstrap')}>
              {cluster.validation_state === 'Ready' ? t.clusters.rebootstrap : t.clusters.bootstrap}
            </Button>
          ) : null}
          <Button size="small" onClick={() => setLogsFor(cluster)}>
            {t.clusters.configureLogs}
          </Button>
          <Button size="small" onClick={() => setSkillsFor(cluster)}>
            {t.clusters.configureSkills}
          </Button>
          <Button size="small" onClick={() => setMcpFor(cluster)}>
            {t.clusters.configureMcp}
          </Button>
          {cluster.access_mode === 'direct' && cluster.validation_state !== 'Ready' ? (
            <Button size="small" onClick={() => openEditConnection(cluster)}>
              {t.clusters.editConnection}
            </Button>
          ) : null}
          <Button size="small" onClick={() => openEditDescription(cluster)}>
            {t.clusters.editDescription}
          </Button>
          {cluster.access_mode !== 'local' && cluster.validation_state === 'Ready' ? (
            <Button size="small" onClick={() => void openScript(cluster, 'rotate')}>
              {t.clusters.rotate}
            </Button>
          ) : null}
          {cluster.access_mode !== 'local' ? (
            <Button size="small" onClick={() => void openScript(cluster, 'cleanup')}>
              {t.clusters.cleanup}
            </Button>
          ) : null}
          <Button size="small" onClick={() => void toggleCluster(cluster)}>
            {cluster.disabled ? t.clusters.enable : t.clusters.disable}
          </Button>
          {cluster.access_mode !== 'local' ? (
            <Popconfirm
              title={t.clusters.deleteCluster}
              description={t.clusters.deleteDescription}
              okText={t.common.delete}
              okButtonProps={{ danger: true }}
              onConfirm={async () => {
                try {
                  await api<void>(`/api/v1/admin/clusters/${cluster.id}`, { method: 'DELETE' });
                  message.success(t.clusters.deleted);
                  await load();
                } catch (err) {
                  handleError(err);
                }
              }}
            >
              <Button size="small" danger>
                {t.common.delete}
              </Button>
            </Popconfirm>
          ) : null}
        </Space>
      ),
    },
  ];

  return (
    <>
      <PageHeader
        kicker={t.nav.administration}
        title={t.nav.clusters}
        subtitle={t.clusters.subtitle}
        extra={
          <Button type="primary" icon={<PlusOutlined />} onClick={openCreate}>
            {t.clusters.addCluster}
          </Button>
        }
      />
      <Alert
        className="page-alert"
        type="info"
        showIcon
        message={t.clusters.noObjectsTitle}
        description={t.clusters.noObjectsDescription}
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
        title={t.clusters.addCluster}
        open={creating}
        onCancel={() => setCreating(false)}
        onOk={() => void submitCreate()}
        okText={t.clusters.addCluster}
        width={720}
        destroyOnClose
      >
        <Form form={form} layout="vertical" requiredMark={false}>
          <Form.Item
            label={t.clusters.clusterName}
            name="name"
            rules={[
              { required: true, message: t.clusters.enterName },
              {
                pattern: /^[a-z0-9]([-a-z0-9]*[a-z0-9])?$/,
                message: t.clusters.dnsRule,
              },
            ]}
          >
            <Input placeholder="prod-eu" />
          </Form.Item>
          <Form.Item
            label={t.clusters.descriptionOptional}
            name="description"
            extra={t.clusters.descriptionExtra}
          >
            <Input
              maxLength={200}
              showCount
              placeholder={t.clusters.descriptionPlaceholder}
            />
          </Form.Item>
          <Form.Item label={t.clusters.accessMode} name="access_mode">
            <Radio.Group optionType="button">
              <Radio.Button value="tunnel">{t.clusters.tunnel}</Radio.Button>
              <Radio.Button value="direct">{t.clusters.direct}</Radio.Button>
            </Radio.Group>
          </Form.Item>
          {accessMode === 'tunnel' ? (
            <>
              <div className="form-grid">
                <Form.Item
                  label={t.clusters.tunnelHost}
                  name="tunnel_host"
                  rules={[{ required: true, message: t.clusters.tunnelHostRequired }]}
                >
                  <Input placeholder="tunnel.example.com" />
                </Form.Item>
                <Form.Item
                  label={t.clusters.httpUpgradePrefix}
                  name="tunnel_prefix"
                  rules={[{ required: true, message: t.clusters.prefixRequired }]}
                >
                  <Input />
                </Form.Item>
              </div>
              <div className="form-grid">
                <Form.Item
                  label={t.clusters.tunnelUser}
                  name="tunnel_user"
                  rules={[{ required: true, message: t.clusters.tunnelUserRequired }]}
                >
                  <Input />
                </Form.Item>
                <Form.Item
                  label={t.clusters.tunnelPassword}
                  name="tunnel_password"
                  rules={[{ required: true, message: t.clusters.tunnelPasswordRequired }]}
                >
                  <Input.Password />
                </Form.Item>
              </div>
              <Form.Item label={t.clusters.privateCa} name="tunnel_ca_pem">
                <Input.TextArea rows={3} />
              </Form.Item>
            </>
          ) : (
            <>
              <Form.Item
                label={t.clusters.apiServerUrl}
                name="direct_url"
                extra={t.clusters.apiServerUrlExtra}
                rules={[
                  { required: true, message: t.clusters.apiServerUrlRequired },
                  { pattern: /^https:\/\//, message: t.clusters.httpsRule },
                ]}
              >
                <Input placeholder="https://api.example.com:6443" />
              </Form.Item>
              <Form.Item
                label={t.clusters.tlsServerName}
                name="tls_server_name"
                extra={t.clusters.tlsServerNameExtra}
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
                ? t.clusters.directInfo
                : t.clusters.tunnelInfo
            }
          />
        </Form>
      </Modal>

      <Modal
        title={t.clusters.editConnectionTitle(editingConnection?.name ?? '')}
        open={Boolean(editingConnection)}
        onCancel={() => setEditingConnection(null)}
        onOk={() => void submitConnection()}
        okText={t.clusters.saveConnection}
        confirmLoading={savingConnection}
        width={640}
        destroyOnClose
      >
        <Form form={connectionForm} layout="vertical" requiredMark={false}>
          <Form.Item
            label={t.clusters.apiServerUrl}
            name="direct_url"
            extra={t.clusters.apiUrlExtraShort}
            rules={[
              { required: true, message: t.clusters.apiServerUrlRequired },
              { pattern: /^https:\/\//, message: t.clusters.httpsRule },
            ]}
          >
            <Input placeholder="https://api.example.com:6443" />
          </Form.Item>
          <Form.Item
            label={t.clusters.tlsServerName}
            name="tls_server_name"
            extra={t.clusters.tlsServerNameExtra}
          >
            <Input placeholder="kubernetes" />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={t.clusters.editDescriptionTitle(editingDescription?.name ?? '')}
        open={Boolean(editingDescription)}
        onCancel={() => setEditingDescription(null)}
        onOk={() => void submitDescription()}
        okText={t.clusters.saveDescription}
        confirmLoading={savingDescription}
        width={480}
        destroyOnClose
      >
        <Form form={descriptionForm} layout="vertical" requiredMark={false}>
          <Form.Item
            label={t.common.description}
            name="description"
            extra={t.clusters.descriptionExtraShort}
          >
            <Input
              maxLength={200}
              showCount
              placeholder={t.clusters.descriptionPlaceholder}
            />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={
          scriptFor
            ? scriptMode === 'cleanup'
              ? t.clusters.cleanupScriptTitle(scriptFor.name)
              : scriptMode === 'rotate'
                ? t.clusters.rotateScriptTitle(scriptFor.name)
                : t.clusters.bootstrapScriptTitle(scriptFor.name)
            : t.clusters.credentialsTitle
        }
        open={Boolean(scriptFor)}
        onCancel={() => setScriptFor(null)}
        onOk={scriptMode === 'cleanup' ? undefined : () => void submitScriptResult()}
        okText={scriptMode === 'rotate' ? t.clusters.validateRotated : t.clusters.validateResult}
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
              ? t.clusters.cleanupAlertTitle
              : scriptMode === 'rotate'
                ? t.clusters.rotateAlertTitle
                : t.clusters.bootstrapAlertTitle
          }
          description={
            scriptMode === 'cleanup'
              ? t.clusters.cleanupAlertDescription
              : scriptMode === 'rotate'
                ? t.clusters.rotateAlertDescription
                : t.clusters.bootstrapAlertDescription
          }
        />
        <div className="script-heading">
          <strong>
            {scriptMode === 'cleanup'
              ? t.clusters.cleanupStep
              : t.clusters.bootstrapStep}
          </strong>
          <Button
            size="small"
            onClick={() => {
              if (credentialScript) {
                void copyText(credentialScript.script).then(() =>
                  message.success(t.clusters.copied),
                );
              }
            }}
          >
            {t.common.copy}
          </Button>
        </div>
        <pre className="kubeconfig-preview">
          {scriptLoading ? t.clusters.loadingScript : credentialScript?.script || ''}
        </pre>
        {scriptMode === 'cleanup' ? null : (
          <>
            <div className="script-heading">
              <strong>{t.clusters.step2}</strong>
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

      <ClusterSkillsModal
        cluster={skillsFor}
        onSessionExpired={onSessionExpired}
        onClose={() => setSkillsFor(null)}
      />

      <ClusterMCPModal
        cluster={mcpFor}
        onSessionExpired={onSessionExpired}
        onClose={() => setMcpFor(null)}
      />
    </>
  );
}
