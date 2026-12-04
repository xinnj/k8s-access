import { useEffect, useMemo, useState } from 'react';
import { Avatar, Button, Layout, Menu, Popover, Spin, Tag, message } from 'antd';
import {
  AppstoreOutlined,
  AuditOutlined,
  CloudServerOutlined,
  CodeOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  RobotOutlined,
  SafetyCertificateOutlined,
  TeamOutlined,
  UserOutlined,
} from '@ant-design/icons';
import { OIDC_ENABLED, fetchConsoleStatus, fetchMe, logout, redirectToSSO, type Me } from './api';
import BrandMark from './components/BrandMark';
import LoginPage from './pages/LoginPage';
import ChangePasswordPage from './pages/ChangePasswordPage';
import AccessPage from './pages/AccessPage';
import UsersPage from './pages/UsersPage';
import GroupsPage from './pages/GroupsPage';
import PoliciesPage from './pages/PoliciesPage';
import ClustersPage from './pages/ClustersPage';
import AuditPage from './pages/AuditPage';
import ConsolePage from './pages/ConsolePage';
import AssistantSettingsPage from './pages/AssistantSettingsPage';

const { Sider, Content } = Layout;

const userItems = [{ key: '/access', icon: <AppstoreOutlined />, label: 'My access' }];
const adminItems = [
  { key: '/admin/users', icon: <UserOutlined />, label: 'Users' },
  { key: '/admin/groups', icon: <TeamOutlined />, label: 'Groups' },
  { key: '/admin/policies', icon: <SafetyCertificateOutlined />, label: 'Policies' },
  { key: '/admin/clusters', icon: <CloudServerOutlined />, label: 'Clusters' },
  { key: '/admin/audit', icon: <AuditOutlined />, label: 'Audit' },
  { key: '/admin/assistant', icon: <RobotOutlined />, label: 'AI provider' },
];

function currentRoute(): string {
  const hash = window.location.hash.replace(/^#/, '');
  if (!hash.startsWith('/')) return '/access';
  // Ignore query parameters such as ?cluster=<id> used for deep links.
  return hash.split('?')[0];
}

export default function App() {
  const [me, setMe] = useState<Me | null>(null);
  const [loading, setLoading] = useState(true);
  const [collapsed, setCollapsed] = useState(false);
  const [route, setRoute] = useState(currentRoute());
  const [consoleAvailable, setConsoleAvailable] = useState(false);

  const loadMe = async () => {
    try {
      setMe(await fetchMe());
    } catch {
      setMe(null);
      if (OIDC_ENABLED) {
        redirectToSSO();
      }
    } finally {
      setLoading(false);
    }
  };

  useEffect(() => {
    void loadMe();
    const onHashChange = () => setRoute(currentRoute());
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  const isAdmin = Boolean(me?.user.is_admin);
  useEffect(() => {
    if (!me) return;
    let cancelled = false;
    // The console entry is hidden only when the console cannot run at all; AI being off
    // does not remove it, because typed commands still work.
    void fetchConsoleStatus()
      .then((status) => {
        if (!cancelled) setConsoleAvailable(status.console_available);
      })
      .catch(() => {
        if (!cancelled) setConsoleAvailable(false);
      });
    return () => {
      cancelled = true;
    };
  }, [me]);

  useEffect(() => {
    if (me && !isAdmin && route.startsWith('/admin')) {
      window.location.hash = '#/access';
    }
  }, [me, isAdmin, route]);

  const menuItems = useMemo(
    () => [
      ...userItems,
      ...(consoleAvailable
        ? [{ key: '/console', icon: <CodeOutlined />, label: 'Cluster console' }]
        : []),
      ...(isAdmin ? [{ type: 'group' as const, label: 'Administration', children: adminItems }] : []),
    ],
    [isAdmin, consoleAvailable],
  );

  const sessionExpired = () => {
    setMe(null);
    if (OIDC_ENABLED) {
      redirectToSSO();
    } else {
      message.warning('Your session has expired. Please sign in again.');
    }
  };

  if (loading) {
    return (
      <div className="full-loader">
        <Spin size="large" />
      </div>
    );
  }

  if (!me) {
    return <LoginPage onLogin={setMe} />;
  }

  if (me.user.must_change_password && me.auth_method === 'local') {
    return (
      <ChangePasswordPage
        onDone={() => {
          setMe(null);
          message.success('Password changed. Sign in again.');
        }}
      />
    );
  }

  let page = <AccessPage onSessionExpired={sessionExpired} />;
  switch (route) {
    case '/admin/users':
      page = <UsersPage oidcEnabled={OIDC_ENABLED} onSessionExpired={sessionExpired} />;
      break;
    case '/admin/groups':
      page = <GroupsPage onSessionExpired={sessionExpired} />;
      break;
    case '/admin/policies':
      page = <PoliciesPage onSessionExpired={sessionExpired} />;
      break;
    case '/admin/clusters':
      page = <ClustersPage onSessionExpired={sessionExpired} />;
      break;
    case '/admin/audit':
      page = <AuditPage onSessionExpired={sessionExpired} />;
      break;
    case '/console':
      page = <ConsolePage onSessionExpired={sessionExpired} isAdmin={isAdmin} />;
      break;
    case '/admin/assistant':
      page = <AssistantSettingsPage onSessionExpired={sessionExpired} />;
      break;
    default:
      page = <AccessPage onSessionExpired={sessionExpired} />;
  }

  const initials = (me.user.display_name || me.user.email)
    .split(/\s+/)
    .filter(Boolean)
    .map((part) => part[0])
    .join('')
    .slice(0, 2)
    .toUpperCase();

  return (
    <Layout className="app-shell">
      <Sider
        className="app-sider"
        width={236}
        collapsible
        collapsed={collapsed}
        collapsedWidth={0}
        trigger={null}
        breakpoint="lg"
        onBreakpoint={(broken) => setCollapsed(broken)}
      >
        <div className="brand sider-brand">
          <BrandMark size={28} />
          <span>
            k8s-access
            <span className="brand-sub">Access platform</span>
          </span>
        </div>
        <Menu
          theme="dark"
          mode="inline"
          selectedKeys={[route]}
          items={menuItems}
          onClick={({ key }) => {
            window.location.hash = `#${key}`;
            if (window.innerWidth < 992) {
              setCollapsed(true);
            }
          }}
          className="sider-menu"
        />
        <div className="sider-footer">
          <Popover
            trigger="click"
            placement="rightTop"
            title="Your profile"
            onOpenChange={(open) => {
              if (open) void loadMe();
            }}
            content={
              <div className="profile-popover">
                <div className="profile-name">{me.user.display_name || me.user.email}</div>
                <div className="profile-email">{me.user.email}</div>
                <div className="profile-meta">
                  <span>Role</span>
                  <span>{isAdmin ? 'Administrator' : 'Member'}</span>
                </div>
                <div className="profile-meta">
                  <span>Sign-in</span>
                  <span>{me.auth_method === 'oidc' ? 'SSO' : 'Local password'}</span>
                </div>
                <div className="profile-groups-label">Groups</div>
                <div className="profile-groups">
                  {(me.groups ?? []).length > 0 ? (
                    (me.groups ?? []).map((group) => <Tag key={group}>{group}</Tag>)
                  ) : (
                    <span className="muted small">No groups</span>
                  )}
                </div>
              </div>
            }
          >
            <button
              type="button"
              className="sider-user sider-user-button"
              aria-label="Open profile"
            >
              <Avatar size={32} className="user-avatar">
                {initials}
              </Avatar>
              <div className="sider-user-text">
                <span className="sider-user-name">{me.user.display_name || me.user.email}</span>
                <span className="sider-user-role">{isAdmin ? 'Administrator' : 'Member'}</span>
              </div>
            </button>
          </Popover>
          <Button
            type="text"
            icon={<LogoutOutlined />}
            className="sign-out"
            onClick={logout}
          >
            Sign out
          </Button>
        </div>
      </Sider>
      <Layout>
        <Content className="app-content">
          <div className="mobile-bar">
            <Button
              type="text"
              icon={collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
              onClick={() => setCollapsed((value) => !value)}
            />
            <BrandMark size={20} />
            <span className="mobile-brand">k8s-access</span>
            <Tag color={isAdmin ? 'purple' : 'default'}>{isAdmin ? 'Admin' : 'Member'}</Tag>
          </div>
          {page}
        </Content>
      </Layout>
    </Layout>
  );
}
