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
  Space,
  Table,
  Tag,
  message,
} from 'antd';
import { PlusOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import PageHeader from '../components/PageHeader';
import ProfileTag from '../components/ProfileTag';
import { ApiError, api, type Cluster, type Group, type Policy } from '../api';
import { useLanguage, useT } from '../i18n';

interface PoliciesPageProps {
  onSessionExpired: () => void;
}

function initialClusterFilter(): string {
  const hash = window.location.hash.replace(/^#/, '');
  const queryStart = hash.indexOf('?');
  if (queryStart < 0) return 'all';
  return new URLSearchParams(hash.slice(queryStart + 1)).get('cluster') || 'all';
}

export default function PoliciesPage({ onSessionExpired }: PoliciesPageProps) {
  const t = useT();
  const { language } = useLanguage();
  const [policies, setPolicies] = useState<Policy[]>([]);
  const [groups, setGroups] = useState<Group[]>([]);
  const [clusters, setClusters] = useState<Cluster[]>([]);
  const [loading, setLoading] = useState(true);
  const [editing, setEditing] = useState<Policy | null>(null);
  const [targetClusterId, setTargetClusterId] = useState<string | null>(null);
  const [clusterFilter, setClusterFilter] = useState(initialClusterFilter);
  const [form] = Form.useForm();
  const profile = Form.useWatch('profile', form);

  const handleError = (err: unknown) => {
    if (err instanceof ApiError && err.status === 401) {
      onSessionExpired();
      return;
    }
    message.error(err instanceof Error ? err.message : t.common.requestFailed);
  };

  const load = async () => {
    setLoading(true);
    try {
      const [policyResponse, groupResponse, clusterResponse] = await Promise.all([
        api<{ policies: Policy[] }>('/api/v1/admin/policies'),
        api<{ groups: Group[] }>('/api/v1/admin/groups'),
        api<{ clusters: Cluster[] }>('/api/v1/admin/clusters'),
      ]);
      setPolicies(policyResponse.policies);
      setGroups(groupResponse.groups);
      setClusters(clusterResponse.clusters);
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

  const openCreate = (clusterId: string) => {
    form.resetFields();
    form.setFieldsValue({ profile: 'read', namespaces: '' });
    setEditing(null);
    setTargetClusterId(clusterId);
  };

  const openEdit = (policy: Policy) => {
    form.setFieldsValue({
      group_id: policy.group_id,
      profile: policy.profile,
      namespaces: policy.namespaces.join(', '),
    });
    setEditing(policy);
    setTargetClusterId(policy.cluster_id);
  };

  const submit = async () => {
    const values = await form.validateFields();
    const clusterWide =
      values.profile === 'cluster-admin' ||
      values.profile === 'skills' ||
      values.profile === 'mcp';
    const namespaces = clusterWide
      ? ['*']
      : String(values.namespaces || '')
          .split(',')
          .map((value) => value.trim())
          .filter(Boolean);
    if (!clusterWide && namespaces.length === 0) {
      message.error(t.policies.namespaceRequired);
      return;
    }
    try {
      await api<Policy>('/api/v1/admin/policies', {
        method: 'POST',
        body: JSON.stringify({
          group_id: values.group_id,
          cluster_id: targetClusterId,
          profile: values.profile,
          namespaces,
        }),
      });
      message.success(t.policies.saved);
      setTargetClusterId(null);
      setEditing(null);
      form.resetFields();
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const columns: ColumnsType<Policy> = [
    { title: t.groups.group, dataIndex: 'group_name', render: (value: string) => <Tag>{value}</Tag> },
    {
      title: t.policies.profile,
      dataIndex: 'profile',
      render: (value: string) => <ProfileTag profile={value} />,
    },
    {
      title: t.policies.namespaces,
      dataIndex: 'namespaces',
      render: (values: string[]) => (
        <Space size={4} wrap>
          {values.map((value) => (
            <Tag key={value} color={value === '*' ? 'red' : undefined}>
              {value === '*' ? t.policies.clusterScoped : value}
            </Tag>
          ))}
        </Space>
      ),
    },
    {
      title: t.policies.created,
      dataIndex: 'created_at',
      render: (value: string) => new Date(value).toLocaleDateString(language),
    },
    {
      title: '',
      key: 'actions',
      align: 'right',
      render: (_: unknown, policy) => (
        <Space size={4}>
          <Button size="small" onClick={() => openEdit(policy)}>
            {t.common.edit}
          </Button>
          <Popconfirm
            title={t.policies.deleteTitle}
            description={t.policies.deleteDescription}
            okText={t.common.delete}
            okButtonProps={{ danger: true }}
            onConfirm={async () => {
              try {
                await api<void>(`/api/v1/admin/policies/${policy.id}`, { method: 'DELETE' });
                message.success(t.policies.deleted);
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
        </Space>
      ),
    },
  ];

  const profileOrder: Record<string, number> = {
    read: 0,
    write: 1,
    execute: 2,
    'log-search': 3,
    skills: 4,
    mcp: 5,
    'cluster-admin': 6,
  };
  const clusterGroups = [...clusters]
    .sort(
      (left, right) =>
        Number(right.access_mode === 'local') - Number(left.access_mode === 'local') ||
        left.name.localeCompare(right.name),
    )
    .map((cluster) => ({
      cluster,
      policies: policies
        .filter((policy) => policy.cluster_id === cluster.id)
        .sort(
          (left, right) =>
            left.group_name.localeCompare(right.group_name) ||
            (profileOrder[left.profile] ?? 99) - (profileOrder[right.profile] ?? 99),
        ),
    }));
  const visibleGroups =
    clusterFilter === 'all'
      ? clusterGroups
      : clusterGroups.filter((group) => group.cluster.id === clusterFilter);
  const targetCluster = clusters.find((cluster) => cluster.id === targetClusterId);

  return (
    <>
      <PageHeader
        kicker={t.nav.administration}
        title={t.nav.policies}
        subtitle={t.policies.subtitle}
        extra={
          <Select
            aria-label={t.policies.filterByCluster}
            value={clusterFilter}
            onChange={setClusterFilter}
            style={{ width: 220 }}
            options={[
              { value: 'all', label: t.policies.allClusters },
              ...clusters.map((cluster) => ({ value: cluster.id, label: cluster.name })),
            ]}
          />
        }
      />
      <Alert
        className="page-alert"
        type="info"
        showIcon
        message={t.policies.profilesInfoTitle}
        description={t.policies.profilesInfo}
      />
      {visibleGroups.length === 0 ? (
        <Card>
          <Empty description={clusters.length === 0 ? t.policies.noClusters : t.policies.noMatchingClusters} />
        </Card>
      ) : (
        <div className="cluster-stack">
          {visibleGroups.map(({ cluster, policies: clusterPolicies }) => (
            <Card
              key={cluster.id}
              className="cluster-card policies-card"
              extra={
                <Button
                  type="primary"
                  size="small"
                  icon={<PlusOutlined />}
                  onClick={() => openCreate(cluster.id)}
                >
                  {t.policies.newGrant}
                </Button>
              }
              title={
                <div className="cluster-title">
                  <span className="strong">{cluster.name}</span>
                  <Tag color={cluster.access_mode === 'tunnel' ? 'cyan' : cluster.access_mode === 'local' ? 'purple' : 'blue'}>
                    {cluster.access_mode}
                  </Tag>
                  <Tag
                    color={
                      cluster.disabled
                        ? 'default'
                        : cluster.validation_state === 'Ready'
                          ? 'green'
                          : cluster.validation_state === 'Degraded'
                            ? 'red'
                            : 'gold'
                    }
                  >
                    {cluster.disabled ? t.common.disabled : cluster.validation_state}
                  </Tag>
                  <span className="muted small">
                    {t.policies.grantsCount(clusterPolicies.length)}
                  </span>
                </div>
              }
            >
              <Table
                rowKey="id"
                size="small"
                loading={loading}
                columns={columns}
                dataSource={clusterPolicies}
                pagination={false}
                scroll={{ x: true }}
                locale={{ emptyText: t.policies.noGrants }}
              />
            </Card>
          ))}
        </div>
      )}

      <Modal
        title={editing ? t.policies.editGrantTitle(targetCluster?.name ?? '') : t.policies.newGrantTitle(targetCluster?.name ?? '')}
        open={targetClusterId !== null}
        onCancel={() => {
          setTargetClusterId(null);
          setEditing(null);
        }}
        onOk={() => void submit()}
        okText={t.policies.saveGrant}
        destroyOnClose
      >
        {profile === 'cluster-admin' ? (
          <Alert
            className="modal-alert"
            type="warning"
            showIcon
            message={t.policies.clusterAdminTitle}
            description={t.policies.clusterAdminDescription}
          />
        ) : null}
        <Form form={form} layout="vertical" requiredMark={false}>
          <Form.Item
            label={t.groups.group}
            name="group_id"
            rules={[{ required: true, message: t.policies.selectGroup }]}
          >
            <Select
              disabled={Boolean(editing)}
              options={groups.map((group) => ({ value: group.id, label: group.name }))}
            />
          </Form.Item>
          <Form.Item
            label={t.policies.profile}
            name="profile"
            rules={[{ required: true, message: t.policies.selectProfile }]}
            extra={
              profile === 'skills'
                ? t.policies.skillsHelp
                : profile === 'mcp'
                  ? t.policies.mcpHelp
                  : undefined
            }
          >
            <Select
              disabled={Boolean(editing)}
              options={[
                { value: 'read', label: 'read' },
                { value: 'write', label: 'write' },
                { value: 'execute', label: 'execute' },
                { value: 'log-search', label: t.policies.logSearch },
                { value: 'skills', label: t.policies.skills },
                { value: 'mcp', label: t.policies.mcp },
                { value: 'cluster-admin', label: 'cluster-admin' },
              ]}
            />
          </Form.Item>
          {profile !== 'cluster-admin' && profile !== 'skills' && profile !== 'mcp' ? (
            <Form.Item
              label={t.policies.namespaces}
              name="namespaces"
              rules={[{ required: true, message: t.policies.enterNamespace }]}
              extra={t.policies.namespacesExtra}
            >
              <Input placeholder="payment, checkout" />
            </Form.Item>
          ) : null}
        </Form>
      </Modal>
    </>
  );
}
