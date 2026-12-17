import { Button, message } from 'antd';
import { copyText } from '../api';
import { useT } from '../i18n';
import { formatDuration, groupRole, prettyJSON, toolInputText } from './assistantDebugModel';
import type { CaptureRequest, CaptureResponse } from './assistantDebugModel';

interface AssistantDebugCallViewProps {
  request: CaptureRequest | null | undefined;
  response: CaptureResponse | null | undefined;
  error: string;
  durationMs: number;
  /** The raw request and response, kept for the raw JSON fold. */
  rawRequest: unknown;
  rawResponse: unknown;
}

/**
 * One captured provider call. Requests and replies are model output: every string is
 * rendered as text by React, never as HTML or Markdown, and links are not turned into
 * clickable elements. Long values scroll inside fixed-height boxes.
 */
export default function AssistantDebugCallView({
  request,
  response,
  error,
  durationMs,
  rawRequest,
  rawResponse,
}: AssistantDebugCallViewProps) {
  const t = useT();
  const messages = request?.messages ?? [];
  const tools = request?.tools ?? [];
  const system = request?.system ?? '';
  const responseBlocks = response?.content ?? [];

  const copy = async (text: string) => {
    try {
      await copyText(text);
      message.success(t.assistantDebug.copied);
    } catch {
      message.error(t.assistantDebug.copyFailed);
    }
  };

  const block = (item: { type?: string; text?: string; tool_call_id?: string; tool_name?: string; input?: unknown; is_error?: boolean }, index: number) => {
    if (item.type === 'text') {
      return (
        <div className="debug-text" key={index}>
          {item.text ?? ''}
        </div>
      );
    }
    if (item.type === 'tool_call') {
      return (
        <div className="debug-block" key={index}>
          <div className="debug-block-head">
            <span className="debug-block-type">tool_call</span>
            <span className="debug-tool-name">{item.tool_name ?? ''}</span>
            <span className="debug-mono-id">{item.tool_call_id ?? ''}</span>
          </div>
          <pre>{toolInputText(item.input)}</pre>
        </div>
      );
    }
    if (item.type === 'tool_result') {
      return (
        <div className={`debug-block${item.is_error ? ' error' : ''}`} key={index}>
          <div className="debug-block-head">
            <span className="debug-block-type">tool_result</span>
            <span className="debug-tool-name">{item.tool_name ?? ''}</span>
            <span className="debug-mono-id">{item.tool_call_id ?? ''}</span>
            {item.is_error ? (
              <span className="debug-badge error">{t.assistantDebug.errorBadge}</span>
            ) : null}
          </div>
          <pre>{item.text ?? ''}</pre>
        </div>
      );
    }
    return (
      <div className="debug-text" key={index}>
        {prettyJSON(item)}
      </div>
    );
  };

  return (
    <div className="debug-call-grid">
      <section className="debug-card">
        <div className="debug-card-head">
          <div className="debug-card-title">
            {t.assistantDebug.request}
            <span className="debug-count">{t.assistantDebug.messageCount(messages.length)}</span>
          </div>
          <div className="debug-card-actions">
            <Button size="small" onClick={() => void copy(prettyJSON(rawRequest))}>
              {t.assistantDebug.copyJson}
            </Button>
          </div>
        </div>
        <div className="debug-card-body">
          <details className="debug-fold">
            <summary>
              <span className="debug-fold-title">{t.assistantDebug.systemPrompt}</span>
              <span className="debug-fold-meta">{t.assistantDebug.chars(system.length)}</span>
            </summary>
            <pre>{system}</pre>
          </details>
          <div>
            <div className="debug-section-label">{t.assistantDebug.messages(messages.length)}</div>
            <div className="debug-msg-list">
              {messages.map((item, index) => {
                const { role, sentAsUserMessage } = groupRole(item);
                return (
                  <div className="debug-msg" key={index}>
                    <div className="debug-msg-head">
                      <span className={`debug-role ${role}`}>
                        {role === 'user'
                          ? t.assistantDebug.roleUser
                          : role === 'assistant'
                            ? t.assistantDebug.roleAssistant
                            : t.assistantDebug.roleTool}
                      </span>
                      {sentAsUserMessage ? (
                        <span className="debug-note">{t.assistantDebug.sentAsUserMessage}</span>
                      ) : null}
                    </div>
                    <div className="debug-msg-body">
                      {(item.content ?? []).map(block)}
                    </div>
                  </div>
                );
              })}
            </div>
          </div>
          {tools.length > 0 ? (
            <details className="debug-fold">
              <summary>
                <span className="debug-fold-title">{t.assistantDebug.tools(tools.length)}</span>
                <span className="debug-fold-meta">
                  {tools.map((tool) => tool.name ?? '').join(', ')}
                </span>
              </summary>
              <div className="debug-tool-list">
                {tools.map((tool, index) => (
                  <div className="debug-tool-def" key={index}>
                    <div className="debug-tool-head">
                      <span className="debug-tool-name">{tool.name ?? ''}</span>
                      <span className="debug-fold-meta">{t.assistantDebug.toolDefinition}</span>
                    </div>
                    <div className="debug-tool-desc">{tool.description ?? ''}</div>
                    <pre>{prettyJSON(tool.input_schema ?? {})}</pre>
                  </div>
                ))}
              </div>
            </details>
          ) : null}
          {request?.max_tokens !== undefined ? (
            <div className="debug-call-foot">
              <span>{t.assistantDebug.maxTokens}</span>
              <b>{request.max_tokens}</b>
            </div>
          ) : null}
        </div>
      </section>

      <section className={`debug-card${error ? ' error' : ''}`}>
        <div className="debug-card-head">
          <div className="debug-card-title">
            {t.assistantDebug.response}
            {error ? (
              <span className="debug-badge error">{t.assistantDebug.errorLabel}</span>
            ) : response?.stop_reason ? (
              <span className="debug-stop-chip">
                {t.assistantDebug.stopReason(response.stop_reason)}
              </span>
            ) : null}
          </div>
          <div className="debug-card-actions">
            <Button
              size="small"
              onClick={() =>
                void copy(rawResponse === null || rawResponse === undefined ? 'null' : prettyJSON(rawResponse))
              }
            >
              {t.assistantDebug.copyJson}
            </Button>
          </div>
        </div>
        <div className="debug-card-body">
          {error ? (
            <div className="debug-error-box">{error}</div>
          ) : !response ? (
            <div className="debug-empty-note">{t.assistantDebug.noResponseRecorded}</div>
          ) : responseBlocks.length === 0 ? (
            <div className="debug-empty-note">{t.assistantDebug.noContent}</div>
          ) : (
            responseBlocks.map(block)
          )}
        </div>
      </section>

      <details className="debug-fold debug-raw">
        <summary>
          <span className="debug-fold-title">{t.assistantDebug.rawJson}</span>
          <span className="debug-fold-meta">
            {t.assistantDebug.rawMeta(response !== null && response !== undefined)}
          </span>
        </summary>
        <div className="debug-raw-grid">
          <div className="debug-raw-part">
            <div className="debug-section-label">{t.assistantDebug.rawRequest}</div>
            <pre>{prettyJSON(rawRequest)}</pre>
          </div>
          <div className="debug-raw-part">
            <div className="debug-section-label">{t.assistantDebug.rawResponse}</div>
            <pre>{rawResponse === null || rawResponse === undefined ? 'null' : prettyJSON(rawResponse)}</pre>
          </div>
        </div>
      </details>

      <div className="debug-call-total">{formatDuration(durationMs)}</div>
    </div>
  );
}
