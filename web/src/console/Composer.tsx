import { useEffect, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { Alert, Button, Input } from 'antd';
import { BASE_PATH, fetchPrediction, isTypedCommand } from '../api';
import { streamAssistant, type ConsoleEvent } from './sse';

interface ComposerProps {
  clusterId: string;
  conversationId: string | null;
  aiEnabled: boolean;
  /** The user's earlier inputs in this conversation, oldest first. */
  userInputs?: string[];
  /** The last assistant message's id when the latest turn involved the model, else ''. */
  predictionKey?: string;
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
  onEvent,
  onFinished,
}: ComposerProps) {
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState('');
  // The model's likely next message, shown as the empty box's placeholder.
  const [prediction, setPrediction] = useState('');
  // -1 means "the user's draft"; otherwise an index into userInputs.
  const [historyIndex, setHistoryIndex] = useState(-1);
  const draft = useRef('');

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

  const command = isTypedCommand(text);
  const trimmed = text.trim();
  const questionWithoutAI = trimmed !== '' && !command && !aiEnabled;

  const placeholder = useMemo(() => {
    // The prediction replaces the hint only while the box is empty (placeholders hide
    // as soon as there is text).
    if (prediction) return prediction;
    if (aiEnabled) return 'Ask, or run a command…';
    return 'Run a command — kubectl … or helm …';
  }, [prediction, aiEnabled]);

  // The mode chip: a command runs directly. When AI is off, the chip must not invite a
  // question the Send button cannot send.
  const modeLabel = command
    ? 'Command · runs directly, no AI'
    : aiEnabled
      ? 'Ask the AI'
      : 'AI off — commands only';

  const send = async () => {
    if (trimmed === '') return;
    setNotice('');
    if (command) {
      await post(
        '/api/v1/me/assistant/console/messages',
        { cluster_id: clusterId, conversation_id: conversationId ?? undefined, content: trimmed },
      );
      return;
    }
    // The Send button is disabled and the mode chip names the state; no extra hint.
    if (!aiEnabled) return;
    if (!conversationId) {
      setNotice('Start a conversation before asking a question.');
      return;
    }
    await post(`/api/v1/me/assistant/conversations/${conversationId}/messages`, {
      content: trimmed,
    });
  };

  const post = async (path: string, body: unknown) => {
    setBusy(true);
    const controller = new AbortController();
    let finished = false;
    const trackFinish = (event: ConsoleEvent) => {
      if (event.type === 'run_finished' || event.type === 'command_finished' || event.type === 'command_denied') {
        finished = true;
      }
      onEvent(event);
    };
    try {
      await streamAssistant(BASE_PATH, path, body, trackFinish, controller.signal);
      if (!finished) {
        // The stream ended mid-run: the command may still be running or the proxy cut it.
        // Tell the user rather than leaving a spinner that never resolves.
        setNotice('Connection lost before the command finished. Check the transcript.');
      } else {
        setText('');
        setPrediction('');
        setHistoryIndex(-1);
        draft.current = '';
      }
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'request failed');
    } finally {
      setBusy(false);
      // The stream is closed, so the server has finished storing: reload now. Terminal
      // events also trigger a reload, but they can arrive just before the row is written.
      onFinished?.();
    }
  };

  // Up/Down walk the user's earlier inputs when the caret is on the first/last line, so
  // multi-line editing still works. Right accepts the placeholder prediction.
  const onKeyDown = (event: KeyboardEvent<HTMLTextAreaElement>) => {
    if (event.shiftKey || event.altKey || event.ctrlKey || event.metaKey) return;
    if (event.key === 'ArrowRight' && text === '' && prediction !== '') {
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
      <Input.TextArea
        aria-label="Command or question"
        placeholder={placeholder}
        value={text}
        onChange={(event) => setText(event.target.value)}
        autoSize={{ minRows: 2, maxRows: 6 }}
        onKeyDown={onKeyDown}
        onPressEnter={(event) => {
          if (!event.shiftKey) {
            event.preventDefault();
            void send();
          }
        }}
      />
      {notice ? <Alert type="info" showIcon message={notice} /> : null}
      <div className="console-composer-row">
        <span className={`console-mode${command ? ' cmd' : ''}`}>{modeLabel}</span>
        <Button
          type="primary"
          loading={busy}
          disabled={questionWithoutAI}
          onClick={() => void send()}
        >
          {command ? 'Run' : 'Send'}
        </Button>
      </div>
    </div>
  );
}
