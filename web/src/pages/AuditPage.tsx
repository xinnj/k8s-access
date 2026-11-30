import { useEffect, useMemo, useState } from 'react';
import { Button, Card, Form, Input, Modal, Table, Tag, message } from 'antd';
import { DeleteOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import PageHeader from '../components/PageHeader';
import { ApiError, api, type AuditEvent, type User } from '../api';

interface AuditPageProps {
  onSessionExpired: () => void;
}

export default function AuditPage({ onSessionExpired }: AuditPageProps) {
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
    message.error(err instanceof Error ? err.message : 'request failed');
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
      message.success(`Pruned ${result.deleted} audit event${result.deleted === 1 ? '' : 's'}.`);
      setPruning(false);
      form.resetFields();
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const columns: ColumnsType<AuditEvent> = [
    {
      title: 'Time',
      dataIndex: 'created_at',
      width: 190,
      render: (value: string) => (
        <span className="muted">{new Date(value).toLocaleString()}</span>
      ),
    },
    {
      title: 'Actor',
      dataIndex: 'actor_user_id',
      render: (value?: string) => (value ? actorNames.get(value) || value : 'system'),
    },
    {
      title: 'Action',
      dataIndex: 'action',
      render: (value: string) => <Tag className="mono-tag">{value}</Tag>,
    },
    {
      title: 'Target',
      key: 'target',
      render: (_: unknown, event) => (
        <span>
          {event.target_type}
          {event.target_id ? ` · ${event.target_id}` : ''}
        </span>
      ),
    },
    {
      title: 'Details',
      dataIndex: 'detail',
      render: (value: unknown) => (
        <span className="muted small audit-detail">{JSON.stringify(value)}</span>
      ),
    },
  ];

  return (
    <>
      <PageHeader
        kicker="Administration"
        title="Audit"
        subtitle="Admin-only history. Details are redacted: passwords, tokens and secret values never appear."
        extra={
          <Button icon={<DeleteOutlined />} onClick={() => setPruning(true)}>
            Prune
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
        title="Prune audit events"
        open={pruning}
        onCancel={() => setPruning(false)}
        onOk={() => void submitPrune()}
        okText="Prune"
        okButtonProps={{ danger: true }}
        destroyOnClose
      >
        <p className="muted">
          Events before the cutoff are permanently deleted. This cannot be undone.
        </p>
        <Form form={form} layout="vertical" requiredMark={false}>
          <Form.Item
            label="Delete events before"
            name="before"
            rules={[{ required: true, message: 'Choose a cutoff date' }]}
          >
            <Input type="date" />
          </Form.Item>
        </Form>
      </Modal>
    </>
  );
}
