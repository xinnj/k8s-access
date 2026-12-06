import { useEffect, useState } from 'react';
import {
  Button,
  Card,
  Form,
  Input,
  Modal,
  Popconfirm,
  Select,
  Space,
  Switch,
  Table,
  message,
} from 'antd';
import { PlusOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import PageHeader from '../components/PageHeader';
import { ApiError, api, type Group, type User } from '../api';

interface GroupsPageProps {
  onSessionExpired: () => void;
}

export default function GroupsPage({ onSessionExpired }: GroupsPageProps) {
  const [groups, setGroups] = useState<Group[]>([]);
  const [users, setUsers] = useState<User[]>([]);
  const [loading, setLoading] = useState(true);
  const [creating, setCreating] = useState(false);
  const [membersFor, setMembersFor] = useState<Group | null>(null);
  const [members, setMembers] = useState<User[]>([]);
  const [memberLoading, setMemberLoading] = useState(false);
  const [savingGroup, setSavingGroup] = useState('');
  const [createForm] = Form.useForm();
  const [memberForm] = Form.useForm();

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
      const [groupResponse, userResponse] = await Promise.all([
        api<{ groups: Group[] }>('/api/v1/admin/groups'),
        api<{ users: User[] }>('/api/v1/admin/users'),
      ]);
      setGroups(groupResponse.groups);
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

  const closeMembers = () => {
    setMembersFor(null);
    memberForm.resetFields();
  };

  const openMembers = async (group: Group) => {
    setMembersFor(group);
    setMembers([]);
    setMemberLoading(true);
    try {
      const response = await api<{ users: User[] }>(`/api/v1/admin/groups/${group.id}/members`);
      setMembers(response.users);
    } catch (err) {
      handleError(err);
    } finally {
      setMemberLoading(false);
    }
  };

  const submitCreate = async () => {
    const values = await createForm.validateFields();
    try {
      await api<Group>('/api/v1/admin/groups', {
        method: 'POST',
        body: JSON.stringify({ name: values.name }),
      });
      message.success('Group created.');
      setCreating(false);
      createForm.resetFields();
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const addMembers = async () => {
    if (!membersFor) return;
    const values = await memberForm.validateFields();
    const userIds: string[] = values.user_ids ?? [];
    let added = 0;
    let failed = 0;
    for (const userId of userIds) {
      try {
        await api<void>(`/api/v1/admin/groups/${membersFor.id}/members`, {
          method: 'POST',
          body: JSON.stringify({ user_id: userId }),
        });
        added += 1;
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          onSessionExpired();
          return;
        }
        failed += 1;
      }
    }
    if (added > 0) {
      message.success(`${added} ${added === 1 ? 'member' : 'members'} added.`);
    }
    if (failed > 0) {
      message.error(`${failed} ${failed === 1 ? 'member' : 'members'} could not be added.`);
    }
    memberForm.resetFields();
    await openMembers(membersFor);
  };

  const removeMember = async (user: User) => {
    if (!membersFor) return;
    try {
      await api<void>(`/api/v1/admin/groups/${membersFor.id}/members/${user.id}`, {
        method: 'DELETE',
      });
      message.success('Member removed.');
      await openMembers(membersFor);
    } catch (err) {
      handleError(err);
    }
  };

  const toggleAI = async (group: Group, allowed: boolean) => {
    setSavingGroup(group.id);
    try {
      const updated = await api<Group>(`/api/v1/admin/groups/${group.id}`, {
        method: 'PATCH',
        body: JSON.stringify({ ai_access: allowed }),
      });
      setGroups((current) => current.map((item) => (item.id === updated.id ? updated : item)));
    } catch (err) {
      handleError(err);
    } finally {
      setSavingGroup('');
    }
  };

  const columns: ColumnsType<Group> = [
    {
      title: 'Group',
      dataIndex: 'name',
      render: (value: string) => <span className="strong">{value}</span>,
    },
    {
      title: 'AI assistant',
      key: 'ai_access',
      render: (_: unknown, group) => (
        <Switch
          aria-label={`AI access for ${group.name}`}
          checked={Boolean(group.ai_access)}
          loading={savingGroup === group.id}
          onChange={(checked) => void toggleAI(group, checked)}
        />
      ),
    },
    {
      title: '',
      key: 'actions',
      align: 'right',
      render: (_: unknown, group) => (
        <Space size={4}>
          <Button size="small" onClick={() => void openMembers(group)}>
            Members
          </Button>
          <Popconfirm
            title="Delete group"
            description="Memberships and grants that use this group are removed."
            okText="Delete"
            okButtonProps={{ danger: true }}
            onConfirm={async () => {
              try {
                await api<void>(`/api/v1/admin/groups/${group.id}`, { method: 'DELETE' });
                message.success('Group deleted.');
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

  const availableUsers = users.filter(
    (user) => !members.some((member) => member.id === user.id),
  );

  return (
    <>
      <PageHeader
        kicker="Administration"
        title="Groups"
        subtitle="Flat local groups. Policies bind a group to a cluster, profile and namespace set."
        extra={
          <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreating(true)}>
            New group
          </Button>
        }
      />
      <Card>
        <Table
          rowKey="id"
          size="small"
          loading={loading}
          columns={columns}
          dataSource={groups}
          pagination={false}
        />
      </Card>

      <Modal
        title="New group"
        open={creating}
        onCancel={() => setCreating(false)}
        onOk={() => void submitCreate()}
        okText="Create group"
        destroyOnClose
      >
        <Form form={createForm} layout="vertical" requiredMark={false}>
          <Form.Item
            label="Group name"
            name="name"
            rules={[{ required: true, message: 'Enter a group name' }]}
          >
            <Input placeholder="payment-team" />
          </Form.Item>
        </Form>
      </Modal>

      <Modal
        title={membersFor ? `Group: ${membersFor.name}` : 'Group members'}
        open={Boolean(membersFor)}
        onCancel={closeMembers}
        footer={<Button onClick={closeMembers}>Close</Button>}
        destroyOnClose
      >
        <Table
          rowKey="id"
          size="small"
          loading={memberLoading}
          columns={[
            {
              title: 'Member',
              render: (_: unknown, user: User) => (
                <div className="cell-stack">
                  <span className="strong">{user.display_name || user.email}</span>
                  <span className="muted small">{user.email}</span>
                </div>
              ),
            },
            {
              title: '',
              align: 'right',
              render: (_: unknown, user: User) => (
                <Button size="small" danger onClick={() => void removeMember(user)}>
                  Remove
                </Button>
              ),
            },
          ]}
          dataSource={members}
          pagination={false}
          locale={{ emptyText: 'No members yet.' }}
        />
        <Form form={memberForm} layout="inline" className="member-add" requiredMark={false}>
          <Form.Item
            name="user_ids"
            className="member-select"
            rules={[{ required: true, message: 'Select at least one user' }]}
          >
            <Select
              mode="multiple"
              showSearch
              allowClear
              optionFilterProp="label"
              placeholder="Search by name or email"
              maxTagCount="responsive"
              notFoundContent="No matching users"
              // The Modal zoom-in scales the trigger; matching its width latches
              // a tiny popup when the select opens during that animation.
              popupMatchSelectWidth={false}
              options={availableUsers.map((user) => ({
                value: user.id,
                label: `${user.display_name || user.email} · ${user.email}`,
              }))}
            />
          </Form.Item>
          <Button type="primary" onClick={() => void addMembers()}>
            Add selected
          </Button>
        </Form>
      </Modal>
    </>
  );
}
