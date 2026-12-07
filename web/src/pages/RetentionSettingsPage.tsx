import { useEffect, useState } from 'react';
import { Alert, Button, Card, InputNumber, Spin, message } from 'antd';
import { ApiError, fetchRetentionSettings, updateRetentionSettings } from '../api';
import PageHeader from '../components/PageHeader';

interface RetentionSettingsPageProps {
  onSessionExpired: () => void;
}

/**
 * Admin page for the platform retention policy. An hourly worker reads these values; a
 * save never performs the mass delete itself, so the page says when it takes effect.
 */
export default function RetentionSettingsPage({ onSessionExpired }: RetentionSettingsPageProps) {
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
        setError(err instanceof Error ? err.message : 'could not load retention settings');
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
  }, [onSessionExpired]);

  const save = async () => {
    if (
      auditDays === null ||
      conversationLimit === null ||
      auditDays < 0 ||
      conversationLimit < 0 ||
      auditDays > 3650
    ) {
      message.error(
        'Enter a whole number greater than or equal to 0; audit days may be at most 3,650.',
      );
      return;
    }
    setSaving(true);
    setError('');
    try {
      await updateRetentionSettings(auditDays, conversationLimit);
      message.success('Retention saved. Changes apply within an hour.');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setError(err instanceof Error ? err.message : 'could not save retention settings');
    } finally {
      setSaving(false);
    }
  };

  return (
    <>
      <PageHeader
        kicker="Administration"
        title="Retention"
        subtitle="An hourly job deletes old audit events and surplus conversations. Changes apply within an hour."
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
              <span className="retention-label">Audit events (days)</span>
              <InputNumber
                aria-label="Audit events (days)"
                min={0}
                max={3650}
                precision={0}
                value={auditDays}
                onChange={setAuditDays}
              />
              <span className="retention-hint">0 keeps audit events forever.</span>
            </label>
            <label className="retention-field">
              <span className="retention-label">Conversations per user per cluster</span>
              <InputNumber
                aria-label="Conversations per user per cluster"
                min={0}
                precision={0}
                value={conversationLimit}
                onChange={setConversationLimit}
              />
              <span className="retention-hint">
                0 keeps every conversation. Above the limit, the oldest are deleted first.
              </span>
            </label>
            <Button type="primary" loading={saving} onClick={() => void save()}>
              Save
            </Button>
          </div>
        </Card>
      )}
    </>
  );
}
