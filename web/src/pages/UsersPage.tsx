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
import { useT } from '../i18n';

interface UsersPageProps {
  oidcEnabled: boolean;
  onSessionExpired: () => void;
}

export default function UsersPage({ oidcEnabled, onSessionExpired }: UsersPageProps) {
  const t = useT();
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
    message.error(err instanceof Error ? err.message : t.common.requestFailed);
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
      message.success(t.users.created);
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
      message.success(t.users.updated);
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
      message.success(t.users.resetDone);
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
          title: t.users.authentication,
          dataIndex: 'sso_linked',
          render: (linked: boolean) => (
            <Tooltip
              title={
                linked
                  ? t.users.linkedTip
                  : t.users.unlinkedTip
              }
            >
              <Tag color={linked ? 'blue' : 'gold'}>
                {linked ? t.users.ssoLinked : t.users.localOnly}
              </Tag>
            </Tooltip>
          ),
        },
      ]
    : [
        {
          title: t.users.role,
          dataIndex: 'is_admin',
          render: (isAdmin: boolean) => (
            <Tag color={isAdmin ? 'purple' : 'default'}>{isAdmin ? t.app.adminRole : t.app.member}</Tag>
          ),
        },
        {
          title: t.users.password,
          dataIndex: 'must_change_password',
          render: (mustChange: boolean) => (
            <span className="muted">{mustChange ? t.users.changeRequired : t.users.set}</span>
          ),
        },
      ];

  const columns: ColumnsType<User> = [
    {
      title: t.users.user,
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
      title: t.common.status,
      dataIndex: 'enabled',
      render: (enabled: boolean) => (
        <Tag color={enabled ? 'green' : 'default'}>{enabled ? t.users.active : t.users.disabled}</Tag>
      ),
    },
    {
      title: '',
      key: 'actions',
      align: 'right',
      render: (_: unknown, user) => (
        <Space size={4} wrap>
          <Button size="small" onClick={() => void openProfile(user)}>
            {t.users.profile}
          </Button>
          <Button size="small" onClick={() => openEdit(user)}>
            {t.common.edit}
          </Button>
          {!oidcEnabled ? (
            <Button size="small" onClick={() => setResetting(user)}>
              {t.users.resetPassword}
            </Button>
          ) : null}
          <Popconfirm
            title={user.enabled ? t.users.disableUser : t.users.enableUser}
            description={
              user.enabled
                ? t.users.disableDescription
                : t.users.enableDescription
            }
            onConfirm={async () => {
              try {
                await api<User>(`/api/v1/admin/users/${user.id}`, {
                  method: 'PATCH',
                  body: JSON.stringify({ enabled: !user.enabled }),
                });
                message.success(user.enabled ? t.users.disabledDone : t.users.enabledDone);
                await load();
              } catch (err) {
                handleError(err);
              }
            }}
          >
            <Button size="small" danger={user.enabled}>
              {user.enabled ? t.users.disable : t.users.enable}
            </Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <>
      <PageHeader
        kicker={t.nav.administration}
        title={t.nav.users}
        subtitle={t.users.subtitle}
        extra={
          <Button type="primary" icon={<PlusOutlined />} onClick={() => setCreating(true)}>
            {t.users.addUser}
          </Button>
        }
      />
      {oidcEnabled ? (
        <Alert
          className="page-alert"
          type="info"
          showIcon
          message={t.users.ssoOn}
          description={t.users.ssoOnDescription}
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
        title={t.users.addUser}
        open={creating}
        onCancel={() => setCreating(false)}
        onOk={() => void submitCreate()}
        okText={t.users.addUser}
        destroyOnClose
      >
        <Form form={createForm} layout="vertical" requiredMark={false}>
          <Form.Item
            label={t.login.email}
            name="email"
            rules={[{ required: true, type: 'email', message: t.users.invalidEmail }]}
          >
            <Input placeholder="person@example.com" />
          </Form.Item>
          <Form.Item label={t.users.displayName} name="display_name">
            <Input placeholder={t.users.displayNamePlaceholder} />
          </Form.Item>
          {!oidcEnabled ? (
            <Form.Item
              label={t.users.temporaryPassword}
              name="password"
              rules={[{ required: true, min: 8, message: t.users.min8 }]}
            >
              <Input.Password autoComplete="new-password" />
            </Form.Item>
          ) : (
            <Alert
              type="info"
              showIcon
              message={t.users.linkByEmail}
              description={t.users.linkByEmailDescription}
            />
          )}
          {!oidcEnabled ? (
            <Form.Item name="is_admin" valuePropName="checked">
              <Checkbox>{t.users.localAdmin}</Checkbox>
            </Form.Item>
          ) : null}
        </Form>
      </Modal>

      <Modal
        title={t.users.editUser}
        open={Boolean(editing)}
        onCancel={() => setEditing(null)}
        onOk={() => void submitEdit()}
        okText={t.users.saveChanges}
        destroyOnClose
      >
        <Form form={editForm} layout="vertical" requiredMark={false}>
          <Form.Item label={t.users.displayName} name="display_name">
            <Input />
          </Form.Item>
          <Form.Item name="enabled" valuePropName="checked">
            <Checkbox>{t.users.enabledCheck}</Checkbox>
          </Form.Item>
          {!oidcEnabled ? (
            <Form.Item name="is_admin" valuePropName="checked">
              <Checkbox>{t.users.localAdmin}</Checkbox>
            </Form.Item>
          ) : (
            <Alert
              type="info"
              showIcon
              message={t.users.adminManaged}
            />
          )}
        </Form>
      </Modal>

      <Modal
        title={profileUser ? t.users.profileTitle(profileUser.display_name || profileUser.email) : t.users.profile}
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
              { key: 'email', label: t.login.email, children: profile.user.email },
              {
                key: 'name',
                label: t.users.displayName,
                children: profile.user.display_name || '—',
              },
              ...(oidcEnabled
                ? [
                    {
                      key: 'auth',
                      label: t.users.authentication,
                      children: (
                        <Tag color={profile.user.sso_linked ? 'blue' : 'gold'}>
                          {profile.user.sso_linked ? t.users.ssoLinked : t.users.localOnly}
                        </Tag>
                      ),
                    },
                  ]
                : [
                    {
                      key: 'role',
                      label: t.users.role,
                      children: (
                        <Tag color={profile.user.is_admin ? 'purple' : 'default'}>
                          {profile.user.is_admin ? t.app.adminRole : t.app.member}
                        </Tag>
                      ),
                    },
                    {
                      key: 'password',
                      label: t.users.password,
                      children: profile.user.must_change_password
                        ? t.users.changeRequired
                        : t.users.set,
                    },
                  ]),
              {
                key: 'status',
                label: t.common.status,
                children: (
                  <Tag color={profile.user.enabled ? 'green' : 'default'}>
                    {profile.user.enabled ? t.users.active : t.users.disabled}
                  </Tag>
                ),
              },
              {
                key: 'groups',
                label: t.app.groups,
                children:
                  (profile.groups ?? []).length > 0 ? (
                    <Space size={4} wrap>
                      {(profile.groups ?? []).map((group) => (
                        <Tag key={group}>{group}</Tag>
                      ))}
                    </Space>
                  ) : (
                    <span className="muted">{t.app.noGroups}</span>
                  ),
              },
            ]}
          />
        ) : null}
      </Modal>

      <Modal
        title={resetting ? t.users.resetTitle(resetting.email) : t.users.resetPassword}
        open={Boolean(resetting)}
        onCancel={() => setResetting(null)}
        onOk={() => void submitReset()}
        okText={t.users.resetPassword}
        destroyOnClose
      >
        <Form form={resetForm} layout="vertical" requiredMark={false}>
          <Form.Item
            label={t.users.temporaryPassword}
            name="password"
            rules={[{ required: true, min: 8, message: t.users.min8 }]}
          >
            <Input.Password autoComplete="new-password" />
          </Form.Item>
        </Form>
      </Modal>
    </>
  );
}
