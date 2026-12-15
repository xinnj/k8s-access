import { useEffect, useState } from 'react';
import { Alert, Button, Form, Input, InputNumber, Select, Switch, Typography, message } from 'antd';
import { api } from '../api';
import { useLanguage, useT } from '../i18n';
import { normaliseBaseURL, toSavePayload, type AdminSettingsForm } from './adminSettings';

export interface AdminSettings {
  provider: 'anthropic' | 'openai';
  base_url: string;
  model: string;
  max_output_tokens: number;
  timeout_seconds: number;
  enabled: boolean;
  has_api_key: boolean;
  /** A masked form of the stored key, enough to tell keys apart. Never the key itself. */
  api_key_hint?: string;
  configured: boolean;
  updated_at?: string;
}

interface ProviderFormProps {
  initial: AdminSettings | null;
  onSaved: (settings: AdminSettings) => void;
}

/**
 * The AI provider form. The key is never prefilled; a masked hint tells the admin which
 * key is stored. The key is omitted from the save payload unless the field was edited, so
 * saving other fields keeps the stored key.
 */
export default function ProviderForm({ initial, onSaved }: ProviderFormProps) {
  const t = useT();
  const { language } = useLanguage();
  const [form, setForm] = useState<AdminSettingsForm>({
    provider: 'anthropic',
    baseUrl: '',
    model: '',
    maxTokens: 4096,
    timeout: 120,
    enabled: true,
  });
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [testResult, setTestResult] = useState<{ ok: boolean; text: string } | null>(null);

  useEffect(() => {
    if (!initial || !initial.configured) return;
    setForm({
      provider: initial.provider,
      baseUrl: initial.base_url,
      model: initial.model,
      maxTokens: initial.max_output_tokens,
      timeout: initial.timeout_seconds,
      enabled: initial.enabled,
    });
  }, [initial]);

  // The key being edited, if any. Undefined means "not editing": the box shows the
  // stored key's mask (or stays empty when nothing is stored).
  const keyTouched = Boolean(form.apiKey);

  const save = async () => {
    setSaveError('');
    setSaving(true);
    try {
      const payload = toSavePayload(form, keyTouched);
      const saved = await api<AdminSettings>('/api/v1/admin/assistant/settings', {
        method: 'PUT',
        body: JSON.stringify(payload),
      });
      // Drop the typed key from component state once it is stored; the field falls back
      // to the mask from the save response.
      setForm((current) => ({ ...current, baseUrl: saved.base_url, apiKey: undefined }));
      onSaved(saved);
      message.success(t.providerForm.saved);
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : t.providerForm.saveFailed);
    } finally {
      setSaving(false);
    }
  };

  const testConnection = async () => {
    setTesting(true);
    setTestResult(null);
    try {
      // Send the form's current values, saved or not: the admin must be able to test before
      // the first save and to test an edit without saving it. The server falls back to the
      // stored key when api_key is omitted.
      const result = await api<{ ok: boolean; error?: string }>('/api/v1/admin/assistant/test', {
        method: 'POST',
        body: JSON.stringify(toSavePayload(form, keyTouched)),
      });
      setTestResult(
        result.ok
          ? { ok: true, text: t.logSource.connectionWorks }
          : { ok: false, text: result.error ?? t.providerForm.rejected },
      );
    } catch (err) {
      setTestResult({ ok: false, text: err instanceof Error ? err.message : t.providerForm.testFailedCall });
    } finally {
      setTesting(false);
    }
  };

  const storedKey = Boolean(initial?.has_api_key);
  // A stored key is shown as a mask. The mask is not a key: focusing the box clears it,
  // and an empty draft on blur restores it.
  const keyValue = form.apiKey ?? (storedKey ? (initial?.api_key_hint ?? '') : '');

  return (
    <Form layout="vertical" requiredMark={false} className="admin-provider-form">
      <Form.Item label={t.providerForm.provider}>
        <Select
          aria-label={t.providerForm.provider}
          value={form.provider}
          onChange={(value) => setForm((current) => ({ ...current, provider: value }))}
          options={[
            { value: 'anthropic', label: 'Anthropic' },
            { value: 'openai', label: t.providerForm.openaiCompatible },
          ]}
        />
      </Form.Item>
      <Form.Item
        label={t.providerForm.baseUrl}
        extra={
          form.provider === 'anthropic'
            ? t.providerForm.baseUrlHintAnthropic
            : t.providerForm.baseUrlHintOpenai
        }
      >
        <Input
          aria-label={t.providerForm.baseUrl}
          value={form.baseUrl}
          onChange={(event) =>
            setForm((current) => ({ ...current, baseUrl: event.target.value }))
          }
          onBlur={() => setForm((current) => ({ ...current, baseUrl: normaliseBaseURL(current.baseUrl) }))}
        />
      </Form.Item>
      <Form.Item label={t.providerForm.model}>
        <Input
          aria-label={t.providerForm.model}
          value={form.model}
          onChange={(event) => setForm((current) => ({ ...current, model: event.target.value }))}
        />
      </Form.Item>
      <Form.Item label={t.providerForm.apiKey}>
        <Input
          aria-label={t.providerForm.apiKey}
          autoComplete="new-password"
          // No password dots or eye: a typed key is meant to be readable before saving,
          // and a stored key is represented by its mask.
          placeholder={
            storedKey
              ? t.providerForm.keyStored
              : t.providerForm.keyRequired
          }
          value={keyValue}
          onFocus={() => {
            if (form.apiKey === undefined) {
              setForm((current) => ({ ...current, apiKey: '' }));
            }
          }}
          onBlur={() => {
            if (!form.apiKey) {
              setForm((current) => ({ ...current, apiKey: undefined }));
            }
          }}
          onChange={(event) =>
            setForm((current) => ({ ...current, apiKey: event.target.value }))
          }
        />
      </Form.Item>
      <div className="admin-provider-row">
        <Form.Item label={t.providerForm.maxTokens}>
          <InputNumber
            aria-label={t.providerForm.maxTokens}
            min={1}
            value={form.maxTokens}
            onChange={(value) =>
              setForm((current) => ({ ...current, maxTokens: Number(value) || 1 }))
            }
          />
        </Form.Item>
        <Form.Item label={t.providerForm.timeout}>
          <InputNumber
            aria-label={t.providerForm.timeout}
            min={1}
            value={form.timeout}
            onChange={(value) =>
              setForm((current) => ({ ...current, timeout: Number(value) || 1 }))
            }
          />
        </Form.Item>
      </div>
      <Form.Item
        label={t.providerForm.aiEnabled}
        extra={t.providerForm.aiEnabledExtra}
      >
        <Switch
          aria-label={t.providerForm.aiEnabled}
          checked={form.enabled}
          onChange={(checked) => setForm((current) => ({ ...current, enabled: checked }))}
        />
      </Form.Item>

      {saveError ? <Alert type="error" showIcon message={saveError} /> : null}
      {testResult ? (
        <Alert
          type={testResult.ok ? 'success' : 'error'}
          showIcon
          message={testResult.ok ? testResult.text : t.providerForm.testFailed(testResult.text)}
        />
      ) : null}

      <div className="admin-provider-actions">
        <Button type="primary" loading={saving} onClick={() => void save()}>
          {t.common.save}
        </Button>
        <Button loading={testing} onClick={() => void testConnection()}>
          {t.logSource.testConnection}
        </Button>
      </div>
      {initial?.updated_at ? (
        <Typography.Text type="secondary" className="admin-provider-updated">
          {t.providerForm.lastSaved(new Date(initial.updated_at).toLocaleString(language))}
        </Typography.Text>
      ) : null}
    </Form>
  );
}
