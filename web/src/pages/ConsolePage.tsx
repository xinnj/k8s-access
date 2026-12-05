import { useCallback, useEffect, useMemo, useState } from 'react';
import { Alert, Spin } from 'antd';
import {
  ApiError,
  BASE_PATH,
  createConversation,
  deleteConversation,
  fetchConsoleClusters,
  fetchConsoleStatus,
  fetchConversation,
  fetchConversations,
  patchConversation,
  sendToolRunDecision,
  type ConsoleCluster,
  type ConsoleConversation,
  type ConsoleMessage,
  type ConsoleStatus,
  type ToolRunDTO,
} from '../api';
import Composer from '../console/Composer';
import ConfirmationCard from '../console/ConfirmationCard';
import SearchBar from '../console/SearchBar';
import Transcript, { transcriptSearchItems } from '../console/Transcript';
import TitleBar from '../console/TitleBar';
import { useTranscriptSearch } from '../console/useTranscriptSearch';
import { streamAssistant, type ConsoleEvent } from '../console/sse';

const LIST_COLLAPSED_KEY = 'console.list.collapsed';

function readListCollapsed(): boolean {
  try {
    return window.localStorage.getItem(LIST_COLLAPSED_KEY) === 'true';
  } catch {
    return false;
  }
}

function writeListCollapsed(collapsed: boolean) {
  try {
    window.localStorage.setItem(LIST_COLLAPSED_KEY, collapsed ? 'true' : 'false');
  } catch {
    // Storage can be blocked; the page still works, it just will not remember.
  }
}

interface ConsolePageProps {
  onSessionExpired: () => void;
  isAdmin?: boolean;
}

/** Reads the cluster id from the hash query, e.g. #/console?cluster=c1. */
function clusterFromHash(): string {
  const hash = window.location.hash.replace(/^#/, '');
  const query = hash.split('?')[1] ?? '';
  return new URLSearchParams(query).get('cluster') ?? '';
}

function conversationFromHash(): string {
  const hash = window.location.hash.replace(/^#/, '');
  const query = hash.split('?')[1] ?? '';
  return new URLSearchParams(query).get('conversation') ?? '';
}

/** Keeps the cluster and the open conversation in the URL so a reload restores both. */
function setHash(clusterId: string, conversationId: string) {
  const params = new URLSearchParams({ cluster: clusterId });
  if (conversationId) params.set('conversation', conversationId);
  window.location.hash = `#/console?${params.toString()}`;
}

export default function ConsolePage({ onSessionExpired, isAdmin = false }: ConsolePageProps) {
  const [status, setStatus] = useState<ConsoleStatus | null>(null);
  const [clusters, setClusters] = useState<ConsoleCluster[]>([]);
  const [conversations, setConversations] = useState<ConsoleConversation[]>([]);
  const [activeId, setActiveId] = useState(clusterFromHash());
  const [activeConversation, setActiveConversation] = useState(conversationFromHash());
  const [messages, setMessages] = useState<ConsoleMessage[]>([]);
  const [toolRuns, setToolRuns] = useState<ToolRunDTO[]>([]);
  const [streamNotice, setStreamNotice] = useState('');
  const [listVisible, setListVisible] = useState(() => !readListCollapsed());
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  // A mutation the server is holding until the user approves or denies it (D1, D2, D14).
  const [confirmation, setConfirmation] = useState<{
    conversationId: string;
    runId: string;
    command: string;
    reason: string;
  } | null>(null);
  const [deciding, setDeciding] = useState(false);

  const handleError = useCallback(
    (err: unknown) => {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setError(err instanceof Error ? err.message : 'request failed');
    },
    [onSessionExpired],
  );

  useEffect(() => {
    let cancelled = false;
    (async () => {
      let statusLoaded = false;
      try {
        const [statusResponse, clusterResponse] = await Promise.all([
          fetchConsoleStatus(),
          fetchConsoleClusters(),
        ]);
        if (cancelled) return;
        setStatus(statusResponse);
        statusLoaded = true;
        setClusters(clusterResponse.clusters);
        if (!activeId && clusterResponse.clusters.length > 0) {
          setActiveId(clusterResponse.clusters[0].id);
          setHash(clusterResponse.clusters[0].id, '');
        }
      } catch (err) {
        if (!cancelled) handleError(err);
      } finally {
        if (!cancelled) {
          // If the status call failed, treat the console as unavailable. Leaving status
          // null renders an empty shell with only an error banner, which tells an admin
          // nothing about what to configure.
          if (!statusLoaded) {
            setStatus({
              enabled: false,
              configured: false,
              console_available: false,
              ai_enabled: false,
            });
          }
          setLoading(false);
        }
      }
    })();
    return () => {
      cancelled = true;
    };
    // The cluster list is fetched once; switching clusters only reloads conversations.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    if (!activeId) return;
    let cancelled = false;
    (async () => {
      try {
        const response = await fetchConversations(activeId);
        if (cancelled) return;
        setConversations(response.conversations);
        // Open the conversation named in the URL, or the most recent one, so the
        // composer always has somewhere to send a question.
        const fromUrl = response.conversations.find((c) => c.id === conversationFromHash());
        const fallback = response.conversations[0];
        const next = fromUrl ?? fallback;
        setActiveConversation(next ? next.id : '');
      } catch (err) {
        if (!cancelled) handleError(err);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [activeId, handleError]);

  useEffect(() => {
    if (!activeConversation) {
      setMessages([]);
      setToolRuns([]);
      return;
    }
    let cancelled = false;
    (async () => {
      try {
        const response = await fetchConversation(activeConversation);
        if (cancelled) return;
        setMessages(response.messages ?? []);
        setToolRuns(response.tool_runs ?? []);
      } catch (err) {
        if (!cancelled) handleError(err);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [activeConversation, handleError]);

  // Reloads the open conversation, or finds the one a typed command auto-created (D32).
  // Without this the page never shows the result of what was just sent.
  const refreshAfterRun = useCallback(async () => {
    try {
      if (activeConversation) {
        const response = await fetchConversation(activeConversation);
        setMessages(response.messages ?? []);
        setToolRuns(response.tool_runs ?? []);
        return;
      }
      if (!activeId) return;
      const list = await fetchConversations(activeId);
      setConversations(list.conversations);
      const newest = list.conversations[0];
      if (!newest) return;
      setActiveConversation(newest.id);
      setHash(activeId, newest.id);
      const response = await fetchConversation(newest.id);
      setMessages(response.messages ?? []);
      setToolRuns(response.tool_runs ?? []);
    } catch (err) {
      handleError(err);
    }
  }, [activeConversation, activeId, handleError]);

  const onStreamEvent = useCallback(
    (event: ConsoleEvent) => {
      if (event.type === 'confirmation_required') {
        // The command may have auto-created the conversation (D32), so the event carries
        // the id the decision has to be posted to.
        const conversationId = event.conversation_id || activeConversation;
        if (!conversationId) return;
        if (event.conversation_id && event.conversation_id !== activeConversation) {
          setActiveConversation(event.conversation_id);
          setHash(activeId, event.conversation_id);
        }
        setConfirmation({
          conversationId,
          runId: event.tool_run_id ?? '',
          command: event.command ?? '',
          reason: event.reason ?? '',
        });
        return;
      }
      if (event.type === 'command_started' || event.type === 'command_denied' || event.type === 'error') {
        // Approved, denied, or expired: the card has done its job.
        setConfirmation(null);
      }
      if (
        event.type === 'run_finished' ||
        event.type === 'command_finished' ||
        event.type === 'command_denied'
      ) {
        setStreamNotice('');
        void refreshAfterRun();
        return;
      }
      if (event.type === 'error') {
        setStreamNotice(event.reason ?? 'the run failed');
      }
    },
    [activeConversation, activeId, refreshAfterRun],
  );

  const decide = useCallback(
    async (approved: boolean) => {
      if (!confirmation) return;
      setDeciding(true);
      try {
        await sendToolRunDecision(confirmation.conversationId, confirmation.runId, approved);
        setConfirmation(null);
      } catch (err) {
        handleError(err);
      } finally {
        setDeciding(false);
      }
    },
    [confirmation, handleError],
  );

  // Sends one tool run's output to the model with the user's explicit consent (D37, D39).
  // The stored run is untouched; the output arrives as a new turn in this conversation.
  const analyzeRun = useCallback(
    async (run: ToolRunDTO) => {
      if (!activeConversation) return;
      try {
        await streamAssistant(
          BASE_PATH,
          `/api/v1/me/assistant/conversations/${activeConversation}/tool-runs/${run.ID}/analyze`,
          {},
          onStreamEvent,
          new AbortController().signal,
        );
        const refreshed = await fetchConversation(activeConversation);
        setMessages(refreshed.messages ?? []);
        setToolRuns(refreshed.tool_runs ?? []);
      } catch (err) {
        handleError(err);
      }
    },
    [activeConversation, handleError, onStreamEvent],
  );

  const selectCluster = (id: string) => {
    if (id === activeId) return;
    setActiveId(id);
    setActiveConversation('');
    setHash(id, '');
  };

  const reloadConversations = useCallback(async () => {
    if (!activeId) return;
    const response = await fetchConversations(activeId);
    setConversations(response.conversations);
  }, [activeId]);

  const openConversation = (id: string) => {
    setActiveConversation(id);
    setHash(activeId, id);
  };

  const startConversation = useCallback(async () => {
    if (!activeId) return;
    const created = await createConversation(activeId);
    await reloadConversations();
    openConversation(created.conversation.id);
  }, [activeId, reloadConversations]);

  const archiveConversation = useCallback(async () => {
    if (!activeConversation) return;
    await patchConversation(activeConversation, { status: 'archived' });
    await reloadConversations();
    setActiveConversation('');
    setHash(activeId, '');
  }, [activeConversation, activeId, reloadConversations]);

  const renameConversation = useCallback(
    async (title: string) => {
      if (!activeConversation) return;
      await patchConversation(activeConversation, { title });
      await reloadConversations();
    },
    [activeConversation, reloadConversations],
  );

  const removeConversation = useCallback(async () => {
    if (!activeConversation) return;
    await deleteConversation(activeConversation);
    await reloadConversations();
    setActiveConversation('');
    setHash(activeId, '');
  }, [activeConversation, activeId, reloadConversations]);

  const toggleList = () => {
    setListVisible((visible) => {
      writeListCollapsed(visible);
      return !visible;
    });
  };

  const activeCluster = useMemo(
    () => clusters.find((cluster) => cluster.id === activeId),
    [clusters, activeId],
  );

  // Every hook must run before any early return: a useMemo below these returns changes
  // the hook count between renders and React throws "Rendered more hooks than during the
  // previous render" (error #310).
  const activeConversationMeta = useMemo(
    () => conversations.find((c) => c.id === activeConversation) ?? null,
    [conversations, activeConversation],
  );

  const searchItems = useMemo(
    () => transcriptSearchItems(messages, toolRuns),
    [messages, toolRuns],
  );
  const search = useTranscriptSearch(searchItems);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'f') {
        event.preventDefault();
        search.open();
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [search]);

  if (loading) {
    return (
      <div className="centered-loading">
        <Spin />
      </div>
    );
  }

  // The blocked state must also show when `status` could not be loaded: a misconfigured
  // console is exactly the case an admin needs explained, and leaving status null renders
  // an empty page with an error banner instead.
  if (status && !status.console_available) {
    return (
      <div className="console-blocked">
        <Alert
          type="info"
          showIcon
          message="The cluster console is not configured"
          description="An administrator must configure the executor and gateway before commands can run."
        />
        {isAdmin ? (
          <a className="console-blocked-link" href="#/admin/assistant">
            Configure the AI provider
          </a>
        ) : null}
      </div>
    );
  }

  return (
    <div className="console-page">
      <TitleBar
        cluster={activeCluster ?? null}
        status={status}
        conversation={activeConversationMeta}
        listVisible={listVisible}
        onToggleList={toggleList}
        onNew={() => void startConversation()}
        onSearch={() => search.open()}
        onRename={renameConversation}
        onArchive={archiveConversation}
        onDelete={removeConversation}
      />
      <div className="console-cluster-tabs" role="tablist" aria-label="Clusters">
        {clusters.map((cluster) => (
          <button
            key={cluster.id}
            type="button"
            role="tab"
            aria-selected={cluster.id === activeId}
            className={`console-cluster-tab${cluster.id === activeId ? ' active' : ''}`}
            onClick={() => selectCluster(cluster.id)}
          >
            {cluster.name}
          </button>
        ))}
      </div>
      {error ? <Alert type="error" showIcon message={error} /> : null}
      {clusters.length === 0 ? (
        <Alert
          type="info"
          showIcon
          message="No cluster access yet"
          description="Ask an administrator to add you to a group with a cluster grant."
        />
      ) : (
        <div className="console-body">
          {listVisible ? (
            <aside className="console-list" aria-label="Conversations">
              <div className="console-list-label">Conversations</div>
              {conversations.length === 0 ? (
                <div className="console-list-empty">No conversations yet</div>
              ) : (
                conversations.map((conversation) => (
                  <button
                    key={conversation.id}
                    type="button"
                    className={`console-convo${
                      conversation.id === activeConversation ? ' selected' : ''
                    }`}
                    onClick={() => openConversation(conversation.id)}
                  >
                    <span className="console-convo-title">{conversation.title || 'Untitled'}</span>
                  </button>
                ))
              )}
            </aside>
          ) : null}
          <main className="console-main">
            {search.isOpen ? (
              <SearchBar
                query={search.query}
                onQuery={search.setQuery}
                current={search.current}
                total={search.hits.length}
                onNext={search.next}
                onPrevious={search.previous}
                onClose={search.close}
              />
            ) : null}
            <div className="console-thread-scroll">
              {streamNotice ? (
                <Alert type="warning" showIcon message={`Connection lost: ${streamNotice}`} />
              ) : null}
              {activeConversation ? (
                <Transcript
                  messages={messages}
                  toolRuns={toolRuns}
                  query={search.query}
                  aiEnabled={Boolean(status?.ai_enabled)}
                  onAnalyze={(run) => void analyzeRun(run)}
                />
              ) : (
                <div className="console-placeholder">No conversation open yet.</div>
              )}
            </div>
            {confirmation ? (
              <ConfirmationCard
                command={confirmation.command}
                reason={confirmation.reason}
                busy={deciding}
                onDecision={(approved) => void decide(approved)}
              />
            ) : null}
            <Composer
              clusterId={activeId}
              conversationId={activeConversation || null}
              aiEnabled={Boolean(status?.ai_enabled)}
              onEvent={onStreamEvent}
              onFinished={() => void refreshAfterRun()}
            />
          </main>
        </div>
      )}
    </div>
  );
}
