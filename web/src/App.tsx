import { useCallback, useEffect, useMemo, useState } from 'react';
import { Avatar, Button, Layout, Menu, Popover, Spin, Tag, message, type MenuProps } from 'antd';
import {
  AppstoreOutlined,
  AuditOutlined,
  CloudServerOutlined,
  CodeOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  HistoryOutlined,
  RobotOutlined,
  SettingOutlined,
  SafetyCertificateOutlined,
  TeamOutlined,
  UserOutlined,
} from '@ant-design/icons';
import {
  OIDC_ENABLED,
  fetchConsoleClusters,
  fetchConsoleStatus,
  fetchConversations,
  fetchMe,
  logout,
  redirectToSSO,
  type ConsoleCluster,
  type Me,
} from './api';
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
import RetentionSettingsPage from './pages/RetentionSettingsPage';

const { Sider, Content } = Layout;

const userItems = [{ key: '/access', icon: <AppstoreOutlined />, label: 'My access' }];
const adminItems = [
  { key: '/admin/users', icon: <UserOutlined />, label: 'Users' },
  { key: '/admin/groups', icon: <TeamOutlined />, label: 'Groups' },
  { key: '/admin/policies', icon: <SafetyCertificateOutlined />, label: 'Policies' },
  { key: '/admin/clusters', icon: <CloudServerOutlined />, label: 'Clusters' },
  { key: '/admin/audit', icon: <AuditOutlined />, label: 'Audit' },
  {
    key: '/settings',
    icon: <SettingOutlined />,
    label: 'Settings',
    children: [
      { key: '/settings/ai-provider', icon: <RobotOutlined />, label: 'AI provider' },
      { key: '/settings/retention', icon: <HistoryOutlined />, label: 'Retention' },
    ],
  },
];

function currentRoute(): string {
  const hash = window.location.hash.replace(/^#/, '');
  if (!hash.startsWith('/')) return '/access';
  // Ignore query parameters such as ?cluster=<id> used for deep links.
  return hash.split('?')[0];
}

/** The cluster named in the console hash, e.g. #/console?cluster=c1. */
function clusterFromHash(): string {
  const query = window.location.hash.replace(/^#/, '').split('?')[1] ?? '';
  return new URLSearchParams(query).get('cluster') ?? '';
}

export default function App() {
  const [me, setMe] = useState<Me | null>(null);
  const [loading, setLoading] = useState(true);
  const [collapsed, setCollapsed] = useState(false);
  const [route, setRoute] = useState(currentRoute());
  const [openKeys, setOpenKeys] = useState<string[]>([]);
  const [selectedCluster, setSelectedCluster] = useState(clusterFromHash());
  const [consoleAvailable, setConsoleAvailable] = useState(false);
  const [clusters, setClusters] = useState<ConsoleCluster[]>([]);
  const [clusterCounts, setClusterCounts] = useState<Record<string, number>>({});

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
    const onHashChange = () => {
      setRoute(currentRoute());
      // The route alone does not change when only the cluster does, so track it too.
      setSelectedCluster(clusterFromHash());
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // The AI provider page moved under Settings. Keep old links working without a
  // back-button entry that would bounce the user forward again.
  useEffect(() => {
    if (route !== '/admin/assistant') return;
    window.history.replaceState(null, '', '#/settings/ai-provider');
    setRoute('/settings/ai-provider');
  }, [route]);

  // The route opens the relevant submenu; elsewhere the user controls it. The console
  // must close when the sidebar collapses: at width 0 antd would float a popup with no
  // visible trigger.
  useEffect(() => {
    if (collapsed) {
      setOpenKeys([]);
      return;
    }
    if (route === '/console') {
      setOpenKeys(['/console']);
      return;
    }
    if (route.startsWith('/settings')) {
      setOpenKeys(['/settings']);
    }
  }, [route, collapsed]);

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
    if (me && !isAdmin && (route.startsWith('/admin') || route.startsWith('/settings'))) {
      window.location.hash = '#/access';
    }
  }, [me, isAdmin, route]);

  // The sidebar needs the clusters for the indented list (D36) and their active
  // conversation counts. The console page refreshes this after it creates or removes a
  // conversation, so the numbers do not go stale.
  const loadConsoleNav = useCallback(async () => {
    try {
      const [clusterResponse, conversationResponse] = await Promise.all([
        fetchConsoleClusters(),
        fetchConversations(),
      ]);
      setClusters(clusterResponse.clusters);
      const counts: Record<string, number> = {};
      for (const conversation of conversationResponse.conversations) {
        counts[conversation.cluster_id] = (counts[conversation.cluster_id] ?? 0) + 1;
      }
      setClusterCounts(counts);
    } catch {
      // The console page reports its own errors; the nav keeps the data it already has.
    }
  }, []);

  useEffect(() => {
    if (!me || !consoleAvailable) return;
    void loadConsoleNav();
  }, [me, consoleAvailable, loadConsoleNav]);

  const clusterItems = useMemo(
    () =>
      clusters.map((cluster) => ({
        key: `/console?cluster=${cluster.id}`,
        label: (
          <span className="console-nav-cluster">
            <span className="console-nav-dot" aria-hidden="true" />
            <span className="console-nav-name">{cluster.name}</span>
            {clusterCounts[cluster.id] ? (
              <span className="console-nav-count">{clusterCounts[cluster.id]}</span>
            ) : null}
          </span>
        ),
      })),
    [clusters, clusterCounts],
  );

  const menuItems = useMemo(() => {
    let consoleItem: NonNullable<MenuProps['items']>[number] | null = null;
    if (consoleAvailable) {
      consoleItem = {
        key: '/console',
        icon: <CodeOutlined />,
        label: (
          <span
            className="console-nav-label"
            onClick={() => {
              window.location.hash = '#/console';
            }}
          >
            Cluster console
          </span>
        ),
        ...(clusterItems.length > 0 ? { children: clusterItems } : {}),
      };
    }
    return [
      ...userItems,
      ...(consoleItem ? [consoleItem] : []),
      ...(isAdmin ? [{ type: 'group' as const, label: 'Administration', children: adminItems }] : []),
    ];
  }, [isAdmin, consoleAvailable, clusterItems]);

  // The selected cluster's own key highlights that row; the submenu title highlights
  // too, because Ant Design marks a submenu selected when one of its children is.
  const selectedKeys = useMemo(() => {
    if (route !== '/console') return [route];
    if (selectedCluster && clusters.some((cluster) => cluster.id === selectedCluster)) {
      return [`/console?cluster=${selectedCluster}`];
    }
    return ['/console'];
  }, [route, selectedCluster, clusters]);

  // Stable identity: page effects use it as a dependency, and a new function on every
  // App render would refetch their data (and reset in-progress form edits).
  const sessionExpired = useCallback(() => {
    setMe(null);
    if (OIDC_ENABLED) {
      redirectToSSO();
    } else {
      message.warning('Your session has expired. Please sign in again.');
    }
  }, []);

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
      page = (
        <ConsolePage
          onSessionExpired={sessionExpired}
          isAdmin={isAdmin}
          clusters={clusters}
          onConversationsChanged={() => void loadConsoleNav()}
        />
      );
      break;
    case '/settings/ai-provider':
    case '/admin/assistant':
      page = <AssistantSettingsPage onSessionExpired={sessionExpired} />;
      break;
    case '/settings/retention':
      page = <RetentionSettingsPage onSessionExpired={sessionExpired} />;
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
          selectedKeys={selectedKeys}
          // Keep the cluster list open while the sidebar is visible. When the sidebar has
          // collapsed to width 0, antd renders an open submenu as a floating popup with
          // no visible trigger to close it, so the list must be closed then.
          openKeys={openKeys}
          onOpenChange={(keys) => {
            if (!collapsed) setOpenKeys(keys);
          }}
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
        <Content className={`app-content${route === '/console' ? ' app-content-console' : ''}`}>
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
