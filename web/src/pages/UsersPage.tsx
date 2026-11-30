import { useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Card,
  Checkbox,
  Descriptions,
  Form,
  Input,
  Modal,
  Popconfirm,
  Space,
  Spin,
  Table,
  Tag,
  Tooltip,
  message,
} from 'antd';
import { PlusOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import PageHeader from '../components/PageHeader';
import { ApiError, api, type User, type UserProfile } from '../api';

interface UsersPageProps {
  oidcEnabled: boolean;
  onSessionExpired: () => void;
}

export default function UsersPage({ oidcEnabled, onSessionExpired }: UsersPageProps) {
  const [users, setUsers] = useState<User[]>([]);
  const [loading, setLoading] = useState(true);
  const [editing, setEditing] = useState<User | null>(null);
  const [creating, setCreating] = useState(false);
  const [resetting, setResetting] = useState<User | null>(null);
  const [profileUser, setProfileUser] = useState<User | null>(null);
  const [profile, setProfile] = useState<UserProfile | null>(null);
  const [profileLoading, setProfileLoading] = useState(false);
  const [createForm] = Form.useForm();
  const [editForm] = Form.useForm();
  const [resetForm] = Form.useForm();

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
      const response = await api<{ users: User[] }>('/api/v1/admin/users');
      setUsers(response.users);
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

  const submitCreate = async () => {
    const values = await createForm.validateFields();
    try {
      await api<User>('/api/v1/admin/users', {
        method: 'POST',
        body: JSON.stringify({
          email: values.email,
          display_name: values.display_name || '',
          ...(oidcEnabled
            ? {}
            : { password: values.password, is_admin: Boolean(values.is_admin) }),
        }),
      });
      message.success('User created.');
      setCreating(false);
      createForm.resetFields();
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const openEdit = (user: User) => {
    editForm.setFieldsValue({
      display_name: user.display_name,
      enabled: user.enabled,
      is_admin: user.is_admin,
    });
    setEditing(user);
  };

  const submitEdit = async () => {
    if (!editing) return;
    const values = await editForm.validateFields();
    try {
      await api<User>(`/api/v1/admin/users/${editing.id}`, {
        method: 'PATCH',
        body: JSON.stringify({
          display_name: values.display_name,
          enabled: values.enabled,
          ...(oidcEnabled ? {} : { is_admin: Boolean(values.is_admin) }),
        }),
      });
      message.success('User updated.');
      setEditing(null);
      await load();
    } catch (err) {
      handleError(err);
    }
  };

  const submitReset = async () => {
    if (!resetting) return;
    const values = await resetForm.validateFields();
    try {
      await api<void>(`/api/v1/admin/users/${resetting.id}/password`, {
        method: 'POST',
        body: JSON.stringify({ password: values.password }),
      });
      message.success('Password reset. The user must change it at next login.');
      setResetting(null);
      resetForm.resetFields();
    } catch (err) {
      handleError(err);
    }
  };

  const openProfile = async (user: User) => {
    setProfileUser(user);
    setProfile(null);
    setProfileLoading(true);
    try {
      setProfile(await api<UserProfile>(`/api/v1/admin/users/${user.id}/profile`));
    } catch (err) {
      handleError(err);
      setProfileUser(null);
    } finally {
      setProfileLoading(false);
    }
  };

  const authColumns: ColumnsType<User> = oidcEnabled
    ? [
        {
          title: 'Authentication',
          dataIndex: 'sso_linked',
          render: (linked: boolean) => (
            <Tooltip
              title={
                linked
                  ? 'This account is linked to the identity provider.'
                  : 'Local sign-in is disabled while SSO is on. The account is linked to the identity provider by email on first SSO login.'
              }
            >
              <Tag color={linked ? 'blue' : 'gold'}>
                {linked ? 'SSO linked' : 'Local only'}
              </Tag>
            </Tooltip>
          ),
        },
      ]
    : [
        {
          title: 'Role',
          dataIndex: 'is_admin',
          render: (isAdmin: boolean) => (
            <Tag color={isAdmin ? 'purple' : 'default'}>{isAdmin ? 'Admin' : 'Member'}</Tag>
          ),
        },
        {
          title: 'Password',
          dataIndex: 'must_change_password',
          render: (mustChange: boolean) => (
            <span className="muted">{mustChange ? 'Change required' : 'Set'}</span>
          ),
        },
      ];

  const columns: ColumnsType<User> = [
    {
      title: 'User',
      key: 'user',
      render: (_: unknown, user) => (
        <div className="cell-stack">
          <span className="strong">{user.display_name || user.email}</span>
          <span className="muted small">{user.email}</span>
        </div>
      ),
    },
    ...authColumns,
    {
      title: 'Status',
      dataIndex: 'enabled',
      render: (enabled: boolean) => (
        <Tag color={enabled ? 'green' : 'default'}>{enabled ? 'Active' : 'Disabled'}</Tag>
      ),
    },
    {
      title: '',
      key: 'actions',
      align: 'right',
      render: (_: unknown, user) => (
        <Space size={4} wrap>
          <Button size="small" onClick={() => void openProfile(user)}>
            Profile
          </Button>
          <Button size="small" onClick={() => openEdit(user)}>
            Edit
          </Button>
          {!oidcEnabled ? (
            <Button size="small" onClick={() => setResetting(user)}>
              Reset password
            </Button>
          ) : null}
          <Popconfirm
            title={user.enabled ? 'Disable user' : 'Enable user'}
            description={
              user.enabled
                ? 'The user is signed out and existing kubeconfigs stop working.'
                : 'The user can sign in again.'
            }
            onConfirm={async () => {
              try {
                await api<User>(`/api/v1/admin/users/${user.id}`, {
                  method: 'PATCH',
                  body: JSON.stringify({ enabled: !user.enabled }),
                });
                message.success(user.enabled ? 'User disabled.' : 'User enabled.');
                await load();
              } catch (err) {
                handleError(err);
              }
            }}
          >
            <Button size="small" danger={user.enabled}>
              {user.enabled ? 'Disable' : 'Enable'}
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
        title="Users"
        subtitle="Local users are the source of truth. With OIDC on, the identity provider authenticates and the configured role decides admin status."
        extra={
          <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreating(true)}>
            Add user
          </Button>
        }
      />
      {oidcEnabled ? (
        <Alert
          className="page-alert"
          type="info"
          showIcon
          message="SSO is on"
          description="Admin status comes from the configured SSO role. Local admin flags are hidden and ignored for SSO logins. Local-only accounts cannot sign in while SSO is on; they are linked by email on first SSO login."
        />
      ) : null}
      <Card>
        <Table
          rowKey="id"
          size="small"
          loading={loading}
          columns={columns}
          dataSource={users}
          pagination={false}
        />
      </Card>

      <Modal
        title="Add user"
        open={creating}
        onCancel={() => setCreating(false)}
        onOk={() => void submitCreate()}
        okText="Add user"
        destroyOnClose
      >
        <Form form={createForm} layout="vertical" requiredMark={false}>
          <Form.Item
            label="Email"
            name="email"
            rules={[{ required: true, type: 'email', message: 'Enter a valid email' }]}
          >
            <Input placeholder="person@example.com" />
          </Form.Item>
          <Form.Item label="Display name" name="display_name">
            <Input placeholder="Person Name" />
          </Form.Item>
          {!oidcEnabled ? (
            <Form.Item
              label="Temporary password"
              name="password"
              rules={[{ required: true, min: 8, message: 'Use at least 8 characters' }]}
            >
              <Input.Password autoComplete="new-password" />
            </Form.Item>
          ) : (
            <Alert
              type="info"
              showIcon
              message="Linked by email on first SSO login"
              description="The account is pre-created locally. The person signs in through the identity provider; this row is linked to that identity by email."
            />
          )}
          {!oidcEnabled ? (
            <Form.Item name="is_admin" valuePropName="checked">
              <Checkbox>Local administrator</Checkbox>
            </Form.Item>
          ) : null}
        </Form>
      </Modal>

      <Modal
        title="Edit user"
        open={Boolean(editing)}
        onCancel={() => setEditing(null)}
        onOk={() => void submitEdit()}
        okText="Save changes"
        destroyOnClose
      >
        <Form form={editForm} layout="vertical" requiredMark={false}>
          <Form.Item label="Display name" name="display_name">
            <Input />
          </Form.Item>
          <Form.Item name="enabled" valuePropName="checked">
            <Checkbox>Enabled</Checkbox>
          </Form.Item>
          {!oidcEnabled ? (
            <Form.Item name="is_admin" valuePropName="checked">
              <Checkbox>Local administrator</Checkbox>
            </Form.Item>
          ) : (
            <Alert
              type="info"
              showIcon
              message="Admin status is managed by the identity provider."
            />
          )}
        </Form>
      </Modal>

      <Modal
        title={profileUser ? `Profile: ${profileUser.display_name || profileUser.email}` : 'Profile'}
        open={Boolean(profileUser)}
        onCancel={() => {
          setProfileUser(null);
          setProfile(null);
        }}
        footer={null}
        width={640}
        destroyOnClose
      >
        {profileLoading ? (
          <div className="profile-loading">
            <Spin />
          </div>
        ) : profile ? (
          <Descriptions
            column={1}
            size="small"
            bordered
            items={[
              { key: 'email', label: 'Email', children: profile.user.email },
              {
                key: 'name',
                label: 'Display name',
                children: profile.user.display_name || '—',
              },
              ...(oidcEnabled
                ? [
                    {
                      key: 'auth',
                      label: 'Authentication',
                      children: (
                        <Tag color={profile.user.sso_linked ? 'blue' : 'gold'}>
                          {profile.user.sso_linked ? 'SSO linked' : 'Local only'}
                        </Tag>
                      ),
                    },
                  ]
                : [
                    {
                      key: 'role',
                      label: 'Role',
                      children: (
                        <Tag color={profile.user.is_admin ? 'purple' : 'default'}>
                          {profile.user.is_admin ? 'Admin' : 'Member'}
                        </Tag>
                      ),
                    },
                    {
                      key: 'password',
                      label: 'Password',
                      children: profile.user.must_change_password
                        ? 'Change required'
                        : 'Set',
                    },
                  ]),
              {
                key: 'status',
                label: 'Status',
                children: (
                  <Tag color={profile.user.enabled ? 'green' : 'default'}>
                    {profile.user.enabled ? 'Active' : 'Disabled'}
                  </Tag>
                ),
              },
              {
                key: 'groups',
                label: 'Groups',
                children:
                  (profile.groups ?? []).length > 0 ? (
                    <Space size={4} wrap>
                      {(profile.groups ?? []).map((group) => (
                        <Tag key={group}>{group}</Tag>
                      ))}
                    </Space>
                  ) : (
                    <span className="muted">No groups</span>
                  ),
              },
            ]}
          />
        ) : null}
      </Modal>

      <Modal
        title={resetting ? `Reset password for ${resetting.email}` : 'Reset password'}
        open={Boolean(resetting)}
        onCancel={() => setResetting(null)}
        onOk={() => void submitReset()}
        okText="Reset password"
        destroyOnClose
      >
        <Form form={resetForm} layout="vertical" requiredMark={false}>
          <Form.Item
            label="Temporary password"
            name="password"
            rules={[{ required: true, min: 8, message: 'Use at least 8 characters' }]}
          >
            <Input.Password autoComplete="new-password" />
          </Form.Item>
        </Form>
      </Modal>
    </>
  );
}
