import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { flushSync } from 'react-dom';
import { Alert, Button, Input } from 'antd';
import type { TextAreaRef } from 'antd/es/input/TextArea';
import {
  ApiError,
  BASE_PATH,
  fetchPrediction,
  isTypedCommand,
  stopConversation,
  type ChatMessageBody,
  type ToolRunDTO,
} from '../api';
import { commandPhase } from './composerPhase';
import { streamAssistant, type ConsoleEvent } from './sse';

/**
 * A fetch the network layer rejected reports only "Failed to fetch"; a stream that ends
 * early says the same thing in words the user can act on. Both mean the console lost
 * the run, which the server marks interrupted.
 */
const CONNECTION_LOST = 'Connection lost before the command finished. Check the transcript.';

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
  /** True when the transcript holds a run still marked running (another tab, or before
   * a reload). Stop must stay reachable even though this tab has no stream to end. */
  hasRunningRun?: boolean;
  /** True while the live card shows a command streaming. A model turn can run a command,
   * and the composer must name that phase rather than "waiting for the assistant". */
  commandRunning?: boolean;
  /** Called with the text of a send, so the transcript can show it at once instead of
   * waiting for the stream to end and reload. */
  onSent?: (text: string) => void;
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
  hasRunningRun = false,
  commandRunning = false,
  onSent,
  onEnsureConversation,
  refill = null,
  onEvent,
  onFinished,
}: ComposerProps) {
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
    void fetchPrediction(conversationId, controller.signal)
      .then((value) => {
        if (!cancelled) setPrediction(value);
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
      controller.abort();
    };
  }, [aiEnabled, conversationId, predictionKey]);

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

  // A model turn that runs a command is in the command phase too: the live card is the
  // evidence, whatever route the turn started on.
  const runningPhase = commandPhase(busy, busyKind, commandRunning);

  const placeholder = useMemo(() => {
    if (starting) return 'Starting a conversation…';
    // While something is in flight, say what it is. Send is disabled until it ends, so
    // inviting a send would be wrong.
    if (busy) {
      return runningPhase
        ? 'Command is running — Stop it or wait for it to finish.'
        : 'Waiting for the assistant…';
    }
    if (quotedRun) return 'Ask about this output — blank asks the default question.';
    // The prediction replaces the hint only while the box is empty (placeholders hide
    // as soon as there is text).
    if (prediction) return prediction;
    if (aiEnabled) return 'Ask, or run a command…';
    return 'Run a command — kubectl … or helm …';
  }, [busy, starting, runningPhase, prediction, aiEnabled, quotedRun]);

  // The mode chip: a command runs directly. When AI is off, the chip must not invite a
  // question the Send button cannot send.
  const modeLabel = quotedRun
    ? 'Ask the AI · output attached'
    : commandMode
      ? 'Command · runs directly, no AI'
      : aiEnabled
        ? 'Ask the AI'
        : 'AI off — commands only';

  const send = async () => {
    // Stop is the only action while a run is in flight; Enter must not start a second
    // stream the server would reject.
    if (busy || starting) return;
    if (trimmed === '' && !quotedRun) return;
    setNotice('');
    if (quotedRun) {
      if (!aiEnabled) return;
      if (!conversationId) {
        setNotice('Start a conversation before asking a question.');
        return;
      }
      await post(
        `/api/v1/me/assistant/conversations/${conversationId}/tool-runs/${quotedRun.ID}/analyze`,
        { question: trimmed },
        trimmed,
        'chat',
        quotedRun.ID,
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
        setNotice(err instanceof Error ? err.message : 'Could not start a conversation.');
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
    const body: ChatMessageBody = {
      content: trimmed,
      timezone: Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC',
    };
    await post(`/api/v1/me/assistant/conversations/${target}/messages`, body, trimmed, 'chat');
  };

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
        setNotice(err instanceof Error ? err.message : 'could not stop the run');
      }
    } finally {
      setStopping(false);
    }
  };

  const post = async (
    path: string,
    body: unknown,
    sentText: string,
    kind: 'command' | 'chat',
    runId?: string,
  ) => {
    const refillsAtStart = refillNonce.current;
    setBusy(true);
    setBusyKind(kind);
    // Show the sent text in the conversation immediately; the server's copy replaces it
    // when the stream closes and the transcript reloads.
    if (sentText.trim() !== '') onSent?.(sentText);
    // The text now lives in the transcript, so the box empties at once. That is also
    // what lets the running placeholder be seen: a filled box hides it. Only a draft,
    // a refill or a restore may fill the box again while this send is open.
    const setBoxText = (value: string) => {
      textRef.current = value;
      setText(value);
    };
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
      await streamAssistant(BASE_PATH, path, body, trackFinish, controller.signal);
      if (!finished) {
        // The stream ended mid-run: the command may still be running or the proxy cut it.
        // Tell the user rather than leaving a spinner that never resolves, and let them
        // retry with the text they sent.
        setNotice(CONNECTION_LOST);
        restoreSentText();
      } else if (runId) {
        // Only a send that finished clears its attachment; analysis can take minutes and
        // another one may have been attached since.
        onClearQuote?.(runId);
      }
    } catch (err) {
      setNotice(
        err instanceof TypeError ? CONNECTION_LOST : err instanceof Error ? err.message : 'request failed',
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
            Output of <code>{quotedRun.Command}</code> attached
          </span>
          <button
            type="button"
            className="console-quote-remove"
            aria-label="Remove attached output"
            onClick={() => onClearQuote?.(quotedRun.ID)}
          >
            ×
          </button>
        </div>
      ) : null}
      <Input.TextArea
        ref={inputRef}
        aria-label="Command or question"
        placeholder={placeholder}
        value={text}
        onChange={(event) => setText(event.target.value)}
        autoSize={{ minRows: 2, maxRows: 6 }}
        onKeyDown={onKeyDown}
        onPressEnter={(event) => {
          // Shift+Enter is the browser's own line break. Chrome ignores Option+Enter in a
          // textarea, so Alt+Enter inserts the newline by hand at the caret.
          if (event.shiftKey) return;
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
        <span className={`console-mode${command ? ' cmd' : ''}`}>{modeLabel}</span>
        {/* One right-aligned group: Stop sits immediately left of the primary button. */}
        <div className="console-actions">
          {(busy || hasRunningRun) && conversationId ? (
            <Button loading={stopping} onClick={() => void stop()}>
              Stop
            </Button>
          ) : null}
          <Button
            type="primary"
            loading={busy || starting}
            disabled={busy || starting || (trimmed === '' && !quotedRun) || (!command && !aiEnabled)}
            onClick={() => void send()}
          >
            {starting
              ? 'Starting…'
              : busy
                ? runningPhase
                  ? 'Running…'
                  : 'Waiting…'
                : command
                  ? 'Run'
                  : 'Send'}
          </Button>
        </div>
      </div>
    </div>
  );
}
