import { useCallback, useEffect, useState } from 'react';
import { Alert, Button, Spin, message } from 'antd';
import { ArrowLeftOutlined } from '@ant-design/icons';
import {
  ApiError,
  fetchAssistantDebugCall,
  fetchAssistantDebugRun,
  type AssistantDebugCallDetail,
  type AssistantDebugCallSummary,
  type AssistantDebugRun,
} from '../api';
import PageHeader from '../components/PageHeader';
import { useLanguage, useT } from '../i18n';
import { formatDateTime } from '../console/formatTime';
import AssistantDebugCallView from './AssistantDebugCallView';
import {
  formatDuration,
  initialsOf,
  stepKind,
  type CaptureRequest,
  type CaptureResponse,
} from './assistantDebugModel';

interface AssistantDebugRunPageProps {
  runID: string;
  onBack: () => void;
  onSessionExpired: () => void;
}

/**
 * One captured run: its metadata, its calls in step order, and the selected call's
 * recorded request and response. The call list comes with the run; a call payload is
 * fetched only when its step is selected.
 */
export default function AssistantDebugRunPage({
  runID,
  onBack,
  onSessionExpired,
}: AssistantDebugRunPageProps) {
  const t = useT();
  const { language } = useLanguage();
  const [run, setRun] = useState<AssistantDebugRun | null>(null);
  const [calls, setCalls] = useState<AssistantDebugCallSummary[]>([]);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [missing, setMissing] = useState(false);
  const [selectedId, setSelectedId] = useState('');
  const [detail, setDetail] = useState<AssistantDebugCallDetail | null>(null);
  const [detailLoading, setDetailLoading] = useState(false);
  const [detailError, setDetailError] = useState('');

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

  const loadRun = useCallback(async () => {
    setLoading(true);
    setLoadError('');
    setMissing(false);
    try {
      const response = await fetchAssistantDebugRun(runID);
      setRun(response.run);
      setCalls(response.calls);
      setSelectedId((current) => {
        if (current && response.calls.some((call) => call.id === current)) return current;
        return response.calls[0]?.id ?? '';
      });
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      if (err instanceof ApiError && err.status === 404) {
        setMissing(true);
        return;
      }
      setLoadError(err instanceof Error ? err.message : t.assistantDebug.runLoadFailed);
    } finally {
      setLoading(false);
    }
  }, [runID, onSessionExpired, t.assistantDebug.runLoadFailed]);

  useEffect(() => {
    void loadRun();
  }, [loadRun]);

  useEffect(() => {
    if (!selectedId) {
      setDetail(null);
      return;
    }
    let cancelled = false;
    setDetailLoading(true);
    setDetailError('');
    setDetail(null);
    (async () => {
      try {
        const response = await fetchAssistantDebugCall(selectedId);
        if (!cancelled) setDetail(response.call);
      } catch (err) {
        if (cancelled) return;
        if (err instanceof ApiError && err.status === 401) {
          onSessionExpired();
          return;
        }
        setDetailError(err instanceof Error ? err.message : t.assistantDebug.callLoadFailed);
      } finally {
        if (!cancelled) setDetailLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [selectedId, onSessionExpired, t.assistantDebug.callLoadFailed]);

  const selected = calls.find((call) => call.id === selectedId) ?? null;

  if (loading) {
    return (
      <>
        <button type="button" className="debug-back" onClick={onBack}>
          <ArrowLeftOutlined /> {t.assistantDebug.back}
        </button>
        <div className="centered-loading">
          <Spin />
        </div>
      </>
    );
  }

  if (missing) {
    return (
      <>
        <button type="button" className="debug-back" onClick={onBack}>
          <ArrowLeftOutlined /> {t.assistantDebug.back}
        </button>
        <Alert type="warning" showIcon message={t.assistantDebug.runMissing} />
      </>
    );
  }

  if (loadError || !run) {
    return (
      <>
        <button type="button" className="debug-back" onClick={onBack}>
          <ArrowLeftOutlined /> {t.assistantDebug.back}
        </button>
        <Alert type="error" showIcon message={loadError || t.assistantDebug.runLoadFailed} />
      </>
    );
  }

  const initials = initialsOf(run.user_display_name, run.user_email);

  return (
    <>
      <button type="button" className="debug-back" onClick={onBack}>
        <ArrowLeftOutlined /> {t.assistantDebug.back}
      </button>
      <div className="debug-run-head">
        <div className="debug-run-kicker">
          {t.assistantDebug.runKicker(run.kind, run.provider)}
        </div>
        <h1 className="debug-run-title">{run.conversation_title || t.assistantDebug.untitledConversation}</h1>
        <div className="debug-run-meta">
          <span className="debug-person">
            <span className="debug-avatar small">{initials}</span>
            {run.user_display_name || run.user_email}
            <span className="debug-email">&lt;{run.user_email}&gt;</span>
          </span>
          <span className="debug-cluster-pill">{run.cluster}</span>
          <span>{formatDateTime(run.created_at, language)}</span>
          <span className="debug-sep">·</span>
          <span>{t.assistantDebug.runMeta(run.call_count, formatDuration(run.duration_ms))}</span>
        </div>
      </div>

      <div className="debug-run-grid">
        <aside className="debug-run-side">
          <div className="debug-side-card">
            <div className="debug-side-label">{t.assistantDebug.runInfo}</div>
            <dl className="debug-kv">
              <dt>{t.assistantDebug.model}</dt>
              <dd className="mono">{run.model}</dd>
              <dt>{t.assistantDebug.provider}</dt>
              <dd>{run.provider}</dd>
              <dt>{t.assistantDebug.kind}</dt>
              <dd>{run.kind === 'analyze' ? t.assistantDebug.kindAnalyze : t.assistantDebug.kindChat}</dd>
              <dt>{t.assistantDebug.runId}</dt>
              <dd className="mono" title={run.id}>
                {run.id.slice(0, 8)}…
              </dd>
            </dl>
          </div>
          <div className="debug-side-card">
            <div className="debug-side-label">{t.assistantDebug.callList}</div>
            <div className="debug-call-nav">
              {calls.map((call) => (
                <button
                  type="button"
                  key={call.id}
                  className={`debug-call-nav-item${call.id === selectedId ? ' active' : ''}${
                    call.error ? ' failed' : ''
                  }`}
                  onClick={() => setSelectedId(call.id)}
                >
                  <span className="debug-call-nav-top">
                    <span className="debug-call-nav-no">{t.assistantDebug.stepLabel(call.step)}</span>
                    <span className="debug-call-nav-dur">{formatDuration(call.duration_ms)}</span>
                  </span>
                  <span className="debug-call-nav-label">{stepKind(call, null, t)}</span>
                </button>
              ))}
            </div>
          </div>
        </aside>

        <section className="debug-run-main">
          {selected ? (
            <>
              <div className="debug-step-meta">
                <span className="strong">{t.assistantDebug.stepLabel(selected.step)}</span>
                <span>
                  {stepKind(selected, (detail?.response as CaptureResponse | null) ?? null, t)}
                </span>
                <span className="debug-sep">·</span>
                <span>{formatDuration(selected.duration_ms)}</span>
                <span className="debug-sep">·</span>
                <span>{run.model}</span>
                <span className="debug-sep">·</span>
                <span>
                  {selected.error
                    ? t.assistantDebug.noResponse
                    : t.assistantDebug.stopReason(
                        ((detail?.response as CaptureResponse | null)?.stop_reason as string) || '—',
                      )}
                </span>
              </div>

              {detailLoading ? (
                <div className="centered-loading">
                  <Spin />
                </div>
              ) : detailError ? (
                <Alert type="error" showIcon message={detailError} />
              ) : detail ? (
                <AssistantDebugCallView
                  request={detail.request as CaptureRequest | null}
                  response={detail.response as CaptureResponse | null}
                  error={detail.error}
                  durationMs={detail.duration_ms}
                  rawRequest={detail.request}
                  rawResponse={detail.response}
                />
              ) : null}
            </>
          ) : (
            <Alert type="info" showIcon message={t.assistantDebug.selectCall} />
          )}
        </section>
      </div>
    </>
  );
}
