import { useEffect, useState } from 'react';
import { Alert, Button, Card, InputNumber, Spin, message } from 'antd';
import { ApiError, fetchRetentionSettings, updateRetentionSettings } from '../api';
import PageHeader from '../components/PageHeader';
import { useT } from '../i18n';

interface RetentionSettingsPageProps {
  onSessionExpired: () => void;
}

/**
 * Admin page for the platform retention policy. An hourly worker reads these values; a
 * save never performs the mass delete itself, so the page says when it takes effect.
 */
export default function RetentionSettingsPage({ onSessionExpired }: RetentionSettingsPageProps) {
  const t = useT();
  const [auditDays, setAuditDays] = useState<number | null>(null);
  const [conversationLimit, setConversationLimit] = useState<number | null>(null);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const settings = await fetchRetentionSettings();
        if (cancelled) return;
        setAuditDays(settings.audit_days);
        setConversationLimit(settings.conversation_limit);
      } catch (err) {
        if (cancelled) return;
        if (err instanceof ApiError && err.status === 401) {
          onSessionExpired();
          return;
        }
        setError(err instanceof Error ? err.message : t.retention.loadFailed);
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
    // Load once; a language switch must not discard unsaved edits.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [onSessionExpired]);

  const save = async () => {
    if (
      auditDays === null ||
      conversationLimit === null ||
      auditDays < 0 ||
      conversationLimit < 0 ||
      auditDays > 3650
    ) {
      message.error(t.retention.invalid);
      return;
    }
    setSaving(true);
    setError('');
    try {
      await updateRetentionSettings(auditDays, conversationLimit);
      message.success(t.retention.saved);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setError(err instanceof Error ? err.message : t.retention.saveFailed);
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <PageHeader
        kicker={t.nav.administration}
        title={t.nav.retention}
        subtitle={t.retention.subtitle}
      />
      {loading ? (
        <div className="centered-loading">
          <Spin />
        </div>
      ) : error ? (
        <Alert type="error" showIcon message={error} />
      ) : (
        <Card className="admin-provider-card">
          <div className="retention-form">
            <label className="retention-field">
              <span className="retention-label">{t.retention.auditDays}</span>
              <InputNumber
                aria-label={t.retention.auditDays}
                min={0}
                max={3650}
                precision={0}
                value={auditDays}
                onChange={setAuditDays}
              />
              <span className="retention-hint">{t.retention.auditHint}</span>
            </label>
            <label className="retention-field">
              <span className="retention-label">{t.retention.conversations}</span>
              <InputNumber
                aria-label={t.retention.conversations}
                min={0}
                precision={0}
                value={conversationLimit}
                onChange={setConversationLimit}
              />
              <span className="retention-hint">
                {t.retention.conversationsHint}
              </span>
            </label>
            <Button type="primary" loading={saving} onClick={() => void save()}>
              {t.common.save}
            </Button>
          </div>
        </Card>
      )}
    </>
  );
}
