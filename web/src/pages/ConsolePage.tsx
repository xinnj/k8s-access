import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { Alert, Button, Modal, Spin, message } from 'antd';
import {
  ArrowDownOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MessageOutlined,
  PlusOutlined,
} from '@ant-design/icons';
import {
  ApiError,
  createConversation,
  deleteConversation,
  fetchClusterMCP,
  fetchClusterSkills,
  fetchConsoleStatus,
  fetchConversation,
  fetchConversations,
  patchConversation,
  rewindConversation,
  sendMCPCallDecision,
  sendQuestionAnswer,
  sendToolRunDecision,
  type ClusterMCPServerSummary,
  type ClusterSkillSummary,
  type ConfirmationDecision,
  type ConsoleCluster,
  type ConsoleConversation,
  type ConsoleMessage,
  type ConsoleStatus,
  type LogSearchDTO,
  type MCPCallDTO,
  type ToolRunDTO,
} from '../api';
import { useT } from '../i18n';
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
import {
  applyMCPEvent,
  applyWaitEvent,
  type LiveMCPCall,
  type LiveWait,
} from '../console/liveMCP';
import InlineSearch from '../console/InlineSearch';
import MCPConfirmationCard from '../console/MCPConfirmationCard';
import NewConversationCard from '../console/NewConversationCard';
import QuestionCard from '../console/QuestionCard';
import { applyAskEvent, type LiveAsk } from '../console/liveAsk';
import Transcript from '../console/Transcript';
import {
  messageText,
  transcriptSearchItems,
  visibleRuns,
  type SkillLoad,
} from '../console/transcriptModel';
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
  /** The cluster this console is scoped to; the page does not select or switch clusters. */
  cluster: ConsoleCluster | null;
  /** The conversation named in the route, or '' for none. */
  conversationID: string;
  /** Called when the open conversation changes, so the route can preserve it. */
  onConversationChange: (id: string) => void;
}

export default function ConsolePage({
  onSessionExpired,
  isAdmin = false,
  cluster,
  conversationID,
  onConversationChange,
}: ConsolePageProps) {
  const t = useT();
  const [status, setStatus] = useState<ConsoleStatus | null>(null);
  const [conversations, setConversations] = useState<ConsoleConversation[]>([]);
  const activeId = cluster?.id ?? '';
  const [activeConversation, setActiveConversation] = useState(conversationID);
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
  // The route owns the conversation; follow Back/Forward and tab switches.
  useEffect(() => {
    if (conversationID !== activeConversationRef.current) {
      activateConversation(conversationID);
    }
  }, [conversationID, activateConversation]);
  const [messages, setMessages] = useState<ConsoleMessage[]>([]);
  const [toolRuns, setToolRuns] = useState<ToolRunDTO[]>([]);
  // The server's run registry says a run is active even before it has stored a tool run.
  const [activeRun, setActiveRun] = useState(false);
  // The conversation's stored log searches, reloaded with the transcript.
  const [logSearches, setLogSearches] = useState<LogSearchDTO[]>([]);
  // The conversation's stored MCP calls, reloaded with the transcript.
  const [mcpCalls, setMcpCalls] = useState<MCPCallDTO[]>([]);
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
  // Effective skills for this cluster, shown in the chip and the composer picker.
  const [skills, setSkills] = useState<ClusterSkillSummary[]>([]);
  // Effective MCP servers for this cluster, shown in the MCP chip.
  const [mcpServers, setMcpServers] = useState<ClusterMCPServerSummary[]>([]);
  // Skill loads during the running turn, replaced by stored tool calls on reload.
  const [liveSkills, setLiveSkills] = useState<SkillLoad[]>([]);
  // MCP calls and wait lines from the running turn, replaced on reload.
  const [liveMCP, setLiveMCP] = useState<LiveMCPCall[]>([]);
  const [liveWaits, setLiveWaits] = useState<LiveWait[]>([]);
  // ask_user items from the running turn, replaced on reload.
  const [liveAsks, setLiveAsks] = useState<LiveAsk[]>([]);
  // An ask_user question the server is holding until the user answers it.
  const [question, setQuestion] = useState<{
    conversationId: string;
    toolCallID: string;
    question: string;
    options: string[];
  } | null>(null);
  const [answering, setAnswering] = useState(false);
  // A chat message the server considered unrelated to the open conversation. Nothing was
  // stored; the user chooses to start a new conversation for it or continue here.
  const [newConversation, setNewConversation] = useState<{
    text: string;
    skill?: string;
  } | null>(null);
  const [newConversationBusy, setNewConversationBusy] = useState(false);
  const resendNonce = useRef(0);
  const [resendRequest, setResendRequest] = useState<{
    text: string;
    skill?: string;
    force: boolean;
    nonce: number;
  } | null>(null);
  // An MCP tool call the server is holding until the user approves or denies it.
  const [mcpConfirmation, setMcpConfirmation] = useState<{
    conversationId: string;
    callId: string;
    toolCallID: string;
    server: string;
    tool: string;
    arguments: string;
  } | null>(null);
  const [mcpDeciding, setMcpDeciding] = useState(false);

  useEffect(() => {
    if (!activeId || !status?.ai_enabled) {
      setSkills([]);
      return;
    }
    let cancelled = false;
    fetchClusterSkills(activeId)
      .then((response) => {
        if (!cancelled) setSkills(response.enabled ? response.skills : []);
      })
      .catch(() => {
        if (!cancelled) setSkills([]);
      });
    return () => {
      cancelled = true;
    };
  }, [activeId, status?.ai_enabled]);

  useEffect(() => {
    if (!activeId || !status?.ai_enabled) {
      setMcpServers([]);
      return;
    }
    let cancelled = false;
    fetchClusterMCP(activeId)
      .then((response) => {
        if (!cancelled) setMcpServers(response.enabled ? response.servers : []);
      })
      .catch(() => {
        if (!cancelled) setMcpServers([]);
      });
    return () => {
      cancelled = true;
    };
  }, [activeId, status?.ai_enabled]);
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

  // Another conversation opens at its newest turn even when the reader had scrolled up
  // in the previous one; the jump button belongs to the previous transcript. Declared
  // first so the follow effect below sees the reset on the same render.
  useEffect(() => {
    stuckToBottom.current = true;
    setShowJump(false);
  }, [activeConversation]);

  // A conversation opens at its latest message, and new turns follow while the user is
  // reading the bottom. Scrolling up turns that off until they jump back. `loading` and
  // the cluster list are dependencies because they gate whether the thread is mounted:
  // messages can arrive before either gate opens, leaving the ref null when this first
  // runs — and a missing ref must not lose the initial scroll. Every live state is a
  // dependency because a live card (command output, log search, MCP call, wait, skill or
  // the turn trace) grows the transcript between transcript reloads.
  useEffect(() => {
    const thread = threadRef.current;
    if (!thread) return;
    if (stuckToBottom.current) {
      thread.scrollTop = thread.scrollHeight;
    }
    // Content can grow while the reader is scrolled up, or while scrollTop stays at 0:
    // no scroll event fires that would tell the jump button to appear.
    updateJump();
  }, [
    messages,
    toolRuns,
    logSearches,
    mcpCalls,
    liveRun,
    liveLogSearches,
    liveSkills,
    liveMCP,
    liveWaits,
    liveAsks,
    turnActive,
    loading,
    cluster?.id,
    updateJump,
  ]);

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
  }, [loading, cluster?.id, activeConversation]);

  const jumpToLatest = () => {
    const thread = threadRef.current;
    if (!thread) return;
    thread.scrollTop = thread.scrollHeight;
    stuckToBottom.current = true;
    setShowJump(false);
  };

  // The transcript only reloads when the stream closes, and a follow can run for
  // minutes. Show the sent text at once; the server's copy replaces it on reload.
  const appendSentMessage = useCallback((text: string, skill?: string) => {
    const block: Record<string, string> = { type: 'text', text };
    if (skill) block.skill = skill;
    const id = `pending-${Date.now()}-${Math.random().toString(36).slice(2)}`;
    setMessages((current) => [
      ...current,
      {
        ID: id,
        Role: 'user',
        Content: [block],
        Seq: Number.MAX_SAFE_INTEGER,
        CreatedAt: new Date().toISOString(),
      },
    ]);
    return id;
  }, []);

  const withdrawSentMessage = useCallback((id: string) => {
    setMessages((current) => current.filter((message) => message.ID !== id));
  }, []);

  const handleError = useCallback(
    (err: unknown) => {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setError(err instanceof Error ? err.message : t.common.requestFailed);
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

  useEffect(() => {
    if (!activeId) return;
    let cancelled = false;
    (async () => {
      try {
        const response = await fetchConversations(activeId);
        if (cancelled) return;
        setConversations(response.conversations);
        // The detail effect owns the conversation named in the route, including the silent
        // fallback when retention pruned it. Adopting the newest row here would change
        // the open conversation first, cancel that request, and leave the dead id in the
        // URL. Only a route without a conversation picks the newest one.
        if (activeConversationRef.current) return;
        const fallback = response.conversations[0];
        activateConversation(fallback ? fallback.id : '');
        onConversationChange(fallback ? fallback.id : '');
      } catch (err) {
        if (!cancelled) handleError(err);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [activeId, handleError, activateConversation, onConversationChange]);

  // A conversation can vanish between loads: deleted in another tab, or pruned by the
  // retention worker while the tab stays open. The URL still names it, so every load
  // would show "conversation not found"; fall back to the newest and rewrite the URL.
  const dropMissingConversation = useCallback(async () => {
    setMessages([]);
    setToolRuns([]);
    setLogSearches([]);
    setMcpCalls([]);
    if (!activeId) return;
    try {
      const list = await fetchConversations(activeId);
      setConversations(list.conversations);
      const newest = list.conversations[0];
      activateConversation(newest ? newest.id : '');
      onConversationChange(newest ? newest.id : '');
    } catch (err) {
      handleError(err);
    }
  }, [activeId, handleError, activateConversation, onConversationChange]);

  useEffect(() => {
    if (!activeConversation) {
      setMessages([]);
      setToolRuns([]);
      setLogSearches([]);
      setMcpCalls([]);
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
        setActiveRun(Boolean(response.active_run));
        setLogSearches(response.log_searches ?? []);
        setMcpCalls(response.mcp_calls ?? []);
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
    setNewConversation(null);
  }, [activeConversation]);

  // A live card belongs to the conversation whose stream produced it.
  useEffect(() => {
    liveRunRef.current = null;
    setLiveRun(null);
    setLiveLogSearches([]);
    setLiveSkills([]);
    setLiveMCP([]);
    setLiveWaits([]);
    setLiveAsks([]);
    setQuestion(null);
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
        setActiveRun(Boolean(response.active_run));
        setLogSearches(response.log_searches ?? []);
        setMcpCalls(response.mcp_calls ?? []);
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
      onConversationChange(newest.id);
      const response = await fetchConversation(newest.id);
      setMessages(response.messages ?? []);
      setToolRuns(response.tool_runs ?? []);
      setActiveRun(Boolean(response.active_run));
      setLogSearches(response.log_searches ?? []);
      setMcpCalls(response.mcp_calls ?? []);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        void dropMissingConversation();
        return;
      }
      handleError(err);
    }
  }, [activeId, dropMissingConversation, handleError, activateConversation, onConversationChange]);

  // Rewinds the conversation to the end of an earlier run. Cluster changes stay.
  const restoreRun = useCallback(
    (runMessageId: string) => {
      const conversationId = activeConversationRef.current;
      if (!conversationId) return;
      Modal.confirm({
        title: t.consolePage.restoreTitle,
        content: t.consolePage.restoreBody,
        okText: t.consolePage.restoreConfirm,
        cancelText: t.common.cancel,
        okButtonProps: { danger: true },
        onOk: async () => {
          try {
            await rewindConversation(conversationId, runMessageId);
            // The removed runs may still have live cards from the stream that just ended.
            liveRunRef.current = null;
            setLiveRun(null);
            setTurnActive(false);
            setLiveLogSearches([]);
            setLiveSkills([]);
            setLiveMCP([]);
            setLiveWaits([]);
            setLiveAsks([]);
            setQuestion(null);
            await refreshAfterRun();
          } catch (err) {
            message.error(err instanceof Error ? err.message : t.consolePage.restoreFailed);
          }
        },
      });
    },
    [refreshAfterRun, t],
  );

  // The stream has closed and the server has stored the turn: reload the transcript, then
  // drop the live log cards. The reload's stored rows replace them where they sit, so
  // clearing first would make the cards blink out while the request is in flight.
  const finishRun = useCallback(async () => {
    await refreshAfterRun();
    setLiveLogSearches([]);
    setLiveSkills([]);
    setLiveMCP([]);
    setLiveWaits([]);
    setLiveAsks([]);
  }, [refreshAfterRun]);

  const onStreamEvent = useCallback(
    (event: ConsoleEvent) => {
      // The assistant turn starts at its first command or log search and ends with
      // run_finished (or an error). A finished log search is evidence the turn keeps:
      // it must not fold the trace while later steps still run.
      if (
        event.type === 'log_search_started' ||
        event.type === 'mcp_confirmation_required' ||
        event.type === 'mcp_call_started' ||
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
      // Both MCP reducers return the same array for unrelated events, so a turn of
      // commands does not re-render through these states.
      setLiveMCP((current) => applyMCPEvent(current, event));
      setLiveWaits((current) => applyWaitEvent(current, event));
      setLiveAsks((current) => applyAskEvent(current, event));
      if (event.type === 'skill_loaded' && event.skill) {
        const toolCallID = event.tool_call_id ?? '';
        const load: SkillLoad = {
          toolCallID,
          name: event.skill,
          file: event.skill_file ?? '',
        };
        setLiveSkills((current) =>
          current.some((item) => item.toolCallID === toolCallID && item.name === load.name)
            ? current
            : [...current, load],
        );
      }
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
      if (event.type === 'question_required') {
        // The question may have auto-created the conversation; the event carries its id.
        const open = activeConversationRef.current;
        const conversationId = event.conversation_id || open;
        if (!conversationId) return;
        if (event.conversation_id && event.conversation_id !== open) {
          activateConversation(event.conversation_id);
          onConversationChange(event.conversation_id);
        }
        setQuestion({
          conversationId,
          toolCallID: event.tool_call_id ?? '',
          question: event.question ?? '',
          options: event.options ?? [],
        });
        return;
      }
      if (event.type === 'confirmation_required') {
        // The command may have auto-created the conversation (D32), so the event carries
        // the id the decision has to be posted to.
        const open = activeConversationRef.current;
        const conversationId = event.conversation_id || open;
        if (!conversationId) return;
        if (event.conversation_id && event.conversation_id !== open) {
          activateConversation(event.conversation_id);
          onConversationChange(event.conversation_id);
        }
        setConfirmation({
          conversationId,
          runId: event.tool_run_id ?? '',
          command: event.command ?? '',
          reason: event.reason ?? '',
        });
        return;
      }
      if (event.type === 'mcp_confirmation_required') {
        // MCP confirmations carry the conversation the same way command confirmations do.
        const open = activeConversationRef.current;
        const conversationId = event.conversation_id || open;
        if (!conversationId) return;
        if (event.conversation_id && event.conversation_id !== open) {
          activateConversation(event.conversation_id);
          onConversationChange(event.conversation_id);
        }
        setMcpConfirmation({
          conversationId,
          callId: event.mcp_call_id ?? '',
          toolCallID: event.tool_call_id ?? '',
          server: event.server ?? '',
          tool: event.tool ?? '',
          arguments: event.arguments ?? '',
        });
        return;
      }
      if (event.type === 'mcp_call_started' || event.type === 'mcp_call_finished') {
        // Approved, denied or ended by Stop: the card has done its job.
        const callId = event.mcp_call_id ?? '';
        const toolCallID = event.tool_call_id ?? '';
        setMcpConfirmation((current) => {
          if (!current) return current;
          const matches =
            callId !== '' ? current.callId === callId : current.toolCallID === toolCallID;
          return matches ? null : current;
        });
      }
      if (event.type === 'command_started' || event.type === 'command_denied' || event.type === 'error') {
        // Approved, denied or ended by Stop: the card has done its job.
        setConfirmation(null);
      }
      if (event.type === 'run_finished' || event.type === 'error') {
        setMcpConfirmation(null);
        setQuestion(null);
      }
      if (event.type === 'question_answered') {
        setQuestion((current) =>
          current && current.toolCallID === (event.tool_call_id ?? '') ? null : current,
        );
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
        setStreamNotice(event.reason ?? t.consolePage.runFailed);
      }
    },
    [activeId, refreshAfterRun, activateConversation, onConversationChange],
  );

  const decide = useCallback(
    async (decision: ConfirmationDecision) => {
      if (!confirmation) return;
      setDeciding(true);
      try {
        await sendToolRunDecision(confirmation.conversationId, confirmation.runId, decision);
        if (decision === 'deny' && confirmation.command) {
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

  const decideMCP = useCallback(
    async (decision: ConfirmationDecision) => {
      if (!mcpConfirmation) return;
      setMcpDeciding(true);
      try {
        await sendMCPCallDecision(
          mcpConfirmation.conversationId,
          mcpConfirmation.callId,
          decision,
        );
        setMcpConfirmation(null);
      } catch (err) {
        // A 409 "no pending confirmation" can race the confirmation event. Keep the card
        // so the user can retry instead of clearing it silently.
        handleError(err);
      } finally {
        setMcpDeciding(false);
      }
    },
    [mcpConfirmation, handleError],
  );

  const answerQuestion = useCallback(
    async (text: string) => {
      if (!question) return;
      setAnswering(true);
      try {
        await sendQuestionAnswer(question.conversationId, question.toolCallID, text);
        setQuestion(null);
      } catch (err) {
        // A 409 "no pending question" can race the question event. Keep the card so the
        // user can retry instead of clearing it silently.
        handleError(err);
      } finally {
        setAnswering(false);
      }
    },
    [question, handleError],
  );

  const reloadConversations = useCallback(async () => {
    if (!activeId) return;
    const response = await fetchConversations(activeId);
    setConversations(response.conversations);
  }, [activeId]);

  const openConversation = (id: string) => {
    activateConversation(id);
    onConversationChange(id);
  };

  const createAndOpenConversation = useCallback(async () => {
    if (!activeId) throw new Error(t.consolePage.noClusterSelected);
    const created = await createConversation(activeId);
    const conversation = created.conversation;
    freshConversation.current = conversation.id;
    setMessages([]);
    setToolRuns([]);
    setLogSearches([]);
    setMcpCalls([]);
    setLiveRun(null);
    setLiveLogSearches([]);
    setLiveMCP([]);
    setLiveWaits([]);
    setLiveAsks([]);
    setConfirmation(null);
    setMcpConfirmation(null);
    setQuestion(null);
    setQuotedRun(null);
    setNewConversation(null);
    setConversations((current) => {
      const next = [conversation, ...current.filter((item) => item.id !== conversation.id)];
      // The server prunes the oldest row after creation when the retention cap applies.
      const limit = status?.conversation_limit ?? 0;
      return limit > 0 ? next.slice(0, limit) : next;
    });
    activateConversation(conversation.id);
    onConversationChange(conversation.id);
    return conversation.id;
  }, [activeId, activateConversation, onConversationChange, status?.conversation_limit]);

  const decideNewConversation = useCallback(
    async (createNew: boolean) => {
      if (!newConversation) return;
      const text = newConversation.text;
      const skill = newConversation.skill;
      setNewConversationBusy(true);
      try {
        setNewConversation(null);
        if (createNew) {
          // A new conversation has no history, so the re-send needs no force flag.
          await createAndOpenConversation();
          resendNonce.current += 1;
          setResendRequest({ text, skill, force: false, nonce: resendNonce.current });
        } else {
          resendNonce.current += 1;
          setResendRequest({ text, skill, force: true, nonce: resendNonce.current });
        }
      } catch (err) {
        handleError(err);
      } finally {
        setNewConversationBusy(false);
      }
    },
    [newConversation, createAndOpenConversation, handleError],
  );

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
        onConversationChange('');
      }
    },
    [activeConversation, activeId, reloadConversations, onConversationChange],
  );

  const toggleList = () => {
    setListVisible((visible) => {
      writeListCollapsed(visible);
      return !visible;
    });
  };

  // Every hook must run before any early return: a useMemo below these returns changes
  // the hook count between renders and React throws "Rendered more hooks than during the
  // previous render" (error #310).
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
    () =>
      transcriptSearchItems(
        messages,
        displayRuns,
        displayLogSearches,
        liveSkills,
        mcpCalls,
        liveMCP,
        liveWaits,
        liveAsks,
      ),
    [
      messages,
      displayRuns,
      displayLogSearches,
      liveSkills,
      mcpCalls,
      liveMCP,
      liveWaits,
      liveAsks,
    ],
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
          message={t.myKubeconfigs.consoleMissingTitle}
          description={t.myKubeconfigs.consoleMissingMember}
        />
        {isAdmin ? (
          <a className="console-blocked-link" href="#/settings/ai-provider">
            {t.myKubeconfigs.configureAiProvider}
          </a>
        ) : null}
      </div>
    );
  }

  return (
    <div className="console-page">
      {error ? <Alert type="error" showIcon message={error} /> : null}
      {cluster === null ? (
        <Alert
          type="info"
          showIcon
          message={t.myKubeconfigs.noAccessTitle}
          description={t.myKubeconfigs.noAccessDescription}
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
            <div className="console-conversation-tools">
              <Button
                type="text"
                className="console-list-toggle"
                aria-label={listVisible ? t.consolePage.hideList : t.consolePage.showList}
                aria-pressed={!listVisible}
                icon={listVisible ? <MenuFoldOutlined /> : <MenuUnfoldOutlined />}
                onClick={toggleList}
              />
              <InlineSearch search={search} variant="icon" />
            </div>
            <div className="console-thread-wrap">
              <div
                className="console-thread-scroll"
                ref={threadRef}
                onScroll={updateJump}
              >
                {streamNotice ? (
                  <Alert type="warning" showIcon message={t.consolePage.connectionLost(streamNotice)} />
                ) : null}
                {activeConversation ? (
                  <Transcript
                    messages={messages}
                    toolRuns={displayRuns}
                    logSearches={displayLogSearches}
                    liveSkills={liveSkills}
                    mcpCalls={mcpCalls}
                    liveMCP={liveMCP}
                    liveWaits={liveWaits}
                    liveAsks={liveAsks}
                    query={search.query}
                    activeMatch={search.currentMatch}
                    aiEnabled={Boolean(status?.ai_enabled)}
                    turnRunning={turnActive}
                    onQuote={(run) => setQuotedRun(run)}
                    onRestore={restoreRun}
                    restoreDisabled={
                      turnActive || activeRun || toolRuns.some((run) => run.Status === 'running')
                    }
                  />
                ) : (
                  <div className="console-empty">
                    <div className="console-empty-icon" aria-hidden="true">
                      <MessageOutlined />
                    </div>
                    <h2>
                      {conversations.length === 0
                        ? t.consolePage.noConversationsIn(cluster?.name ?? t.consolePage.thisCluster)
                        : t.consolePage.noConversationOpen}
                    </h2>
                    <p>
                      {conversations.length === 0
                        ? status?.ai_enabled
                          ? t.consolePage.typeQuestion
                          : t.consolePage.typeCommand
                        : t.consolePage.pickConversation}
                    </p>
                    <Button
                      type="primary"
                      icon={<PlusOutlined />}
                      onClick={() => void startConversation()}
                    >
                      {t.consolePage.startConversation}
                    </Button>
                    <div className="console-empty-examples">
                      <span>{t.consolePage.tryIt}</span>
                      <code>kubectl get pods -A</code>
                      {status?.ai_enabled ? <span>{t.consolePage.exampleQuestion}</span> : null}
                    </div>
                  </div>
                )}
              </div>
              {showJump ? (
                <Button
                  className="console-jump"
                  shape="circle"
                  aria-label={t.consolePage.jumpToLatest}
                  title={t.consolePage.jumpToLatest}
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
                  onDecision={(decision) => void decide(decision)}
                />
              ) : null}
              {question ? (
                <QuestionCard
                  key={question.toolCallID}
                  question={question.question}
                  options={question.options}
                  busy={answering}
                  onAnswer={(text) => void answerQuestion(text)}
                />
              ) : null}
              {newConversation ? (
                <NewConversationCard
                  text={newConversation.text}
                  busy={newConversationBusy}
                  onDecision={(createNew) => void decideNewConversation(createNew)}
                />
              ) : null}
              {mcpConfirmation ? (
                <MCPConfirmationCard
                  server={mcpConfirmation.server}
                  tool={mcpConfirmation.tool}
                  arguments={mcpConfirmation.arguments}
                  busy={mcpDeciding}
                  onDecision={(decision) => void decideMCP(decision)}
                />
              ) : null}
              <Composer
                clusterId={activeId}
                conversationId={activeConversation || null}
                aiEnabled={Boolean(status?.ai_enabled)}
                status={status}
                skills={skills}
                logsAvailable={Boolean(cluster?.logs_available)}
                mcpServers={mcpServers}
                userInputs={userInputs}
                predictionKey={predictionKey}
                quotedRun={quotedRun}
                hasRunningRun={activeRun || toolRuns.some((run) => run.Status === 'running')}
                searchOpen={search.isOpen}
                commandRunning={liveRun !== null && !liveRun.finished}
                onSent={appendSentMessage}
                onWithdrawSent={withdrawSentMessage}
                onSuggestNewConversation={(text, skill) => setNewConversation({ text, skill })}
                resendRequest={resendRequest}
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
