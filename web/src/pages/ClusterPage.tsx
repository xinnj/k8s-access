import { useCallback, useEffect, useMemo, useState } from 'react';
import { Alert, Button, Spin, Tag, message } from 'antd';
import {
  ApiError,
  fetchAccess,
  fetchConsoleClusters,
  fetchConsoleStatus,
  fetchManageStatus,
  type AccessResponse,
  type ConsoleCluster,
  type ManageStatus,
} from '../api';
import {
  availableClusterTabs,
  hasReadPermission,
  readRememberedTab,
  resolveClusterTab,
  writeRememberedTab,
} from '../cluster/tabs';
import { useT } from '../i18n';
import { clusterTabHash, type ClusterTab } from '../routes';
import AccessPanel from '../access/AccessPanel';
import ConsolePage from './ConsolePage';
import ManagePage from './ManagePage';

interface ClusterPageProps {
  clusterID: string;
  tab: ClusterTab | null;
  conversation: string;
  isAdmin?: boolean;
  onNavigate: (hash: string, options?: { replace?: boolean }) => void;
  onSessionExpired: () => void;
}

export default function ClusterPage({
  clusterID,
  tab,
  conversation,
  isAdmin = false,
  onNavigate,
  onSessionExpired,
}: ClusterPageProps) {
  const t = useT();
  const [access, setAccess] = useState<AccessResponse | null>(null);
  const [consoleClusters, setConsoleClusters] = useState<ConsoleCluster[]>([]);
  const [consoleAvailable, setConsoleAvailable] = useState(false);
  const [manageStatus, setManageStatus] = useState<ManageStatus | null>(null);
  const [manageStatusLoaded, setManageStatusLoaded] = useState(false);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  // Panes are kept mounted per cluster. Keying the state by cluster makes a switch start
  // from an empty set in the same render, instead of clearing it in an effect after the
  // active-tab effect has already run (which left the new cluster blank until reload).
  const [visitedState, setVisitedState] = useState<{ clusterID: string; tabs: ClusterTab[] }>({
    clusterID,
    tabs: [],
  });

  const load = useCallback(
    async (showSpinner = false) => {
      if (showSpinner) setLoading(true);
      setError('');
      try {
        const [accessResponse, consoleResponse, status] = await Promise.all([
          fetchAccess(),
          fetchConsoleClusters().catch(() => ({ clusters: [] as ConsoleCluster[] })),
          fetchConsoleStatus().catch(() => null),
        ]);
        setAccess(accessResponse);
        setConsoleClusters(consoleResponse.clusters ?? []);
        setConsoleAvailable(Boolean(status?.console_available));
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          onSessionExpired();
          return;
        }
        setError(err instanceof Error ? err.message : t.clusterPage.loadFailed);
      } finally {
        setLoading(false);
      }
    },
    [clusterID, onSessionExpired],
  );

  useEffect(() => {
    void load(true);
  }, [load]);

  // Manage availability is the server's decision (runtime flag plus sidecar health),
  // not the Phase 1 window variable. Fetch it once per mount; any failure hides the
  // tab (fail closed) and the default resolution falls through to Console/Access.
  useEffect(() => {
    let cancelled = false;
    fetchManageStatus()
      .then((status) => {
        if (!cancelled) setManageStatus(status);
      })
      .catch(() => {
        // Fail closed: no Manage tab when the status cannot be read.
      })
      .finally(() => {
        if (!cancelled) setManageStatusLoaded(true);
      });
    return () => {
      cancelled = true;
    };
  }, []);

  const cluster = access?.clusters.find((item) => item.id === clusterID) ?? null;
  const consoleCluster = consoleClusters.find((item) => item.id === clusterID) ?? null;
  const manageAvailable = Boolean(manageStatus?.enabled && manageStatus?.available);
  const tabs = useMemo(
    () =>
      cluster
        ? availableClusterTabs({
            hasAccess: cluster.has_access,
            hasReadAccess: hasReadPermission(cluster.grants),
            disabled: cluster.disabled,
            validationState: cluster.validation_state,
            consoleAvailable,
            consoleCluster: Boolean(consoleCluster),
            manageAvailable,
          })
        : [],
    [cluster, consoleAvailable, consoleCluster, manageAvailable],
  );
  const rememberedTab = readRememberedTab(clusterID);
  const activeTab = resolveClusterTab(tab, rememberedTab, tabs);
  const visited = visitedState.clusterID === clusterID ? visitedState.tabs : [];
  // Mount the active pane in the same render as a tab or cluster change; the effect below
  // only records it for later switches. Waiting for that effect left a blank pane first.
  const mountedTabs =
    activeTab && !visited.includes(activeTab) ? [...visited, activeTab] : visited;

  // Stable identity: ConsolePage's data effects depend on this callback. An inline arrow
  // would change on every render and make the conversation detail refetch on each one.
  const handleConversationChange = useCallback(
    (id: string) => onNavigate(clusterTabHash(clusterID, 'console', id)),
    [clusterID, onNavigate],
  );

  useEffect(() => {
    if (loading || !manageStatusLoaded || !cluster || !activeTab || tab === activeTab) return;
    // A direct link to a tab this cluster cannot show is replaced, not pushed, and it says
    // why: silently swapping tabs is an anti-goal.
    if (tab) {
      message.info(t.clusterPage.tabNotAvailable(t.clusterPage.tabs[tab], t.clusterPage.tabs[activeTab]));
    }
    onNavigate(clusterTabHash(clusterID, activeTab, conversation), { replace: true });
  }, [
    loading,
    manageStatusLoaded,
    cluster,
    activeTab,
    tab,
    clusterID,
    conversation,
    onNavigate,
    t,
  ]);

  // Remember the active tab per cluster so a bare cluster link restores it later.
  useEffect(() => {
    if (loading || !manageStatusLoaded || !activeTab) return;
    writeRememberedTab(clusterID, activeTab);
  }, [loading, manageStatusLoaded, activeTab, clusterID]);

  useEffect(() => {
    if (loading || !manageStatusLoaded || !activeTab) return;
    setVisitedState((current) => {
      const currentTabs = current.clusterID === clusterID ? current.tabs : [];
      if (currentTabs.includes(activeTab)) return current;
      return { clusterID, tabs: [...currentTabs, activeTab] };
    });
  }, [loading, manageStatusLoaded, activeTab, clusterID]);

  if (loading || !manageStatusLoaded) {
    return (
      <div className="cluster-unavailable">
        <Spin />
      </div>
    );
  }

  if (error) {
    return (
      <div className="cluster-unavailable">
        <Alert type="error" showIcon message={error} />
        <Button onClick={() => onNavigate('#/')}>{t.clusterPage.backToClusters}</Button>
      </div>
    );
  }

  if (!cluster || !cluster.has_access || cluster.disabled || !activeTab) {
    return (
      <div className="cluster-unavailable">
        <Alert
          type="warning"
          showIcon
          message={t.clusterPage.unavailableTitle}
          description={t.clusterPage.unavailableDescription}
        />
        <Button onClick={() => onNavigate('#/')}>{t.clusterPage.backToClusters}</Button>
      </div>
    );
  }

  return (
    <div className="cluster-workspace">
      <div className="cluster-strip">
        <div className="cluster-crumb">
          <div className="cluster-identity">
            <strong>{cluster.name}</strong>
            {cluster.description ? (
              <span className="cluster-description" title={cluster.description}>
                {cluster.description}
              </span>
            ) : null}
          </div>
          <div className="cluster-tags">
            <Tag color={cluster.validation_state === 'Ready' ? 'green' : 'gold'}>
              {cluster.validation_state}
            </Tag>
            <Tag color={cluster.access_mode === 'tunnel' ? 'cyan' : cluster.access_mode === 'local' ? 'purple' : 'blue'}>
              {cluster.access_mode}
            </Tag>
          </div>
        </div>
        <div className="cluster-pills" role="tablist" aria-label={t.clusterPage.tabsLabel}>
          {tabs.map((item) => (
            <button
              key={item}
              type="button"
              role="tab"
              aria-selected={activeTab === item}
              className={`cluster-pill${activeTab === item ? ' active' : ''}`}
              onClick={() => onNavigate(clusterTabHash(clusterID, item, conversation))}
            >
              {t.clusterPage.tabs[item]}
            </button>
          ))}
        </div>
      </div>

      <div className="cluster-panes">
        {mountedTabs.includes('manage') ? (
          <div
            className="cluster-pane cluster-pane-manage"
            role="tabpanel"
            hidden={activeTab !== 'manage'}
          >
            <ManagePage key={cluster.id} cluster={cluster} />
          </div>
        ) : null}
        {mountedTabs.includes('console') && consoleCluster ? (
          <div
            className="cluster-pane cluster-pane-console"
            role="tabpanel"
            hidden={activeTab !== 'console'}
          >
            <ConsolePage
              key={consoleCluster.id}
              onSessionExpired={onSessionExpired}
              isAdmin={isAdmin}
              cluster={consoleCluster}
              conversationID={conversation}
              onConversationChange={handleConversationChange}
            />
          </div>
        ) : null}
        {mountedTabs.includes('access') ? (
          <div className="cluster-pane" role="tabpanel" hidden={activeTab !== 'access'}>
            <AccessPanel
              cluster={cluster}
              onSessionExpired={onSessionExpired}
              onChange={() => void load()}
            />
          </div>
        ) : null}
      </div>
    </div>
  );
}
