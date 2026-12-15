import { useEffect, useMemo, useState } from 'react';
import { Button, Card, Form, Input, Modal, Table, Tag, message } from 'antd';
import { DeleteOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import PageHeader from '../components/PageHeader';
import { ApiError, api, type AuditEvent, type User } from '../api';
import { useLanguage, useT } from '../i18n';

interface AuditPageProps {
  onSessionExpired: () => void;
}

export default function AuditPage({ onSessionExpired }: AuditPageProps) {
  const t = useT();
  const { language } = useLanguage();
  const [events, setEvents] = useState<AuditEvent[]>([]);
  const [users, setUsers] = useState<User[]>([]);
  const [loading, setLoading] = useState(true);
  const [pruning, setPruning] = useState(false);
  const [form] = Form.useForm();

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
      const [eventResponse, userResponse] = await Promise.all([
        api<{ events: AuditEvent[] }>('/api/v1/admin/audit'),
        api<{ users: User[] }>('/api/v1/admin/users'),
      ]);
      setEvents(eventResponse.events);
      setUsers(userResponse.users);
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

  const actorNames = useMemo(() => {
    const map = new Map<string, string>();
    for (const user of users) {
      map.set(user.id, user.email);
    }
    return map;
  }, [users]);

  const submitPrune = async () => {
    const values = await form.validateFields();
    const before = `${values.before}T00:00:00Z`;
    try {
      const result = await api<{ deleted: number }>(
        `/api/v1/admin/audit?before=${encodeURIComponent(before)}`,
        { method: 'DELETE' },
      );
      message.success(t.audit.pruned(result.deleted));
      setPruning(false);
      form.resetFields();
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const columns: ColumnsType<AuditEvent> = [
    {
      title: t.audit.time,
      dataIndex: 'created_at',
      width: 190,
      render: (value: string) => (
        <span className="muted">{new Date(value).toLocaleString(language)}</span>
      ),
    },
    {
      title: t.audit.actor,
      dataIndex: 'actor_user_id',
      render: (value?: string) => (value ? actorNames.get(value) || value : t.audit.system),
    },
    {
      title: t.audit.action,
      dataIndex: 'action',
      render: (value: string) => <Tag className="mono-tag">{value}</Tag>,
    },
    {
      title: t.audit.target,
      key: 'target',
      render: (_: unknown, event) => (
        <span>
          {event.target_type}
          {event.target_id ? ` · ${event.target_id}` : ''}
        </span>
      ),
    },
    {
      title: t.audit.details,
      dataIndex: 'detail',
      render: (value: unknown) => (
        <span className="muted small audit-detail">{JSON.stringify(value)}</span>
      ),
    },
  ];

  return (
    <>
      <PageHeader
        kicker={t.nav.administration}
        title={t.nav.audit}
        subtitle={t.audit.subtitle}
        extra={
          <Button icon={<DeleteOutlined />} onClick={() => setPruning(true)}>
            {t.audit.prune}
          </Button>
        }
      />
      <Card>
        <Table
          rowKey="id"
          size="small"
          loading={loading}
          columns={columns}
          dataSource={events}
          pagination={false}
          scroll={{ x: true }}
        />
      </Card>

      <Modal
        title={t.audit.pruneTitle}
        open={pruning}
        onCancel={() => setPruning(false)}
        onOk={() => void submitPrune()}
        okText={t.audit.prune}
        okButtonProps={{ danger: true }}
        destroyOnClose
      >
        <p className="muted">
          {t.audit.pruneWarning}
        </p>
        <Form form={form} layout="vertical" requiredMark={false}>
          <Form.Item
            label={t.audit.deleteBefore}
            name="before"
            rules={[{ required: true, message: t.audit.cutoffRequired }]}
          >
            <Input type="date" />
          </Form.Item>
        </Form>
      </Modal>
    </>
  );
}
