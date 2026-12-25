import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { flushSync } from 'react-dom';
import { Alert, Button, Input } from 'antd';
import type { TextAreaRef } from 'antd/es/input/TextArea';
import { Tooltip } from 'antd';
import {
  ApiError,
  BASE_PATH,
  fetchPrediction,
  isTypedCommand,
  stopConversation,
  type ChatMessageBody,
  type ClusterMCPServerSummary,
  type ClusterSkillSummary,
  type ConsoleStatus,
  type ToolRunDTO,
} from '../api';
import { useLanguage, useT } from '../i18n';
import { useAIOffReason } from './aiStatus';
import { commandPhase } from './composerPhase';
import { filterSkills, slashQuery, stepHighlight } from './skillMenu';
import { streamAssistant, type ConsoleEvent } from './sse';

interface ComposerProps {
  clusterId: string;
  conversationId: string | null;
  aiEnabled: boolean;
  /** The user's earlier inputs in this conversation, oldest first. */
  userInputs?: string[];
  /** The last assistant message's id when the latest turn involved the model, else ''. */
  predictionKey?: string;
  /** The command whose output is attached; Send carries the user's question with it. */
  quotedRun?: ToolRunDTO | null;
  onClearQuote?: (runId: string) => void;
  /** Effective skills for this cluster; empty when unavailable or not allowed. */
  skills?: ClusterSkillSummary[];
  /** True when this cluster has a log source the user may search through AI. */
  logsAvailable?: boolean;
  /** Effective MCP servers on this cluster; empty hides the chip. */
  mcpServers?: ClusterMCPServerSummary[];
  /** The console status, for the AI-off reason on the mode chip. */
  status?: ConsoleStatus | null;
  /** True when the transcript holds a run still marked running (another tab, or before
   * a reload). Stop must stay reachable even though this tab has no stream to end. */
  hasRunningRun?: boolean;
  /** True while the conversation search is open; Esc clears that first. */
  searchOpen?: boolean;
  /** True while the live card shows a command streaming. A model turn can run a command,
   * and the composer must name that phase rather than "waiting for the assistant". */
  commandRunning?: boolean;
  /** Called with the text of a send, so the transcript can show it at once instead of
   * waiting for the stream to end and reload. */
  onSent?: (text: string, skill?: string) => string | void;
  /** Withdraws an optimistic sent message that the server did not store. */
  onWithdrawSent?: (id: string) => void;
  /**
   * The server answered a chat send with a new-conversation suggestion instead of a run.
   * The text is back in the composer; the page shows the approval card.
   */
  onSuggestNewConversation?: (text: string, skill?: string) => void;
  /**
   * Sends text from outside the box, on the currently open conversation: "Continue here"
   * re-sends with `force`; "Create new conversation" opens a new conversation first and
   * then calls this without `force`.
   */
  resendRequest?: { text: string; skill?: string; force: boolean; nonce: number } | null;
  /**
   * Creates and opens a conversation when the user sends with none open. The first
   * message then goes into that conversation, so the transcript and live card exist
   * before the stream starts.
   */
  onEnsureConversation: () => Promise<string>;
  /**
   * Text to put back into the box, e.g. a command the user canceled at the confirmation
   * card. The nonce makes the same text apply again on a later cancel.
   */
  refill?: { text: string; nonce: number } | null;
  onEvent: (event: ConsoleEvent) => void;
  /**
   * Called after the stream closes. The server returns from the handler only once the run
   * is stored, so this is the reliable moment to reload the transcript: a terminal event
   * can be written before the row is finalized.
   */
  onFinished?: () => void;
}

/**
 * Sends one command or one question. The route is decided by the same first-token rule the
 * server uses: a typed command goes to the console endpoint and never reaches the model; a
 * question goes to the chat endpoint and requires AI to be enabled.
 */
export default function Composer({
  clusterId,
  conversationId,
  aiEnabled,
  userInputs = [],
  predictionKey = '',
  quotedRun = null,
  onClearQuote,
  skills = [],
  logsAvailable = false,
  mcpServers = [],
  status = null,
  hasRunningRun = false,
  searchOpen = false,
  commandRunning = false,
  onSent,
  onWithdrawSent,
  onSuggestNewConversation,
  resendRequest = null,
  onEnsureConversation,
  refill = null,
  onEvent,
  onFinished,
}: ComposerProps) {
  const t = useT();
  const { language } = useLanguage();
  // The AI-off reason for the mode chip's tooltip (no group access, provider off, or no
  // provider). Null while AI is available.
  const aiOffReason = useAIOffReason(status);
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const [starting, setStarting] = useState(false);
  // What the open stream is doing: a command run or a model turn. The button label and
  // the placeholder name it while the user cannot send anything else.
  const [busyKind, setBusyKind] = useState<'command' | 'chat' | null>(null);
  const [stopping, setStopping] = useState(false);
  const [notice, setNotice] = useState('');
  // The model's likely next message, shown as the empty box's placeholder.
  const [prediction, setPrediction] = useState('');
  // -1 means "the user's draft"; otherwise an index into userInputs.
  const [historyIndex, setHistoryIndex] = useState(-1);
  const draft = useRef('');
  const inputRef = useRef<TextAreaRef>(null);
  const [pinnedSkill, setPinnedSkill] = useState('');
  const [menuHighlight, setMenuHighlight] = useState(0);
  const [menuDismissed, setMenuDismissed] = useState(false);
  // The latest text, readable when a long-running stream finishes: only the send that
  // finished may clear the box.
  const textRef = useRef('');
  useEffect(() => {
    textRef.current = text;
  }, [text]);

  // Attaching a command means the user is about to type a requirement; put the caret
  // where they will type it.
  useEffect(() => {
    if (quotedRun) inputRef.current?.focus();
  }, [quotedRun?.ID]);

  // The nonce of the last refill this box applied. A send that started before the refill
  // must not clear it when its stream later ends (a canceled command ends right after the
  // click), so the send compares this value at cleanup time.
  const refillNonce = useRef(0);
  useEffect(() => {
    if (!refill || refill.nonce === refillNonce.current) return;
    refillNonce.current = refill.nonce;
    setText(refill.text);
    setPrediction('');
    setHistoryIndex(-1);
    inputRef.current?.focus();
  }, [refill]);

  useEffect(() => {
    setPrediction('');
    if (!aiEnabled || !conversationId || !predictionKey) return;
    const controller = new AbortController();
    let cancelled = false;
    void fetchPrediction(conversationId, language, controller.signal)
      .then((value) => {
        if (!cancelled) setPrediction(value);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [aiEnabled, conversationId, predictionKey, language]);

  useEffect(() => {
    setHistoryIndex(-1);
  }, [userInputs.length, conversationId]);

  // A quote forces chat mode: the text is a requirement about the attached output, not a
  // command to run, even when it starts with kubectl or helm.
  const command = quotedRun ? false : isTypedCommand(text);
  // The box empties on send, so the chip must remember what the open stream is doing;
  // otherwise it would flip from "Command" to "Ask the AI" as soon as the text goes.
  const commandMode = busy ? busyKind === 'command' : command;
  const trimmed = text.trim();
  const skillQuery = !busy && !command ? slashQuery(text) : null;
  const filteredSkills = useMemo(
    () => (skillQuery === null ? [] : filterSkills(skills, skillQuery)),
    [skills, skillQuery],
  );
  const skillMenuOpen = skillQuery !== null && !menuDismissed && filteredSkills.length > 0;

  // A pinned skill that is no longer offered (admin disabled it, or the cluster changed)
  // must not stay attached.
  useEffect(() => {
    if (pinnedSkill !== '' && !skills.some((skill) => skill.name === pinnedSkill)) {
      setPinnedSkill('');
    }
  }, [skills, pinnedSkill]);
  useEffect(() => {
    setPinnedSkill('');
    setMenuDismissed(false);
  }, [clusterId]);

  // A model turn that runs a command is in the command phase too: the live card is the
  // evidence, whatever route the turn started on.
  const runningPhase = commandPhase(busy, busyKind, commandRunning);

  const placeholder = useMemo(() => {
    if (starting) return t.composer.startingConversation;
    // While something is in flight, say what it is. Send is disabled until it ends, so
    // inviting a send would be wrong.
    if (busy) {
      return runningPhase
        ? t.composer.commandRunning
        : t.composer.waitingForAssistant;
    }
    if (quotedRun) return t.composer.askAboutOutput;
    // The prediction replaces the hint only while the box is empty (placeholders hide
    // as soon as there is text).
    if (prediction) return prediction;
    if (aiEnabled) return t.composer.askOrRun;
    return t.composer.runCommand;
  }, [busy, starting, runningPhase, prediction, aiEnabled, quotedRun, t]);

  // The mode chip: a command runs directly. When AI is off, the chip must not invite a
  // question the Send button cannot send.
  const modeLabel = quotedRun
    ? t.composer.modeAskAttached
    : commandMode
      ? t.composer.modeCommand
      : aiEnabled
        ? t.composer.modeAsk
        : t.composer.modeAiOff;

  const pinSkill = (name: string) => {
    setText('');
    setPinnedSkill(name);
    setMenuHighlight(0);
    setMenuDismissed(false);
    setPrediction('');
    setHistoryIndex(-1);
    draft.current = '';
    inputRef.current?.focus();
  };

  const send = async (options: { force?: boolean } = {}) => {
    // Stop is the only action while a run is in flight; Enter must not start a second
    // stream the server would reject.
    if (busy || starting) return;
    if (trimmed === '' && !quotedRun) return;
    setNotice('');
    if (quotedRun) {
      if (!aiEnabled) return;
      if (!conversationId) {
        setNotice(t.composer.noticeStartFirst);
        return;
      }
      const skillName = pinnedSkill;
      setPinnedSkill('');
      await post(
        `/api/v1/me/assistant/conversations/${conversationId}/tool-runs/${quotedRun.ID}/analyze`,
        { question: trimmed, language, ...(skillName ? { skill: skillName } : {}) },
        trimmed,
        'chat',
        quotedRun.ID,
        skillName,
      );
      return;
    }
    // A send with no open conversation starts one first. This is the same rule for a
    // question and a command, and it means the transcript exists before the stream does.
    let target = conversationId;
    if (!target) {
      setStarting(true);
      try {
        target = await onEnsureConversation();
      } catch (err) {
        setNotice(err instanceof Error ? err.message : t.composer.couldNotStart);
        return;
      } finally {
        setStarting(false);
      }
    }
    if (command) {
      await post(
        '/api/v1/me/assistant/console/messages',
        { cluster_id: clusterId, conversation_id: target, content: trimmed },
        trimmed,
        'command',
      );
      return;
    }
    // The Send button is disabled and the mode chip names the state; no extra hint.
    if (!aiEnabled) return;
    // The browser's IANA zone lets the assistant phrase log times in the user's clock.
    // Older servers ignore the field.
    const skillName = pinnedSkill;
    setPinnedSkill('');
    const body: ChatMessageBody = {
      content: trimmed,
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
      language,
      ...(skillName ? { skill: skillName } : {}),
      ...(options.force ? { force: true } : {}),
    };
    await post(
      `/api/v1/me/assistant/conversations/${target}/messages`,
      body,
      trimmed,
      'chat',
      undefined,
      skillName,
      options.force ?? false,
    );
  };

  const sendRef = useRef<
    (text: string, force: boolean, skill?: string) => Promise<void>
  >(async () => undefined);
  sendRef.current = async (text: string, force: boolean, skill?: string) => {
    if (busy || starting || !aiEnabled) return;
    const skillName = skill ?? pinnedSkill;
    setPinnedSkill('');
    const body: ChatMessageBody = {
      content: text,
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
      language,
      ...(skillName ? { skill: skillName } : {}),
      ...(force ? { force: true } : {}),
    };
    await post(
      `/api/v1/me/assistant/conversations/${conversationId}/messages`,
      body,
      text,
      'chat',
      undefined,
      skillName,
      force,
    );
  };
  // "Continue here" and "Create new conversation" re-send a suggestion's text through
  // this box, so the busy state, notice and stream handling stay in one place.
  useEffect(() => {
    if (!resendRequest) return;
    void sendRef.current(resendRequest.text, resendRequest.force, resendRequest.skill);
    // The nonce makes the same text apply again on a later suggestion.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [resendRequest?.nonce]);

  // Stops the conversation's active run: a follow stream (logs -f, get -w) or a long
  // chat turn. The server holds one run per conversation, so the conversation is enough.
  const stop = async () => {
    if (!conversationId) return;
    setStopping(true);
    try {
      await stopConversation(conversationId);
      // A run stored by another tab (or before a reload) has no local stream whose close
      // would reload the transcript; fetch the final row shortly after the stop.
      if (!busy) window.setTimeout(() => onFinished?.(), 800);
    } catch (err) {
      if (err instanceof ApiError && err.status === 404) {
        // The run already ended; the refresh is what shows its final row.
        window.setTimeout(() => onFinished?.(), 0);
      } else {
        setNotice(err instanceof Error ? err.message : t.composer.couldNotStop);
      }
    } finally {
      setStopping(false);
    }
  };

  // Esc stops the active run from anywhere in the conversation. Open dialogs and
  // dropdowns keep Esc for closing themselves; search and the skill menu close first.
  useEffect(() => {
    if (!conversationId || (!busy && !hasRunningRun)) return;
    const onKey = (event: globalThis.KeyboardEvent) => {
      if (event.key !== 'Escape' || event.isComposing || event.repeat || event.defaultPrevented) return;
      if (searchOpen || skillMenuOpen || stopping) return;
      if (
        document.querySelector(
          '.ant-modal-wrap, .ant-dropdown:not(.ant-dropdown-hidden), .ant-select-dropdown:not(.ant-select-dropdown-hidden)',
        )
      ) {
        return;
      }
      event.preventDefault();
      void stop();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [busy, conversationId, hasRunningRun, searchOpen, skillMenuOpen, stopping]);

  const post = async (
    path: string,
    body: unknown,
    sentText: string,
    kind: 'command' | 'chat',
    runId?: string,
    skill?: string,
    force = false,
  ) => {
    const refillsAtStart = refillNonce.current;
    setBusy(true);
    setBusyKind(kind);
    // The text now lives in the transcript, so the box empties at once. That is also
    // what lets the running placeholder be seen: a filled box hides it. Only a draft,
    // a refill or a restore may fill the box again while this send is open.
    const setBoxText = (value: string) => {
      textRef.current = value;
      setText(value);
    };
    // Show the sent text in the conversation immediately; the server's copy replaces it
    // when the stream closes and the transcript reloads.
    const sentId = sentText.trim() !== '' ? onSent?.(sentText, kind === 'chat' ? skill : undefined) : undefined;
    // The text now lives in the transcript, so the box empties at once. That is also
    // what lets the running placeholder be seen: a filled box hides it. Only a draft, a
    // refill or a restore may fill the box again while this send is open.
    setBoxText('');
    setPrediction('');
    setHistoryIndex(-1);
    draft.current = '';
    const controller = new AbortController();
    let finished = false;
    const trackFinish = (event: ConsoleEvent) => {
      if (event.type === 'run_finished' || event.type === 'command_finished' || event.type === 'command_denied') {
        finished = true;
      }
      if (event.type === 'run_finished' && event.reason === 'stopped') {
        setNotice(t.composer.stopped);
      }
      onEvent(event);
    };
    // A send that never reached the cluster gives its text back; one the user replaced
    // (a new draft or a canceled command handed back) must not be overwritten.
    const restoreSentText = () => {
      if (textRef.current !== '' || refillNonce.current !== refillsAtStart) return;
      setBoxText(sentText);
      inputRef.current?.focus();
    };
    try {
      const result = await streamAssistant(
        BASE_PATH,
        path,
        body,
        trackFinish,
        controller.signal,
        {
          requestFailed: t.common.requestFailed,
          noStream: t.consolePage.noStream,
        },
      );
      if (result.suggestNewConversation) {
        // Nothing was stored: take the optimistic message back, keep the text in the box
        // and let the page ask the user whether to create a new conversation for it.
        if (typeof sentId === 'string') onWithdrawSent?.(sentId);
        restoreSentText();
        onSuggestNewConversation?.(sentText, skill);
        return;
      }
      if (!finished) {
        // The stream ended mid-run: the command may still be running or the proxy cut it.
        // Tell the user rather than leaving a spinner that never resolves, and let them
        // retry with the text they sent.
        setNotice(t.composer.connectionLost);
        restoreSentText();
      } else if (runId) {
        // Only a send that finished clears its attachment; analysis can take minutes and
        // another one may have been attached since.
        onClearQuote?.(runId);
      }
    } catch (err) {
      setNotice(
        err instanceof TypeError
          ? t.composer.connectionLost
          : err instanceof Error
            ? err.message
            : t.common.requestFailed,
      );
      restoreSentText();
    } finally {
      setBusy(false);
      setBusyKind(null);
      // The stream is closed, so the server has finished storing: reload now. Terminal
      // events also trigger a reload, but they can arrive just before the row is written.
      onFinished?.();
    }
  };

  // Up/Down walk the user's earlier inputs when the caret is on the first/last line, so
  // multi-line editing still works. Right accepts the placeholder prediction.
  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return;
    if (skillMenuOpen) {
      if (event.key === 'ArrowDown') {
        event.preventDefault();
        setMenuHighlight((current) => stepHighlight(current, 1, filteredSkills.length));
        return;
      }
      if (event.key === 'ArrowUp') {
        event.preventDefault();
        setMenuHighlight((current) => stepHighlight(current, -1, filteredSkills.length));
        return;
      }
      if (event.key === 'Escape') {
        event.preventDefault();
        setMenuDismissed(true);
        return;
      }
      if (event.key === 'Enter') {
        event.preventDefault();
        const picked = filteredSkills[menuHighlight] ?? filteredSkills[0];
        if (picked) pinSkill(picked.name);
        return;
      }
    }
    if (event.key === 'ArrowRight' && text === '' && prediction !== '' && !quotedRun) {
      event.preventDefault();
      setText(prediction);
      setPrediction('');
      return;
    }
    const caret = event.currentTarget.selectionStart ?? 0;
    if (event.key === 'ArrowUp' && !text.slice(0, caret).includes('\n')) {
      if (userInputs.length === 0) return;
      event.preventDefault();
      if (historyIndex === -1) {
        draft.current = text;
        const next = userInputs.length - 1;
        setHistoryIndex(next);
        setText(userInputs[next]);
      } else if (historyIndex > 0) {
        setHistoryIndex(historyIndex - 1);
        setText(userInputs[historyIndex - 1]);
      }
      return;
    }
    if (event.key === 'ArrowDown' && !text.slice(caret).includes('\n') && historyIndex !== -1) {
      event.preventDefault();
      if (historyIndex >= userInputs.length - 1) {
        setHistoryIndex(-1);
        setText(draft.current);
      } else {
        setHistoryIndex(historyIndex + 1);
        setText(userInputs[historyIndex + 1]);
      }
    }
  };

  return (
    <div className="console-composer">
      {quotedRun ? (
        <div className="console-quote">
          <span className="console-quote-label">
            {t.composer.outputAttached(quotedRun.Command)}
          </span>
          <button
            type="button"
            className="console-quote-remove"
            aria-label={t.composer.removeAttached}
            onClick={() => onClearQuote?.(quotedRun.ID)}
          >
            ×
          </button>
        </div>
      ) : null}
      {skillMenuOpen ? (
        <div className="skill-menu" role="listbox" aria-label={t.composer.pickSkill}>
          <div className="skill-menu-head">{t.composer.skillMenuTitle}</div>
          {filteredSkills.map((skill, index) => (
            <div
              key={skill.name}
              role="option"
              aria-selected={index === menuHighlight}
              className={`skill-menu-row${index === menuHighlight ? ' active' : ''}`}
              onMouseDown={(event) => event.preventDefault()}
              onMouseEnter={() => setMenuHighlight(index)}
              onClick={() => pinSkill(skill.name)}
            >
              <span className="skill-menu-spark" aria-hidden="true">✦</span>
              <span className="skill-menu-name">{skill.name}</span>
              <span className="skill-menu-desc">{skill.description}</span>
            </div>
          ))}
          <div className="skill-menu-foot">{t.composer.skillMenuHint}</div>
        </div>
      ) : null}
      <Input.TextArea
        ref={inputRef}
        aria-label={t.composer.inputAria}
        placeholder={placeholder}
        value={text}
        onChange={(event) => {
          setText(event.target.value);
          setMenuHighlight(0);
          setMenuDismissed(false);
        }}
        autoSize={{ minRows: 2, maxRows: 6 }}
        onKeyDown={onKeyDown}
        onPressEnter={(event) => {
          // Shift+Enter is the browser's own line break. Chrome ignores Option+Enter in a
          // textarea, so Alt+Enter inserts the newline by hand at the caret.
          if (event.shiftKey) return;
          if (skillMenuOpen) return;
          if (event.altKey) {
            event.preventDefault();
            const target = event.target as HTMLTextAreaElement;
            const start = target.selectionStart ?? target.value.length;
            const end = target.selectionEnd ?? start;
            // Flush so the caret is placed in the updated value before the next
            // keystroke: an async restore races the first typed character.
            flushSync(() => setText(`${text.slice(0, start)}\n${text.slice(end)}`));
            target.selectionStart = start + 1;
            target.selectionEnd = start + 1;
            return;
          }
          event.preventDefault();
          void send();
        }}
      />
      {notice ? <Alert type="info" showIcon message={notice} /> : null}
      <div className="console-composer-row">
        <div className="console-mode-group">
          {aiOffReason && !commandMode && quotedRun === null ? (
            <Tooltip title={aiOffReason.text}>
              <span className="console-mode" data-reason={aiOffReason.key}>
                {modeLabel}
              </span>
            </Tooltip>
          ) : (
            <span className={`console-mode${command ? ' cmd' : ''}`}>{modeLabel}</span>
          )}
          {logsAvailable ? (
            <Tooltip title={t.conversationList.logsTooltip}>
              <span className="console-logs-chip">
                <span className="console-chip-dot console-chip-dot-logs" aria-hidden="true" />
                {t.conversationList.logs}
              </span>
            </Tooltip>
          ) : null}
          {skills.length > 0 ? (
            <Tooltip
              title={
                <span className="console-skills-tip">
                  {skills.map((skill) => (
                    <span key={skill.name} className="console-skills-tip-row">
                      <b>{skill.name}</b> {skill.description}
                    </span>
                  ))}
                </span>
              }
            >
              <span className="console-skills-chip" role="status">
                <span className="console-chip-dot console-chip-dot-skills" aria-hidden="true" />
                {t.conversationList.skills}
                <span className="console-skills-count">{skills.length}</span>
              </span>
            </Tooltip>
          ) : null}
          {mcpServers.length > 0 ? (
            <Tooltip
              title={
                <span className="console-mcp-tip">
                  {mcpServers.map((server) => (
                    <span key={server.name} className="console-mcp-tip-row">
                      <b>{server.name}</b>{' '}
                      {t.conversationList.mcpTools(server.tools.length)} ·{' '}
                      {server.auto_run
                        ? t.conversationList.mcpAutoRun
                        : t.conversationList.mcpAsksFirst}
                    </span>
                  ))}
                </span>
              }
            >
              <span className="console-mcp-chip" role="status">
                <span className="console-chip-dot console-chip-dot-mcp" aria-hidden="true" />
                {t.conversationList.mcp}
                <span className="console-mcp-count">{mcpServers.length}</span>
              </span>
            </Tooltip>
          ) : null}
          {pinnedSkill !== '' && !command ? (
            <span className="composer-pinned-tag">
              <span aria-hidden="true">✦</span> {pinnedSkill}
              <button
                type="button"
                aria-label={t.composer.removeSkill}
                onClick={() => setPinnedSkill('')}
              >
                ×
              </button>
            </span>
          ) : null}
        </div>
        {/* One right-aligned group: Stop sits immediately left of the primary button. */}
        <div className="console-actions">
          {(busy || hasRunningRun) && conversationId ? (
            <Tooltip title={t.composer.stopTooltip}>
              <Button loading={stopping} onClick={() => void stop()}>
                {t.composer.stop}
              </Button>
            </Tooltip>
          ) : null}
          <Button
            type="primary"
            loading={busy || starting}
            disabled={busy || starting || (trimmed === '' && !quotedRun) || (!command && !aiEnabled)}
            onClick={() => void send()}
          >
            {starting
              ? t.composer.starting
              : busy
                ? runningPhase
                  ? t.composer.running
                  : t.composer.waiting
                : command
                  ? t.composer.run
                  : t.composer.send}
          </Button>
        </div>
      </div>
    </div>
  );
}
