import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Alert, Button, Spin } from 'antd';
import { ArrowDownOutlined, MessageOutlined, PlusOutlined } from '@ant-design/icons';
import {
  ApiError,
  createConversation,
  deleteConversation,
  fetchConsoleStatus,
  fetchConversation,
  fetchConversations,
  patchConversation,
  sendToolRunDecision,
  type ConsoleCluster,
  type ConsoleConversation,
  type ConsoleMessage,
  type ConsoleStatus,
  type LogSearchDTO,
  type ToolRunDTO,
} from '../api';
import Composer from '../console/Composer';
import ConfirmationCard from '../console/ConfirmationCard';
import ConversationList from '../console/ConversationList';
import { isAtBottom } from '../console/followScroll';
import { applyLiveEvent, liveRunDTO, mergeLiveRun, type LiveRun } from '../console/liveRun';
import {
  applyLogSearchEvent,
  mergeLiveLogSearch,
  type LiveLogSearch,
} from '../console/liveLogSearch';
import InlineSearch from '../console/InlineSearch';
import Transcript from '../console/Transcript';
import { messageText, transcriptSearchItems, visibleRuns } from '../console/transcriptModel';
import TitleBar from '../console/TitleBar';
import { useTranscriptSearch } from '../console/useTranscriptSearch';
import type { ConsoleEvent } from '../console/sse';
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
  /** The clusters the sidebar lists for this user; the page does not fetch them again. */
  clusters: ConsoleCluster[];
  /** Called after a conversation is created or removed, so the sidebar counts catch up. */
  onConversationsChanged?: () => void;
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

export default function ConsolePage({
  onSessionExpired,
  isAdmin = false,
  clusters,
  onConversationsChanged,
}: ConsolePageProps) {
  const [status, setStatus] = useState<ConsoleStatus | null>(null);
  const [conversations, setConversations] = useState<ConsoleConversation[]>([]);
  const [activeId, setActiveId] = useState(clusterFromHash());
  const [activeConversation, setActiveConversation] = useState(conversationFromHash());
  // A conversation created by the first Send has no stored messages yet. The detail
  // effect must not fetch it and replace the optimistic first message with an empty list.
  const freshConversation = useRef<string | null>(null);
  // Stream callbacks outlive the render that opened the conversation. They read the id
  // from this ref, so the first send's run can refresh and stop the right conversation.
  const activeConversationRef = useRef(activeConversation);
  const activateConversation = useCallback((id: string) => {
    activeConversationRef.current = id;
    setActiveConversation(id);
  }, []);
  const [messages, setMessages] = useState<ConsoleMessage[]>([]);
  const [toolRuns, setToolRuns] = useState<ToolRunDTO[]>([]);
  // The conversation's stored log searches, reloaded with the transcript.
  const [logSearches, setLogSearches] = useState<LogSearchDTO[]>([]);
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
  // The command whose output is attached to the composer. The click is consent; Send
  // carries the user's own requirement with it.
  const [quotedRun, setQuotedRun] = useState<ToolRunDTO | null>(null);
  const [deciding, setDeciding] = useState(false);
  // A command the user canceled at the confirmation card, handed back to the composer so
  // they can refine and send it again. The nonce lets the same command be restored twice.
  const [composerRefill, setComposerRefill] = useState<{ text: string; nonce: number } | null>(
    null,
  );
  const refillCount = useRef(0);
  // Follow the newest turn unless the user has scrolled up; then offer a jump back.
  const threadRef = useRef<HTMLDivElement | null>(null);
  const mainRef = useRef<HTMLElement | null>(null);
  const stuckToBottom = useRef(true);
  const [showJump, setShowJump] = useState(false);

  // The command the stream is currently running, drawn as a live card until the stored
  // row replaces it. liveRunRef holds the full buffer; state is flushed at most every
  // 100 ms so a noisy follow does not re-render the transcript per chunk (D75). The
  // trailing timer keeps a lone chunk (a quiet watch) from being swallowed by the gate.
  const [liveRun, setLiveRun] = useState<LiveRun | null>(null);
  const liveRunRef = useRef<LiveRun | null>(null);
  // The log searches the stream is currently running, drawn as live cards until their
  // stored rows replace them. A turn can make up to six searches; each card stays after
  // it finishes, and the reducer interrupts any still running when the turn ends.
  const [liveLogSearches, setLiveLogSearches] = useState<LiveLogSearch[]>([]);
  // True from the assistant's first command until run_finished. The last turn's trace
  // stays open while it is true and folds when the turn ends.
  const [turnActive, setTurnActive] = useState(false);
  const liveFlushedAt = useRef(0);
  const liveFlushTimer = useRef<number | null>(null);
  // The composer's Up/Down history: what the user typed in this conversation.
  const userInputs = useMemo(
    () =>
      messages
        .filter((message) => message.Role === 'user')
        .map((message) => messageText(message.Content))
        .filter((text) => text.trim() !== ''),
    [messages],
  );
  // A prediction is only useful when the model produced the latest visible turn.
  const predictionKey = useMemo(() => {
    for (let index = messages.length - 1; index >= 0; index -= 1) {
      const message = messages[index];
      if (message.Role === 'tool') continue;
      if (messageText(message.Content).trim() === '') continue;
      return message.Role === 'assistant' ? message.ID : '';
    }
    return '';
  }, [messages]);

  const updateJump = useCallback(() => {
    const thread = threadRef.current;
    if (!thread) return;
    const atBottom = isAtBottom(thread.scrollTop, thread.scrollHeight, thread.clientHeight);
    stuckToBottom.current = atBottom;
    setShowJump(!atBottom && thread.scrollHeight > thread.clientHeight);
  }, []);

  // A conversation opens at its latest message, and new turns follow while the user is
  // reading the bottom. Scrolling up turns that off until they jump back. `loading` and
  // the cluster list are dependencies because they gate whether the thread is mounted:
  // messages can arrive before either gate opens, leaving the ref null when this first
  // runs — and a missing ref must not lose the initial scroll. `liveRun` is a dependency
  // because a streaming command grows its card between transcript reloads.
  useEffect(() => {
    const thread = threadRef.current;
    if (!thread || !stuckToBottom.current) return;
    thread.scrollTop = thread.scrollHeight;
  }, [messages, toolRuns, loading, clusters.length, liveRun]);

  // The transcript's scrollbar takes width from the thread but not from the composer
  // below it, so their right edges step apart. Mirror that width as a CSS variable and
  // let the footer column reserve it too. Overlay scrollbars measure 0: nothing changes.
  useEffect(() => {
    const scroller = threadRef.current;
    const main = mainRef.current;
    if (!scroller || !main) return;
    const sync = () => {
      const width = scroller.offsetWidth - scroller.clientWidth;
      main.style.setProperty('--console-scrollbar', `${width}px`);
      // An expanded card leaves the centered 960px thread for the transcript's full
      // content width; these two values are its width and how far it pulls out.
      const thread = scroller.querySelector<HTMLElement>('.console-thread');
      const available = scroller.clientWidth;
      const offset = thread ? Math.max(0, (available - thread.clientWidth) / 2) : 0;
      main.style.setProperty('--console-wide-width', `${available}px`);
      main.style.setProperty('--console-wide-offset', `${offset}px`);
    };
    sync();
    const observer = new ResizeObserver(sync);
    observer.observe(scroller);
    const thread = scroller.querySelector<HTMLElement>('.console-thread');
    if (thread) observer.observe(thread);
    window.addEventListener('resize', sync);
    return () => {
      observer.disconnect();
      window.removeEventListener('resize', sync);
    };
  }, [loading, clusters.length, activeConversation]);

  const jumpToLatest = () => {
    const thread = threadRef.current;
    if (!thread) return;
    thread.scrollTop = thread.scrollHeight;
    stuckToBottom.current = true;
    setShowJump(false);
  };

  // The transcript only reloads when the stream closes, and a follow can run for
  // minutes. Show the sent text at once; the server's copy replaces it on reload.
  const appendSentMessage = useCallback((text: string) => {
    setMessages((current) => [
      ...current,
      {
        ID: `pending-${Date.now()}-${Math.random().toString(36).slice(2)}`,
        Role: 'user',
        Content: [{ type: 'text', text }],
        Seq: Number.MAX_SAFE_INTEGER,
        CreatedAt: new Date().toISOString(),
      },
    ]);
  }, []);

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
        const statusResponse = await fetchConsoleStatus();
        if (cancelled) return;
        setStatus(statusResponse);
        statusLoaded = true;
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
  }, [handleError]);

  // Open the cluster named in the URL, or the first one the user can reach.
  useEffect(() => {
    if (activeId || clusters.length === 0) return;
    setActiveId(clusters[0].id);
    setHash(clusters[0].id, conversationFromHash());
  }, [activeId, clusters]);

  // The sidebar switches clusters by changing the hash, so the page follows the hash.
  useEffect(() => {
    const onHashChange = () => {
      setActiveId(clusterFromHash());
      activateConversation(conversationFromHash());
    };
    window.addEventListener('hashchange', onHashChange);
    return () => window.removeEventListener('hashchange', onHashChange);
  }, [activateConversation]);

  useEffect(() => {
    if (!activeId) return;
    let cancelled = false;
    (async () => {
      try {
        const response = await fetchConversations(activeId);
        if (cancelled) return;
        setConversations(response.conversations);
        // The detail effect owns the conversation named in the URL, including the silent
        // fallback when retention pruned it. Adopting the newest row here would change
        // the open conversation first, cancel that request, and leave the dead id in the
        // URL. Only an URL without a conversation picks the newest one.
        if (conversationFromHash()) return;
        const fallback = response.conversations[0];
        activateConversation(fallback ? fallback.id : '');
      } catch (err) {
        if (!cancelled) handleError(err);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [activeId, handleError, activateConversation]);

  // A conversation can vanish between loads: deleted in another tab, or pruned by the
  // retention worker while the tab stays open. The URL still names it, so every load
  // would show "conversation not found"; fall back to the newest and rewrite the URL.
  const dropMissingConversation = useCallback(async () => {
    setMessages([]);
    setToolRuns([]);
    setLogSearches([]);
    if (!activeId) return;
    try {
      const list = await fetchConversations(activeId);
      setConversations(list.conversations);
      const newest = list.conversations[0];
      activateConversation(newest ? newest.id : '');
      setHash(activeId, newest ? newest.id : '');
    } catch (err) {
      handleError(err);
    }
  }, [activeId, handleError, activateConversation]);

  useEffect(() => {
    if (!activeConversation) {
      setMessages([]);
      setToolRuns([]);
      setLogSearches([]);
      return;
    }
    if (freshConversation.current === activeConversation) {
      // The row was created a moment ago and the optimistic first message is already in
      // state. There is nothing stored to fetch yet.
      freshConversation.current = null;
      return;
    }
    let cancelled = false;
    (async () => {
      try {
        const response = await fetchConversation(activeConversation);
        if (cancelled) return;
        setMessages(response.messages ?? []);
        setToolRuns(response.tool_runs ?? []);
        setLogSearches(response.log_searches ?? []);
        // The list may predate this conversation (a fresh one opened from the URL), so
        // the title bar and search would see no open conversation. Merge it in.
        const opened = response.conversation;
        if (opened?.id) {
          setConversations((current) =>
            current.some((item) => item.id === opened.id)
              ? current.map((item) => (item.id === opened.id ? opened : item))
              : [opened, ...current],
          );
        }
      } catch (err) {
        if (cancelled) return;
        if (err instanceof ApiError && err.status === 404) {
          void dropMissingConversation();
          return;
        }
        handleError(err);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [activeConversation, dropMissingConversation, handleError]);

  // The attached run belongs to the conversation that was open; another conversation's
  // runs must never be sent with it.
  useEffect(() => {
    setQuotedRun(null);
  }, [activeConversation]);

  // A live card belongs to the conversation whose stream produced it.
  useEffect(() => {
    liveRunRef.current = null;
    setLiveRun(null);
    setLiveLogSearches([]);
    setTurnActive(false);
    if (liveFlushTimer.current !== null) {
      window.clearTimeout(liveFlushTimer.current);
      liveFlushTimer.current = null;
    }
  }, [activeConversation]);

  useEffect(
    () => () => {
      if (liveFlushTimer.current !== null) {
        window.clearTimeout(liveFlushTimer.current);
      }
    },
    [],
  );

  // Reloads the open conversation, or finds the one a typed command auto-created (D32).
  // Without this the page never shows the result of what was just sent.
  const refreshAfterRun = useCallback(async () => {
    try {
      const conversationId = activeConversationRef.current;
      if (conversationId) {
        const response = await fetchConversation(conversationId);
        setMessages(response.messages ?? []);
        setToolRuns(response.tool_runs ?? []);
        setLogSearches(response.log_searches ?? []);
        // The server may have named an untitled conversation from this turn. The list
        // row and the title bar read this state, so both update without a reload.
        if (response.conversation?.id) {
          const updated = response.conversation;
          setConversations((current) =>
            current.map((item) => (item.id === updated.id ? updated : item)),
          );
        }
        return;
      }
      if (!activeId) return;
      const list = await fetchConversations(activeId);
      setConversations(list.conversations);
      const newest = list.conversations[0];
      if (!newest) return;
      activateConversation(newest.id);
      setHash(activeId, newest.id);
      const response = await fetchConversation(newest.id);
      setMessages(response.messages ?? []);
      setToolRuns(response.tool_runs ?? []);
      setLogSearches(response.log_searches ?? []);
      // The run auto-created a conversation (D32), so the sidebar count moved.
      onConversationsChanged?.();
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        void dropMissingConversation();
        return;
      }
      handleError(err);
    }
  }, [activeId, dropMissingConversation, handleError, onConversationsChanged, activateConversation]);

  // The stream has closed and the server has stored the turn: reload the transcript, then
  // drop the live log cards. The reload's stored rows replace them where they sit, so
  // clearing first would make the cards blink out while the request is in flight.
  const finishRun = useCallback(async () => {
    await refreshAfterRun();
    setLiveLogSearches([]);
  }, [refreshAfterRun]);

  const onStreamEvent = useCallback(
    (event: ConsoleEvent) => {
      // The assistant turn starts at its first command or log search and ends with
      // run_finished (or an error). A finished log search is evidence the turn keeps:
      // it must not fold the trace while later steps still run.
      if (
        event.type === 'log_search_started' ||
        (event.type === 'command_started' && event.initiator === 'assistant')
      ) {
        setTurnActive(true);
      }
      if (event.type === 'run_finished' || event.type === 'error') {
        setTurnActive(false);
      }
      // The reducer ignores unrelated events and marks every still-running search
      // interrupted when the turn ends without a finished event (a Stop, a disconnect).
      setLiveLogSearches((current) => applyLogSearchEvent(current, event));
      const nextLive = applyLiveEvent(liveRunRef.current, event);
      if (nextLive !== liveRunRef.current) {
        liveRunRef.current = nextLive;
        const flush = () => {
          liveFlushedAt.current = Date.now();
          setLiveRun(liveRunRef.current);
        };
        if (event.type !== 'output_chunk' || Date.now() - liveFlushedAt.current >= 100) {
          if (liveFlushTimer.current !== null) {
            window.clearTimeout(liveFlushTimer.current);
            liveFlushTimer.current = null;
          }
          flush();
        } else if (liveFlushTimer.current === null) {
          liveFlushTimer.current = window.setTimeout(() => {
            liveFlushTimer.current = null;
            flush();
          }, 100);
        }
      }
      if (event.type === 'confirmation_required') {
        // The command may have auto-created the conversation (D32), so the event carries
        // the id the decision has to be posted to.
        const open = activeConversationRef.current;
        const conversationId = event.conversation_id || open;
        if (!conversationId) return;
        if (event.conversation_id && event.conversation_id !== open) {
          activateConversation(event.conversation_id);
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
    [activeId, refreshAfterRun, activateConversation],
  );

  const decide = useCallback(
    async (approved: boolean) => {
      if (!confirmation) return;
      setDeciding(true);
      try {
        await sendToolRunDecision(confirmation.conversationId, confirmation.runId, approved);
        if (!approved && confirmation.command) {
          refillCount.current += 1;
          setComposerRefill({ text: confirmation.command, nonce: refillCount.current });
        }
        setConfirmation(null);
      } catch (err) {
        handleError(err);
      } finally {
        setDeciding(false);
      }
    },
    [confirmation, handleError],
  );

  const reloadConversations = useCallback(async () => {
    if (!activeId) return;
    const response = await fetchConversations(activeId);
    setConversations(response.conversations);
  }, [activeId]);

  const openConversation = (id: string) => {
    activateConversation(id);
    setHash(activeId, id);
  };

  const createAndOpenConversation = useCallback(async () => {
    if (!activeId) throw new Error('No cluster selected.');
    const created = await createConversation(activeId);
    const conversation = created.conversation;
    freshConversation.current = conversation.id;
    setMessages([]);
    setToolRuns([]);
    setLogSearches([]);
    setLiveRun(null);
    setLiveLogSearches([]);
    setConfirmation(null);
    setQuotedRun(null);
    setConversations((current) => {
      const next = [conversation, ...current.filter((item) => item.id !== conversation.id)];
      // The server prunes the oldest row after creation when the retention cap applies.
      const limit = status?.conversation_limit ?? 0;
      return limit > 0 ? next.slice(0, limit) : next;
    });
    activateConversation(conversation.id);
    setHash(activeId, conversation.id);
    onConversationsChanged?.();
    return conversation.id;
  }, [activeId, activateConversation, onConversationsChanged, status?.conversation_limit]);

  const startConversation = useCallback(async () => {
    try {
      await createAndOpenConversation();
    } catch (err) {
      handleError(err);
    }
  }, [createAndOpenConversation, handleError]);

  const renameConversation = useCallback(
    async (id: string, title: string) => {
      await patchConversation(id, { title });
      await reloadConversations();
    },
    [reloadConversations],
  );

  const removeConversation = useCallback(
    async (id: string) => {
      await deleteConversation(id);
      await reloadConversations();
      if (id === activeConversationRef.current) {
        activateConversation('');
        setHash(activeId, '');
      }
      onConversationsChanged?.();
    },
    [activeConversation, activeId, reloadConversations, onConversationsChanged],
  );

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

  // A live run renders as one more card at the end of the transcript, with the same
  // badges a stored row carries.
  const liveDTO = useMemo(() => (liveRun ? liveRunDTO(liveRun) : null), [liveRun]);
  const liveFinished = liveRun?.finished ?? false;
  const displayRuns = useMemo(() => {
    // A transcript reload can fetch the stored row while its stream is still open. The
    // live card carries the output; once the command ends, the stored row takes over in
    // place, so no card (or step sentence) vanishes while the reload is in flight.
    const runs = mergeLiveRun(toolRuns, liveDTO, liveFinished);
    // A multi-step model turn keeps only its final command card; the earlier steps are
    // narrated in the conversation.
    return visibleRuns(messages, runs);
  }, [toolRuns, liveDTO, liveFinished, messages]);

  // Live log searches join the stored rows until the reload replaces them. The memo keeps
  // the live DTOs' conversion-time created_at from re-sorting the transcript on renders
  // that did not change either input.
  const displayLogSearches = useMemo(
    () => mergeLiveLogSearch(logSearches, liveLogSearches),
    [logSearches, liveLogSearches],
  );

  const searchItems = useMemo(
    () => transcriptSearchItems(messages, displayRuns, displayLogSearches),
    [messages, displayRuns, displayLogSearches],
  );
  const search = useTranscriptSearch(searchItems);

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
          <a className="console-blocked-link" href="#/settings/ai-provider">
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
        logsAvailable={Boolean(activeCluster?.logs_available)}
        listVisible={listVisible}
        onToggleList={toggleList}
        search={<InlineSearch search={search} />}
      />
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
            <ConversationList
              conversations={conversations}
              activeId={activeConversation}
              limit={status?.conversation_limit}
              onSelect={openConversation}
              onNew={() => void startConversation()}
              onRename={renameConversation}
              onDelete={removeConversation}
            />
          ) : null}
          <main className="console-main" ref={mainRef}>
            <div className="console-thread-wrap">
              <div
                className="console-thread-scroll"
                ref={threadRef}
                onScroll={updateJump}
              >
                {streamNotice ? (
                  <Alert type="warning" showIcon message={`Connection lost: ${streamNotice}`} />
                ) : null}
                {activeConversation ? (
                  <Transcript
                    messages={messages}
                    toolRuns={displayRuns}
                    logSearches={displayLogSearches}
                    query={search.query}
                    activeMatch={search.currentMatch}
                    aiEnabled={Boolean(status?.ai_enabled)}
                    turnRunning={turnActive}
                    onQuote={(run) => setQuotedRun(run)}
                  />
                ) : (
                  <div className="console-empty">
                    <div className="console-empty-icon" aria-hidden="true">
                      <MessageOutlined />
                    </div>
                    <h2>
                      {conversations.length === 0
                        ? `No conversations in ${activeCluster?.name ?? 'this cluster'} yet`
                        : 'No conversation open'}
                    </h2>
                    <p>
                      {conversations.length === 0
                        ? status?.ai_enabled
                          ? 'Type a question or a command below. Your first message starts a new conversation.'
                          : 'Type a kubectl or helm command below. Your first command starts a new conversation.'
                        : 'Pick a conversation from the list, or start a new one.'}
                    </p>
                    <Button
                      type="primary"
                      icon={<PlusOutlined />}
                      onClick={() => void startConversation()}
                    >
                      Start a conversation
                    </Button>
                    <div className="console-empty-examples">
                      <span>Try</span>
                      <code>kubectl get pods -A</code>
                      {status?.ai_enabled ? <span>Why is api-7f9 restarting?</span> : null}
                    </div>
                  </div>
                )}
              </div>
              {showJump ? (
                <Button
                  className="console-jump"
                  shape="circle"
                  aria-label="Jump to the latest message"
                  title="Jump to the latest message"
                  icon={<ArrowDownOutlined />}
                  onClick={jumpToLatest}
                />
              ) : null}
            </div>
            <div className="console-foot">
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
                userInputs={userInputs}
                predictionKey={predictionKey}
                quotedRun={quotedRun}
                hasRunningRun={toolRuns.some((run) => run.Status === 'running')}
                commandRunning={liveRun !== null && !liveRun.finished}
                onSent={appendSentMessage}
                onEnsureConversation={createAndOpenConversation}
                refill={composerRefill}
                onClearQuote={(runId) =>
                  setQuotedRun((current) => (current?.ID === runId ? null : current))
                }
                onEvent={onStreamEvent}
                onFinished={() => void finishRun()}
              />
            </div>
          </main>
        </div>
      )}
    </div>
  );
}
