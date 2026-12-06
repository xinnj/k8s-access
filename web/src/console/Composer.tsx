import { useMemo, useState } from 'react';
import { Alert, Button, Input } from 'antd';
import { BASE_PATH, isTypedCommand } from '../api';
import { streamAssistant, type ConsoleEvent } from './sse';

interface ComposerProps {
  clusterId: string;
  conversationId: string | null;
  aiEnabled: boolean;
  /** Whether this user's groups grant AI at all; false changes the explanation. */
  aiAllowed: boolean;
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
  aiAllowed,
  onEvent,
  onFinished,
}: ComposerProps) {
  const [text, setText] = useState('');
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState('');

  const command = isTypedCommand(text);
  const trimmed = text.trim();
  const questionWithoutAI = trimmed !== '' && !command && !aiEnabled;
  const questionHint = aiAllowed
    ? 'AI is not available on this deployment, so questions cannot be answered here. Commands still run.'
    : 'AI is not enabled for your groups, so questions cannot be answered here. Commands still run.';

  const placeholder = useMemo(() => {
    if (aiEnabled) return 'Ask, or run a command…';
    return 'Run a command — kubectl … or helm …';
  }, [aiEnabled]);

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
    if (!aiEnabled) {
      setNotice(questionHint);
      return;
    }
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

  return (
    <div className="console-composer">
      <Input.TextArea
        aria-label="Command or question"
        placeholder={placeholder}
        value={text}
        onChange={(event) => setText(event.target.value)}
        autoSize={{ minRows: 2, maxRows: 6 }}
        onPressEnter={(event) => {
          if (!event.shiftKey) {
            event.preventDefault();
            void send();
          }
        }}
      />
      {notice ? <Alert type="info" showIcon message={notice} /> : null}
      {questionWithoutAI ? <Alert type="info" showIcon message={questionHint} /> : null}
      <div className="console-composer-row">
        <span className={`console-mode${command ? ' cmd' : ''}`}>
          {command ? 'Command · runs directly, no AI' : 'Ask the AI'}
        </span>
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
