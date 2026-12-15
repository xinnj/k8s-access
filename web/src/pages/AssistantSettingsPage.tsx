import { useEffect, useState } from 'react';
import { Alert, Card, Spin } from 'antd';
import { ApiError, api } from '../api';
import PageHeader from '../components/PageHeader';
import ProviderForm, { type AdminSettings } from '../console/ProviderForm';
import { useT } from '../i18n';

interface AssistantSettingsPageProps {
  onSessionExpired: () => void;
}

/**
 * Admin page for the global AI provider. The provider is global (D4): one key for the whole
 * deployment, managed here, so users never supply one.
 */
export default function AssistantSettingsPage({ onSessionExpired }: AssistantSettingsPageProps) {
  const t = useT();
  const [settings, setSettings] = useState<AdminSettings | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  useEffect(() => {
    let cancelled = false;
    (async () => {
      try {
        const loaded = await api<AdminSettings>('/api/v1/admin/assistant/settings');
        if (!cancelled) {
          // A never-configured deployment returns {}; normalise so the form starts clean.
          setSettings({
            provider: loaded.provider ?? 'anthropic',
            base_url: loaded.base_url ?? '',
            model: loaded.model ?? '',
            max_output_tokens: loaded.max_output_tokens ?? 4096,
            timeout_seconds: loaded.timeout_seconds ?? 120,
            enabled: loaded.enabled ?? true,
            has_api_key: loaded.has_api_key ?? false,
            api_key_hint: loaded.api_key_hint,
            configured: loaded.configured ?? false,
            updated_at: loaded.updated_at,
          });
        }
      } catch (err) {
        if (cancelled) return;
        if (err instanceof ApiError && err.status === 401) {
          onSessionExpired();
          return;
        }
        setError(err instanceof Error ? err.message : t.assistantSettings.loadFailed);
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

  return (
    <>
      <PageHeader
        kicker={t.nav.administration}
        title={t.nav.aiProvider}
        subtitle={t.assistantSettings.subtitle}
      />
      {loading ? (
        <div className="centered-loading">
          <Spin />
        </div>
      ) : error ? (
        <Alert type="error" showIcon message={error} />
      ) : (
        <Card className="admin-provider-card">
          <ProviderForm initial={settings} onSaved={setSettings} />
        </Card>
      )}
    </>
  );
}
