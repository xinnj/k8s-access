import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Alert, Button, Input, Modal, Popover, Spin, Table, message } from 'antd';
import { DownOutlined, SearchOutlined } from '@ant-design/icons';
import type { ColumnsType } from 'antd/es/table';
import {
  ApiError,
  api,
  clearAssistantDebugCalls,
  fetchAssistantDebugConversations,
  fetchAssistantDebugRuns,
  fetchAssistantDebugState,
  setAssistantDebugEnabled,
  type AssistantDebugConversation,
  type AssistantDebugRun,
  type AssistantDebugState,
  type User,
} from '../api';
import PageHeader from '../components/PageHeader';
import { useLanguage, useT } from '../i18n';
import { formatDateTime } from '../console/formatTime';
import { formatDuration, initialsOf } from './assistantDebugModel';
import type { AssistantDebugFilter } from '../routes';

interface AssistantDebugPageProps {
  filter: AssistantDebugFilter;
  onFilterChange: (filter: AssistantDebugFilter) => void;
  onOpenRun: (runId: string) => void;
  onSessionExpired: () => void;
}

const PAGE_SIZE = 50;

/**
 * Admin-only LLM debug page. While capture is on, every assistant call for every user is
 * recorded. Admins pick a conversation and/or user to filter the runs, then open one run
 * to see its calls and the exact messages the model received and returned.
 */
export default function AssistantDebugPage({
  filter,
  onFilterChange,
  onOpenRun,
  onSessionExpired,
}: AssistantDebugPageProps) {
  const t = useT();
  const { language } = useLanguage();
  const [state, setState] = useState<AssistantDebugState | null>(null);
  const [stateLoading, setStateLoading] = useState(true);
  const [stateError, setStateError] = useState('');
  const [toggling, setToggling] = useState(false);
  const [clearing, setClearing] = useState(false);

  const [runs, setRuns] = useState<AssistantDebugRun[]>([]);
  const [total, setTotal] = useState(0);
  const [runsLoading, setRunsLoading] = useState(true);
  const [runsError, setRunsError] = useState('');
  const [loadingMore, setLoadingMore] = useState(false);

  const [conversations, setConversations] = useState<AssistantDebugConversation[]>([]);
  const [conversationQuery, setConversationQuery] = useState('');
  const [conversationOpen, setConversationOpen] = useState(false);
  const [conversationLoading, setConversationLoading] = useState(false);
  const [conversationError, setConversationError] = useState('');
  const [users, setUsers] = useState<User[]>([]);
  const [userOpen, setUserOpen] = useState(false);
  const [userQuery, setUserQuery] = useState('');

  const requestId = useRef(0);

  const handleError = useCallback(
    (err: unknown) => {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      message.error(err instanceof Error ? err.message : t.common.requestFailed);
    },
    [onSessionExpired, t],
  );

  const loadState = useCallback(async () => {
    setStateLoading(true);
    setStateError('');
    try {
      setState(await fetchAssistantDebugState());
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setStateError(err instanceof Error ? err.message : t.assistantDebug.stateLoadFailed);
    } finally {
      setStateLoading(false);
    }
  }, [onSessionExpired, t.assistantDebug.stateLoadFailed]);

  const loadRuns = useCallback(async () => {
    const id = ++requestId.current;
    setRunsLoading(true);
    setRunsError('');
    try {
      const response = await fetchAssistantDebugRuns({
        limit: PAGE_SIZE,
        conversationId: filter.conversation || undefined,
        userId: filter.user || undefined,
      });
      if (id !== requestId.current) return;
      setRuns(response.runs);
      setTotal(response.total);
    } catch (err) {
      if (id !== requestId.current) return;
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setRunsError(t.assistantDebug.runsLoadFailed);
    } finally {
      if (id === requestId.current) setRunsLoading(false);
    }
  }, [filter.conversation, filter.user, onSessionExpired, t.assistantDebug.runsLoadFailed]);

  useEffect(() => {
    void loadState();
  }, [loadState]);

  useEffect(() => {
    void loadRuns();
  }, [loadRuns]);

  useEffect(() => {
    (async () => {
      try {
        const response = await api<{ users: User[] }>('/api/v1/admin/users');
        setUsers(response.users);
      } catch {
        // The user filter is optional; the page still works without the list.
      }
    })();
  }, []);

  const loadConversations = useCallback(
    async (query: string) => {
      setConversationLoading(true);
      setConversationError('');
      try {
        const response = await fetchAssistantDebugConversations(query);
        setConversations(response.conversations);
      } catch (err) {
        if (err instanceof ApiError && err.status === 401) {
          onSessionExpired();
          return;
        }
        setConversationError(t.assistantDebug.loadFailed);
      } finally {
        setConversationLoading(false);
      }
    },
    [onSessionExpired, t.assistantDebug.loadFailed],
  );

  useEffect(() => {
    const timer = window.setTimeout(() => {
      if (conversationOpen) void loadConversations(conversationQuery);
    }, 200);
    return () => window.clearTimeout(timer);
  }, [conversationQuery, conversationOpen, loadConversations]);

  const refresh = () => {
    void loadState();
    void loadRuns();
  };

  const toggleCapture = async (enabled: boolean) => {
    setToggling(true);
    try {
      setState(await setAssistantDebugEnabled(enabled));
      message.success(enabled ? t.assistantDebug.on : t.assistantDebug.off);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      message.error(err instanceof Error ? err.message : t.assistantDebug.toggleFailed);
    } finally {
      setToggling(false);
    }
  };

  const clearCalls = () => {
    Modal.confirm({
      title: t.assistantDebug.clearTitle,
      content: t.assistantDebug.clearContent,
      okText: t.assistantDebug.clear,
      okButtonProps: { danger: true },
      onOk: async () => {
        setClearing(true);
        try {
          const result = await clearAssistantDebugCalls();
          message.success(t.assistantDebug.cleared(result.runs, result.calls));
          refresh();
        } catch (err) {
          handleError(err);
        } finally {
          setClearing(false);
        }
      },
    });
  };

  const loadMore = async () => {
    const last = runs[runs.length - 1];
    if (!last) return;
    setLoadingMore(true);
    try {
      const response = await fetchAssistantDebugRuns({
        limit: PAGE_SIZE,
        before: last.created_at,
        conversationId: filter.conversation || undefined,
        userId: filter.user || undefined,
      });
      setRuns((current) => {
        const seen = new Set(current.map((run) => run.id));
        return [...current, ...response.runs.filter((run) => !seen.has(run.id))];
      });
      setTotal(response.total);
    } catch (err) {
      handleError(err);
    } finally {
      setLoadingMore(false);
    }
  };

  const selectedConversation = useMemo(
    () => conversations.find((item) => item.id === filter.conversation),
    [conversations, filter.conversation],
  );
  const selectedUser = useMemo(() => {
    const found = users.find((item) => item.id === filter.user);
    return found ? found.display_name || found.email : '';
  }, [users, filter.user]);

  const filtered = Boolean(filter.conversation || filter.user);
  const filteredUsers = useMemo(() => {
    const needle = userQuery.trim().toLowerCase();
    if (!needle) return users;
    return users.filter(
      (user) =>
        user.email.toLowerCase().includes(needle) ||
        (user.display_name ?? '').toLowerCase().includes(needle),
    );
  }, [users, userQuery]);

  const updateFilter = (next: AssistantDebugFilter) => onFilterChange(next);

  const columns: ColumnsType<AssistantDebugRun> = [
    {
      title: t.assistantDebug.started,
      dataIndex: 'created_at',
      width: 170,
      render: (value: string) => (
        <div>
          <div className="debug-time-main">{formatDateTime(value, language)}</div>
        </div>
      ),
    },
    {
      title: t.assistantDebug.user,
      key: 'user',
      render: (_: unknown, run) => (
        <div className="debug-user-cell">
          <span className="debug-avatar">{initialsOf(run.user_display_name, run.user_email)}</span>
          <div>
            <div className="debug-user-name">{run.user_display_name || run.user_email}</div>
            <div className="debug-small">{run.user_email}</div>
          </div>
        </div>
      ),
    },
    {
      title: t.assistantDebug.cluster,
      dataIndex: 'cluster',
      width: 120,
      render: (value: string) => <span className="debug-cluster-pill">{value}</span>,
    },
    {
      title: t.assistantDebug.conversation,
      dataIndex: 'conversation_title',
      render: (value: string) => (
        <div className="debug-convo-title">
          {value || t.assistantDebug.untitledConversation}
        </div>
      ),
    },
    {
      title: t.assistantDebug.calls,
      key: 'calls',
      width: 120,
      render: (_: unknown, run) => (
        <div className="debug-calls-cell">
          <span>{run.call_count}</span>
          {run.error_count > 0 ? (
            <span className="debug-badge error">{t.assistantDebug.callErrors(run.error_count)}</span>
          ) : null}
        </div>
      ),
    },
    {
      title: t.assistantDebug.model,
      dataIndex: 'model',
      width: 170,
      render: (value: string) => <span className="debug-model-name">{value}</span>,
    },
    {
      title: t.assistantDebug.duration,
      dataIndex: 'duration_ms',
      width: 96,
      render: (value: number) => <span className="debug-duration">{formatDuration(value)}</span>,
    },
  ];

  return (
    <>
      <PageHeader
        kicker={t.nav.administration}
        title={t.assistantDebug.title}
        subtitle={t.assistantDebug.subtitle}
      />

      {stateLoading && !state ? (
        <div className="centered-loading">
          <Spin />
        </div>
      ) : stateError ? (
        <Alert type="error" showIcon message={stateError} />
      ) : state ? (
        <section className="debug-capture-card" aria-label={t.assistantDebug.captureTitle}>
          <div className="debug-capture-top">
            <div className="debug-capture-info">
              <div className="debug-capture-title-row">
                <span className={`debug-status-pill ${state.enabled ? 'on' : 'off'}`}>
                  {state.enabled ? <span className="debug-status-dot" /> : null}
                  {state.enabled ? t.assistantDebug.on : t.assistantDebug.off}
                </span>
                {state.enabled && state.started_at ? (
                  <span className="debug-capture-since">
                    {t.assistantDebug.allUsers} ·{' '}
                    {t.assistantDebug.startedBy(formatDateTime(state.started_at, language))}
                  </span>
                ) : null}
              </div>
              <p className="debug-capture-copy">
                {state.enabled
                  ? t.assistantDebug.captureSummary
                  : t.assistantDebug.offSummary}
              </p>
            </div>
            <div className="debug-capture-actions">
              <Button danger disabled={clearing} onClick={clearCalls}>
                {t.assistantDebug.clear}
              </Button>
              {state.enabled ? (
                <Button type="primary" loading={toggling} onClick={() => void toggleCapture(false)}>
                  {t.assistantDebug.stop}
                </Button>
              ) : (
                <Button type="primary" loading={toggling} onClick={() => void toggleCapture(true)}>
                  {t.assistantDebug.start}
                </Button>
              )}
            </div>
          </div>
          <div className="debug-capture-warning">
            <span className="debug-warn-icon" aria-hidden="true">
              !
            </span>
            <span className="debug-warn-text">{t.assistantDebug.warning}</span>
            <span className="debug-capture-counts">{t.assistantDebug.counts(state.runs, state.calls)}</span>
          </div>
        </section>
      ) : null}

      <section className="debug-panel" aria-label={t.assistantDebug.runsTitle}>
        <div className="debug-panel-head">
          <div className="debug-panel-title-wrap">
            <h2>{t.assistantDebug.runsTitle}</h2>
            <span className="debug-panel-sub">
              {t.assistantDebug.runsCount(runs.length, total)}
            </span>
          </div>
          <Button size="small" onClick={refresh}>
            {t.assistantDebug.refresh}
          </Button>
        </div>

        <div className="debug-filter-bar" aria-label={t.assistantDebug.filtersLabel}>
          <div className="debug-filter-field debug-filter-conversation">
            <span className="debug-filter-label">{t.assistantDebug.conversationFilter}</span>
            <Popover
              open={conversationOpen}
              onOpenChange={(open) => {
                setConversationOpen(open);
                if (open) setConversationQuery('');
              }}
              trigger="click"
              placement="bottomLeft"
              content={
                <div className="debug-picker-pop">
                  <Input
                    aria-label={t.assistantDebug.searchConversations}
                    placeholder={t.assistantDebug.searchConversations}
                    prefix={<SearchOutlined />}
                    allowClear
                    value={conversationQuery}
                    onChange={(event) => setConversationQuery(event.target.value)}
                  />
                  <div className="debug-picker-options" role="listbox">
                    <button
                      type="button"
                      role="option"
                      aria-selected={!filter.conversation}
                      className={`debug-picker-option${!filter.conversation ? ' selected' : ''}`}
                      onClick={() => {
                        updateFilter({ ...filter, conversation: '' });
                        setConversationOpen(false);
                      }}
                    >
                      <span className="debug-picker-title">{t.assistantDebug.allConversations}</span>
                    </button>
                    {conversationLoading ? (
                      <div className="debug-picker-empty">
                        <Spin size="small" />
                      </div>
                    ) : conversationError ? (
                      <div className="debug-picker-empty">{conversationError}</div>
                    ) : conversations.length === 0 ? (
                      <div className="debug-picker-empty">{t.assistantDebug.noConversations}</div>
                    ) : (
                      conversations.map((item) => (
                        <button
                          type="button"
                          role="option"
                          key={item.id}
                          aria-selected={item.id === filter.conversation}
                          className={`debug-picker-option${
                            item.id === filter.conversation ? ' selected' : ''
                          }`}
                          onClick={() => {
                            updateFilter({ ...filter, conversation: item.id });
                            setConversationOpen(false);
                          }}
                        >
                          <span className="debug-picker-title">
                            {item.title || t.assistantDebug.untitledConversation}
                          </span>
                          <span className="debug-picker-meta">
                            {item.user_display_name || item.user_email} · {item.cluster} ·{' '}
                            {t.assistantDebug.conversationCount(item.run_count, item.call_count)}
                          </span>
                        </button>
                      ))
                    )}
                  </div>
                </div>
              }
            >
              <button type="button" className="debug-pick-trigger" aria-haspopup="listbox">
                <span className={`debug-pick-value${!filter.conversation && !selectedConversation ? ' placeholder' : ''}`}>
                  {selectedConversation
                    ? selectedConversation.title || t.assistantDebug.untitledConversation
                    : filter.conversation
                      ? filter.conversation
                      : t.assistantDebug.allConversations}
                </span>
                <DownOutlined className="debug-pick-caret" />
              </button>
            </Popover>
          </div>

          <div className="debug-filter-field debug-filter-user">
            <span className="debug-filter-label">{t.assistantDebug.userFilter}</span>
            <Popover
              open={userOpen}
              onOpenChange={(open) => {
                setUserOpen(open);
                if (open) setUserQuery('');
              }}
              trigger="click"
              placement="bottomLeft"
              content={
                <div className="debug-picker-pop debug-picker-user">
                  <Input
                    aria-label={t.assistantDebug.userFilter}
                    placeholder={t.assistantDebug.userFilter}
                    prefix={<SearchOutlined />}
                    allowClear
                    value={userQuery}
                    onChange={(event) => setUserQuery(event.target.value)}
                  />
                  <div className="debug-picker-options" role="listbox">
                    <button
                      type="button"
                      role="option"
                      aria-selected={!filter.user}
                      className={`debug-picker-option${!filter.user ? ' selected' : ''}`}
                      onClick={() => {
                        updateFilter({ ...filter, user: '' });
                        setUserOpen(false);
                      }}
                    >
                      <span className="debug-picker-title">{t.assistantDebug.allUsersOption}</span>
                    </button>
                    {filteredUsers.map((user) => (
                      <button
                        type="button"
                        role="option"
                        key={user.id}
                        aria-selected={user.id === filter.user}
                        className={`debug-picker-option${user.id === filter.user ? ' selected' : ''}`}
                        onClick={() => {
                          updateFilter({ ...filter, user: user.id });
                          setUserOpen(false);
                        }}
                      >
                        <span className="debug-picker-title">{user.display_name || user.email}</span>
                        <span className="debug-picker-meta">{user.email}</span>
                      </button>
                    ))}
                  </div>
                </div>
              }
            >
              <button type="button" className="debug-pick-trigger" aria-haspopup="listbox">
                <span className={`debug-pick-value${!filter.user && !selectedUser ? ' placeholder' : ''}`}>
                  {selectedUser || filter.user || t.assistantDebug.allUsersOption}
                </span>
                <DownOutlined className="debug-pick-caret" />
              </button>
            </Popover>
          </div>

          <div className="debug-filter-actions">
            <Button
              type="text"
              disabled={!filtered}
              onClick={() => updateFilter({ conversation: '', user: '' })}
            >
              {t.assistantDebug.clearFilters}
            </Button>
          </div>
        </div>

        <div className="debug-table-wrap">
          {runsError ? (
            <Alert type="error" showIcon message={runsError} />
          ) : runsLoading && runs.length === 0 ? (
            <div className="centered-loading">
              <Spin />
            </div>
          ) : runs.length === 0 ? (
            <div className="debug-empty">
              {filtered
                ? t.assistantDebug.emptyFiltered
                : state && !state.enabled
                  ? t.assistantDebug.emptyNoCapture
                  : t.assistantDebug.empty}
            </div>
          ) : (
            <>
              <Table<AssistantDebugRun>
                className="debug-runs-table"
                rowKey="id"
                size="small"
                pagination={false}
                loading={runsLoading}
                columns={columns}
                dataSource={runs}
                onRow={(run) => ({
                  onClick: () => onOpenRun(run.id),
                  style: { cursor: 'pointer' },
                })}
              />
              {runs.length < total ? (
                <div className="debug-load-more">
                  <Button loading={loadingMore} onClick={() => void loadMore()}>
                    {loadingMore ? t.assistantDebug.loadingMore : t.assistantDebug.loadMore}
                  </Button>
                </div>
              ) : null}
            </>
          )}
        </div>
      </section>
    </>
  );
}
