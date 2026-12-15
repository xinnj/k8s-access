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
import { useLanguage, useT } from '../i18n';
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

export default function AccessPanel({ cluster, onSessionExpired, onChange }: AccessPanelProps) {
  const t = useT();
  const { language } = useLanguage();
  const formatDate = (value: string) => new Date(value).toLocaleString(language);
  const [createOpen, setCreateOpen] = useState(false);
  const [creating, setCreating] = useState(false);
  const [result, setResult] = useState<ResultState | null>(null);
  const [form] = Form.useForm();

  const handleError = (err: unknown) => {
    if (err instanceof ApiError && err.status === 401) {
      onSessionExpired();
      return;
    }
    message.error(err instanceof Error ? err.message : t.common.requestFailed);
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
      message.success(t.kubeconfig.deleted(kubeconfig.label || t.kubeconfig.title));
      onChange?.();
    } catch (err) {
      handleError(err);
    }
  };

  const columns: ColumnsType<KubeconfigMetadata> = [
    {
      title: t.kubeconfig.title,
      dataIndex: 'label',
      render: (value: string) =>
        value ? <span className="strong">{value}</span> : <span className="muted">{t.kubeconfig.noLabel}</span>,
    },
    { title: t.kubeconfig.created, dataIndex: 'created_at', render: formatDate },
    {
      title: t.kubeconfig.lastUsed,
      dataIndex: 'last_used_at',
      render: (value?: string) => (value ? formatDate(value) : t.kubeconfig.never),
    },
    {
      title: t.kubeconfig.expires,
      dataIndex: 'expires_at',
      render: (value?: string) => (value ? formatDate(value) : t.kubeconfig.never),
    },
    {
      title: t.common.status,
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
            {t.common.download}
          </Button>
          <Popconfirm
            title={t.kubeconfig.deleteTitle}
            description={t.kubeconfig.deleteWarning}
            okText={t.common.delete}
            okButtonProps={{ danger: true }}
            onConfirm={() => void remove(record)}
          >
            <Button size="small" danger icon={<DeleteOutlined />}>
              {t.common.delete}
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
            {t.common.refresh}
          </Button>
        ) : null}
      </div>

      <Card className="access-card" title={t.accessPanel.yourAccess} styles={{ body: { padding: 0 } }}>
        {cluster.grants.length === 0 ? (
          <span className="muted">{t.accessPanel.noGrants}</span>
        ) : (
          <div className="cluster-grants">
            <div className="grant-head">
              <span>{t.accessPanel.profile}</span>
              <span>{t.accessPanel.namespaces}</span>
              <span>{t.accessPanel.group}</span>
            </div>
            {cluster.grants.map((grant, index) => (
              <div className="grant-row" key={`${grant.group}-${grant.profile}-${index}`}>
                <ProfileTag profile={grant.profile} />
                <span className="grant-namespaces">
                  {grant.namespaces.map((namespace) => (
                    <Tag key={namespace} className="namespace-tag">
                      {namespace === '*' ? t.accessPanel.allNamespaces : namespace}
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
        title={t.kubeconfig.title}
        extra={
          <Button
            type="primary"
            icon={<PlusOutlined />}
            disabled={!cluster.can_create}
            onClick={openCreate}
          >
            {t.accessPanel.createKubeconfig}
          </Button>
        }
      >
        <Table
          size="small"
          rowKey="id"
          columns={columns}
          dataSource={cluster.kubeconfigs}
          pagination={false}
          locale={{ emptyText: t.accessPanel.emptyKubeconfigs }}
          scroll={{ x: true }}
        />
      </Card>

      <Modal
        title={t.accessPanel.createTitle(cluster.name)}
        open={createOpen}
        onCancel={() => setCreateOpen(false)}
        onOk={() => void submitCreate()}
        confirmLoading={creating}
        okText={t.accessPanel.createKubeconfig}
        destroyOnClose
      >
        <Form form={form} layout="vertical" requiredMark={false}>
          <Form.Item
            label={t.accessPanel.labelOptional}
            name="label"
            extra={t.accessPanel.labelExtra}
          >
            <Input placeholder={t.accessPanel.labelPlaceholder} />
          </Form.Item>
          <Form.Item label={t.accessPanel.expiry} name="expiry">
            <Select
              options={[
                { value: 'never', label: t.accessPanel.expiryNever },
                { value: '30', label: t.accessPanel.days30 },
                { value: '90', label: t.accessPanel.days90 },
              ]}
            />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={result ? t.accessPanel.resultTitle(result.result.kubeconfig.label || t.kubeconfig.noLabel) : t.kubeconfig.title}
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
                {t.common.download}
              </Button>
              <Button
                icon={<CopyOutlined />}
                onClick={() => {
                  void copyText(result.result.yaml).then(() =>
                    message.success(t.accessPanel.copiedToClipboard),
                  );
                }}
              >
                {t.accessPanel.copyYaml}
              </Button>
              <Button onClick={() => setResult(null)}>{t.common.done}</Button>
            </>
          ) : null
        }
      >
        {result ? <pre className="kubeconfig-preview">{result.result.yaml}</pre> : null}
      </Modal>
    </div>
  );
}
