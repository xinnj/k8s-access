import { useCallback, useEffect, useMemo, useState } from 'react';
import {
  Avatar,
  Button,
  Layout,
  Menu,
  Popover,
  Segmented,
  Spin,
  Tag,
  Tooltip,
  message,
  type MenuProps,
} from 'antd';
import {
  ApiOutlined,
  AuditOutlined,
  CloudServerOutlined,
  ExperimentOutlined,
  LogoutOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  HistoryOutlined,
  RobotOutlined,
  SettingOutlined,
  SafetyCertificateOutlined,
  TeamOutlined,
  ToolOutlined,
  UserOutlined,
} from '@ant-design/icons';
import {
  OIDC_ENABLED,
  fetchAccess,
  fetchMe,
  logout,
  redirectToSSO,
  type ClusterAccess,
  type Me,
} from './api';
import BrandMark from './components/BrandMark';
import { useLanguage, useT } from './i18n';
import { currentMessages } from './i18n/catalog';
import LoginPage from './pages/LoginPage';
import ChangePasswordPage from './pages/ChangePasswordPage';
import MyKubeconfigsPage from './pages/MyKubeconfigsPage';
import UsersPage from './pages/UsersPage';
import GroupsPage from './pages/GroupsPage';
import PoliciesPage from './pages/PoliciesPage';
import ClustersPage from './pages/ClustersPage';
import AuditPage from './pages/AuditPage';
import ClusterPage from './pages/ClusterPage';
import AssistantSettingsPage from './pages/AssistantSettingsPage';
import RetentionSettingsPage from './pages/RetentionSettingsPage';
import SkillsSettingsPage from './pages/SkillsSettingsPage';
import SkillSettingsPage from './pages/SkillSettingsPage';
import MCPServersPage from './pages/MCPServersPage';
import MCPServerSettingsPage from './pages/MCPServerSettingsPage';
import AssistantDebugPage from './pages/AssistantDebugPage';
import AssistantDebugRunPage from './pages/AssistantDebugRunPage';
import {
  ASSISTANT_DEBUG_PATH,
  clusterTabHash,
  parseHash,
  routeHash,
  type AppRoute,
  type AssistantDebugFilter,
} from './routes';
import { readSiderRail, writeSiderRail } from './sider';

const { Sider, Content } = Layout;

function currentRoute(): string {
  const hash = window.location.hash.replace(/^#/, '');
  if (!hash.startsWith('/')) return '/access';
  // Ignore query parameters such as ?cluster=<id> used for deep links.
  return hash.split('?')[0];
}


export default function App() {
  const t = useT();
  const { language, setLanguage } = useLanguage();
  const [me, setMe] = useState<Me | null>(null);
  const [loading, setLoading] = useState(true);
  const [collapsed, setCollapsed] = useState(false);
  const [isMobile, setIsMobile] = useState(false);
  const [siderRail, setSiderRail] = useState(readSiderRail);
  const [route, setRoute] = useState(currentRoute());
  const [parsed, setParsed] = useState<AppRoute>(() => parseHash(window.location.hash));
  const [openKeys, setOpenKeys] = useState<string[]>([]);
  const [profileOpen, setProfileOpen] = useState(false);
  const [navLoaded, setNavLoaded] = useState(false);
  const [accessClusters, setAccessClusters] = useState<ClusterAccess[]>([]);

  const adminItems = useMemo(
    () => [
      { key: '/admin/users', icon: <UserOutlined />, label: t.nav.users },
      { key: '/admin/groups', icon: <TeamOutlined />, label: t.nav.groups },
      { key: '/admin/policies', icon: <SafetyCertificateOutlined />, label: t.nav.policies },
      { key: '/admin/clusters', icon: <CloudServerOutlined />, label: t.nav.clusters },
      { key: '/admin/audit', icon: <AuditOutlined />, label: t.nav.audit },
      {
        key: ASSISTANT_DEBUG_PATH,
        icon: <ApiOutlined />,
        label: t.nav.assistantDebug,
      },
      {
        key: '/settings',
        icon: <SettingOutlined />,
        label: t.nav.settings,
        children: [
          { key: '/settings/ai-provider', icon: <RobotOutlined />, label: t.nav.aiProvider },
          { key: '/settings/skills', icon: <ExperimentOutlined />, label: t.nav.skills },
          { key: '/settings/mcp-servers', icon: <ToolOutlined />, label: t.nav.mcpServers },
          { key: '/settings/retention', icon: <HistoryOutlined />, label: t.nav.retention },
        ],
      },
    ],
    [t],
  );

  const siderCollapsed = isMobile ? collapsed : siderRail;
  // The 64 px icon rail still has visible submenu triggers. The mobile overlay collapses
  // to width 0, where a floating submenu would have nothing to point at.
  const railCollapsed = siderCollapsed && !isMobile;
  const fullyCollapsed = isMobile && collapsed;
  const toggleSider = useCallback(() => {
    if (isMobile) {
      setCollapsed((value) => !value);
      return;
    }
    const next = !siderRail;
    setSiderRail(next);
    writeSiderRail(next);
  }, [isMobile, siderRail]);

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
      setParsed(parseHash(window.location.hash));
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

  // The route opens the relevant submenu; elsewhere the user controls it. The icon rail
  // clears the inline-open state because its submenus are hover popups. The mobile
  // width-0 overlay clears it too: antd would otherwise float a popup with no trigger.
  useEffect(() => {
    if (railCollapsed || fullyCollapsed) {
      setOpenKeys([]);
      return;
    }
    if (route.startsWith('/settings')) {
      setOpenKeys(['/settings']);
    }
  }, [route, railCollapsed, fullyCollapsed]);

  const isAdmin = Boolean(me?.user.is_admin);

  useEffect(() => {
    if (me && !isAdmin && (route.startsWith('/admin') || route.startsWith('/settings'))) {
      window.location.hash = '#/access';
    }
  }, [me, isAdmin, route]);

  // The sidebar needs the clusters for the indented list (D36). It does not show
  // conversation counts.
  const loadConsoleNav = useCallback(async () => {
    try {
      const accessResponse = await fetchAccess();
      setAccessClusters(accessResponse.clusters);
    } catch {
      // The pages report their own errors; the nav keeps the data it already has.
    } finally {
      setNavLoaded(true);
    }
  }, []);

  useEffect(() => {
    if (!me) return;
    void loadConsoleNav();
  }, [me, loadConsoleNav]);

  const accessNavClusters = useMemo(
    () => accessClusters.filter((cluster) => cluster.has_access && !cluster.disabled),
    [accessClusters],
  );

  // #/ is the cluster workspace. Pick the first reachable cluster once the nav is loaded;
  // with none, fall back to the kubeconfig cleanup page.
  useEffect(() => {
    if (parsed.name !== 'home' || loading || !me || !navLoaded) return;
    const first = accessNavClusters[0];
    const target = first ? `#/cluster/${first.id}` : '#/access';
    if (window.location.hash === target) return;
    window.history.replaceState(null, '', target);
    setParsed(parseHash(target));
    setRoute(currentRoute());
  }, [parsed.name, loading, me, navLoaded, accessNavClusters]);

  // Old console bookmarks keep their conversation. replaceState keeps the legacy URL out of
  // the Back history, so Back does not bounce the user forward again.
  useEffect(() => {
    if (parsed.name !== 'legacyConsole') return;
    const target = clusterTabHash(parsed.clusterID, 'console', parsed.conversation);
    window.history.replaceState(null, '', target);
    setParsed(parseHash(target));
    setRoute(currentRoute());
  }, [parsed]);

  // Bare #/console opens the first accessible cluster's Console tab; the workspace decides
  // whether that tab exists. With no clusters, the cleanup page explains where to go.
  useEffect(() => {
    if (parsed.name !== 'consoleHome' || loading || !me || !navLoaded) return;
    const first = accessNavClusters[0];
    const target = first ? clusterTabHash(first.id, 'console') : '#/access';
    window.history.replaceState(null, '', target);
    setParsed(parseHash(target));
    setRoute(currentRoute());
    if (!first) message.info(t.app.noClusterForConsole);
  }, [parsed.name, loading, me, navLoaded, accessNavClusters, t]);

  const clusterItems = useMemo(
    () =>
      accessNavClusters.map((cluster) => {
        const name = <span className="console-nav-name">{cluster.name}</span>;
        return {
          key: `/cluster/${cluster.id}`,
          icon: <span className="console-nav-dot" aria-hidden="true" />,
          label: (
            <span className="console-nav-cluster">
              {cluster.description ? (
                <Tooltip title={cluster.description} placement="right">
                  {name}
                </Tooltip>
              ) : (
                name
              )}
              {cluster.validation_state !== 'Ready' ? (
                <Tag color="gold" className="console-nav-status">
                  {cluster.validation_state}
                </Tag>
              ) : null}
            </span>
          ),
        };
      }),
    [accessNavClusters],
  );

  const navigate = useCallback((hash: string, options?: { replace?: boolean }) => {
    if (options?.replace) {
      // A redirect must not consume Back: replace the entry and update the hash state by
      // hand, because replaceState does not fire hashchange.
      window.history.replaceState(null, '', hash);
      setParsed(parseHash(hash));
      setRoute(currentRoute());
      return;
    }
    window.location.hash = hash;
  }, []);

  const menuItems = useMemo(() => {
    const items: NonNullable<MenuProps['items']> = [];
    if (clusterItems.length > 0) {
      items.push({ type: 'group' as const, label: t.nav.clusters, children: clusterItems });
    }
    if (isAdmin) {
      items.push({ type: 'group' as const, label: t.nav.administration, children: adminItems });
    }
    return items;
  }, [clusterItems, isAdmin, adminItems, t]);

  const selectedKeys = useMemo(() => {
    if (parsed.name === 'cluster') return [`/cluster/${parsed.clusterID}`];
    if (parsed.name === 'assistantDebug') return [ASSISTANT_DEBUG_PATH];
    if (route.startsWith('/settings/skills')) return ['/settings/skills'];
    if (route.startsWith('/settings/mcp-servers')) return ['/settings/mcp-servers'];
    return [route];
  }, [parsed, route]);

  // Stable identity: page effects use it as a dependency, and a new function on every
  // App render would refetch their data (and reset in-progress form edits).
  const sessionExpired = useCallback(() => {
    setMe(null);
    if (OIDC_ENABLED) {
      redirectToSSO();
    } else {
      message.warning(currentMessages().app.sessionExpired);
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
          message.success(t.app.passwordChanged);
        }}
      />
    );
  }

  // #/access and unknown routes fall back to the kubeconfig cleanup page.
  let page = <MyKubeconfigsPage onSessionExpired={sessionExpired} isAdmin={isAdmin} />;
  if (parsed.name === 'cluster') {
    page = (
      <ClusterPage
        clusterID={parsed.clusterID}
        tab={parsed.tab}
        conversation={parsed.conversation}
        isAdmin={isAdmin}
        onNavigate={navigate}
        onSessionExpired={sessionExpired}
      />
    );
  } else if (parsed.name === 'assistantDebug') {
    const debugRoute = parsed;
    const setFilter = (filter: AssistantDebugFilter) => {
      navigate(
        routeHash({ name: 'assistantDebug', runID: debugRoute.runID, filter }),
        { replace: true },
      );
    };
    page = debugRoute.runID ? (
      <AssistantDebugRunPage
        runID={debugRoute.runID}
        onBack={() =>
          navigate(routeHash({ name: 'assistantDebug', runID: '', filter: debugRoute.filter }))
        }
        onSessionExpired={sessionExpired}
      />
    ) : (
      <AssistantDebugPage
        filter={debugRoute.filter}
        onFilterChange={setFilter}
        onOpenRun={(runId) =>
          navigate(
            routeHash({ name: 'assistantDebug', runID: runId, filter: debugRoute.filter }),
          )
        }
        onSessionExpired={sessionExpired}
      />
    );
  } else if (parsed.name === 'admin' || parsed.name === 'settings') {
    const skillPrefix = '/settings/skills/';
    const mcpPrefix = '/settings/mcp-servers/';
    if (parsed.path.startsWith(skillPrefix)) {
      const skillId = decodeURIComponent(parsed.path.slice(skillPrefix.length));
      page = <SkillSettingsPage skillId={skillId} onSessionExpired={sessionExpired} />;
    } else if (parsed.path.startsWith(mcpPrefix)) {
      const serverId = decodeURIComponent(parsed.path.slice(mcpPrefix.length));
      page = <MCPServerSettingsPage serverId={serverId} onSessionExpired={sessionExpired} />;
    } else switch (parsed.path) {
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
      case '/settings/ai-provider':
      case '/admin/assistant':
        page = <AssistantSettingsPage onSessionExpired={sessionExpired} />;
        break;
      case '/settings/skills':
        page = <SkillsSettingsPage onSessionExpired={sessionExpired} />;
        break;
      case '/settings/mcp-servers':
        page = <MCPServersPage onSessionExpired={sessionExpired} />;
        break;
      case '/settings/retention':
        page = <RetentionSettingsPage onSessionExpired={sessionExpired} />;
        break;
      default:
        page = <MyKubeconfigsPage onSessionExpired={sessionExpired} isAdmin={isAdmin} />;
    }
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
        collapsed={siderCollapsed}
        collapsedWidth={isMobile ? 0 : 64}
        trigger={null}
        breakpoint="lg"
        onBreakpoint={(broken) => {
          setIsMobile(broken);
          if (broken) setCollapsed(true);
        }}
      >
        <div className={`brand sider-brand${siderCollapsed ? ' rail' : ''}`}>
          {!siderCollapsed ? <BrandMark size={28} /> : null}
          {!siderCollapsed ? (
            <span>
              k8s-access
              <span className="brand-sub">{t.app.brandSub}</span>
            </span>
          ) : null}
          <button
            type="button"
            className="sider-toggle"
            aria-label={siderCollapsed ? t.app.expandSidebar : t.app.collapseSidebar}
            onClick={toggleSider}
          >
            {siderCollapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
          </button>
        </div>
        <Menu
          theme="dark"
          mode="inline"
          selectedKeys={selectedKeys}
          // Keep the cluster list open while the sidebar is visible. When the sidebar has
          // collapsed to width 0, antd renders an open submenu as a floating popup with
          // no visible trigger to close it, so the list must be closed then.
          openKeys={openKeys}
          inlineCollapsed={railCollapsed}
          onOpenChange={(keys) => {
            if (!fullyCollapsed) setOpenKeys(keys);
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
            title={t.app.yourProfile}
            open={profileOpen}
            onOpenChange={(open) => {
              setProfileOpen(open);
              if (open) void loadMe();
            }}
            content={
              <div className="profile-popover">
                <div className="profile-name">{me.user.display_name || me.user.email}</div>
                <div className="profile-email">{me.user.email}</div>
                <div className="profile-meta">
                  <span>{t.app.role}</span>
                  <span>{isAdmin ? t.app.administrator : t.app.member}</span>
                </div>
                <div className="profile-meta">
                  <span>{t.app.signIn}</span>
                  <span>{me.auth_method === 'oidc' ? t.app.sso : t.app.localPassword}</span>
                </div>
                <div className="profile-meta">
                  <span>{t.app.language}</span>
                  <Segmented
                    size="small"
                    className="profile-language"
                    value={language}
                    options={[
                      { value: 'en', label: t.language.english },
                      { value: 'zh-CN', label: t.language.chinese },
                    ]}
                    onChange={(value) => setLanguage(value as 'en' | 'zh-CN')}
                  />
                </div>
                <div className="profile-groups-label">{t.app.groups}</div>
                <div className="profile-groups">
                  {(me.groups ?? []).length > 0 ? (
                    (me.groups ?? []).map((group) => <Tag key={group}>{group}</Tag>)
                  ) : (
                    <span className="muted small">{t.app.noGroups}</span>
                  )}
                </div>
                <a
                  className="profile-link"
                  href="#/access"
                  onClick={() => setProfileOpen(false)}
                >
                  {t.app.myKubeconfigs}
                </a>
              </div>
            }
          >
            <button
              type="button"
              className="sider-user sider-user-button"
              aria-label={t.app.openProfile}
              title={railCollapsed ? t.app.profile : undefined}
            >
              <Avatar size={32} className="user-avatar">
                {initials}
              </Avatar>
              <div className="sider-user-text">
                <span className="sider-user-name">{me.user.display_name || me.user.email}</span>
                <span className="sider-user-role">{isAdmin ? t.app.administrator : t.app.member}</span>
              </div>
            </button>
          </Popover>
          <Tooltip title={railCollapsed ? t.app.signOut : undefined} placement="right">
            <Button
              type="text"
              icon={<LogoutOutlined />}
              className="sign-out"
              aria-label={t.app.signOut}
              onClick={logout}
            >
              {t.app.signOut}
            </Button>
          </Tooltip>
        </div>
      </Sider>
      <Layout>
        <Content
          className={`app-content${
            parsed.name === 'cluster'
              ? ' app-content-cluster'
              : route === '/console'
                ? ' app-content-console'
                : ''
          }`}
        >
          <div className="mobile-bar">
            <Button
              type="text"
              icon={collapsed ? <MenuUnfoldOutlined /> : <MenuFoldOutlined />}
              onClick={() => setCollapsed((value) => !value)}
            />
            <BrandMark size={20} />
            <span className="mobile-brand">k8s-access</span>
            <Tag color={isAdmin ? 'purple' : 'default'}>{isAdmin ? t.app.adminRole : t.app.member}</Tag>
          </div>
          {page}
        </Content>
      </Layout>
    </Layout>
  );
}
