import { useEffect, useState } from 'react';
import { Alert, Button, Form, Input, InputNumber, Select, Switch, Typography, message } from 'antd';
import { api } from '../api';
import { normaliseBaseURL, toSavePayload, type AdminSettingsForm } from './adminSettings';

export interface AdminSettings {
  provider: 'anthropic' | 'openai';
  base_url: string;
  model: string;
  max_output_tokens: number;
  timeout_seconds: number;
  enabled: boolean;
  has_api_key: boolean;
  configured: boolean;
  updated_at?: string;
}

interface ProviderFormProps {
  initial: AdminSettings | null;
  onSaved: (settings: AdminSettings) => void;
}

/**
 * The AI provider form. The key is write-only: it is never prefilled, and it is omitted
 * from the save payload unless the field was edited, so saving other fields keeps the
 * stored key.
 */
export default function ProviderForm({ initial, onSaved }: ProviderFormProps) {
  const [form, setForm] = useState<AdminSettingsForm>({
    provider: 'anthropic',
    baseUrl: '',
    model: '',
    maxTokens: 4096,
    timeout: 120,
    enabled: true,
  });
  const [keyTouched, setKeyTouched] = useState(false);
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

  const save = async () => {
    setSaveError('');
    setSaving(true);
    try {
      const payload = toSavePayload(form, keyTouched);
      const saved = await api<AdminSettings>('/api/v1/admin/assistant/settings', {
        method: 'PUT',
        body: JSON.stringify(payload),
      });
      // Drop the typed key from component state once it is stored; the field falls back to
      // the "A key is stored" placeholder.
      setForm((current) => ({ ...current, baseUrl: saved.base_url, apiKey: undefined }));
      setKeyTouched(false);
      onSaved(saved);
      message.success('AI provider saved.');
    } catch (err) {
      setSaveError(err instanceof Error ? err.message : 'could not save');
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
          ? { ok: true, text: 'Connection works.' }
          : { ok: false, text: result.error ?? 'the provider rejected the request' },
      );
    } catch (err) {
      setTestResult({ ok: false, text: err instanceof Error ? err.message : 'could not test' });
    } finally {
      setTesting(false);
    }
  };

  const storedKey = Boolean(initial?.has_api_key);

  return (
    <Form layout="vertical" requiredMark={false} className="admin-provider-form">
      <Form.Item label="Provider">
        <Select
          aria-label="Provider"
          value={form.provider}
          onChange={(value) => setForm((current) => ({ ...current, provider: value }))}
          options={[
            { value: 'anthropic', label: 'Anthropic' },
            { value: 'openai', label: 'OpenAI-compatible' },
          ]}
        />
      </Form.Item>
      <Form.Item
        label="Base URL"
        extra={
          form.provider === 'anthropic'
            ? 'For example https://api.anthropic.com'
            : 'For example https://api.openai.com or your own /v1 root'
        }
      >
        <Input
          aria-label="Base URL"
          value={form.baseUrl}
          onChange={(event) =>
            setForm((current) => ({ ...current, baseUrl: event.target.value }))
          }
          onBlur={() => setForm((current) => ({ ...current, baseUrl: normaliseBaseURL(current.baseUrl) }))}
        />
      </Form.Item>
      <Form.Item label="Model">
        <Input
          aria-label="Model"
          value={form.model}
          onChange={(event) => setForm((current) => ({ ...current, model: event.target.value }))}
        />
      </Form.Item>
      <Form.Item label="API key">
        <Input.Password
          aria-label="API key"
          autoComplete="new-password"
          // The key is never rendered again, so the empty field itself must say one is
          // stored. A blank box with the hint elsewhere reads as a lost key.
          placeholder={
            storedKey ? 'A key is stored. Leave blank to keep it.' : 'Required on the first save.'
          }
          value={form.apiKey ?? ''}
          onChange={(event) => {
            setKeyTouched(true);
            setForm((current) => ({ ...current, apiKey: event.target.value }));
          }}
        />
      </Form.Item>
      <div className="admin-provider-row">
        <Form.Item label="Max output tokens">
          <InputNumber
            aria-label="Max output tokens"
            min={1}
            value={form.maxTokens}
            onChange={(value) =>
              setForm((current) => ({ ...current, maxTokens: Number(value) || 1 }))
            }
          />
        </Form.Item>
        <Form.Item label="Request timeout (seconds)">
          <InputNumber
            aria-label="Request timeout (seconds)"
            min={1}
            value={form.timeout}
            onChange={(value) =>
              setForm((current) => ({ ...current, timeout: Number(value) || 1 }))
            }
          />
        </Form.Item>
      </div>
      <Form.Item
        label="AI enabled"
        extra="Turning this off keeps the cluster console working; only chat questions stop."
      >
        <Switch
          aria-label="AI enabled"
          checked={form.enabled}
          onChange={(checked) => setForm((current) => ({ ...current, enabled: checked }))}
        />
      </Form.Item>

      {saveError ? <Alert type="error" showIcon message={saveError} /> : null}
      {testResult ? (
        <Alert
          type={testResult.ok ? 'success' : 'error'}
          showIcon
          message={testResult.ok ? testResult.text : `Test failed: ${testResult.text}`}
        />
      ) : null}

      <div className="admin-provider-actions">
        <Button type="primary" loading={saving} onClick={() => void save()}>
          Save
        </Button>
        <Button loading={testing} onClick={() => void testConnection()}>
          Test connection
        </Button>
      </div>
      {initial?.updated_at ? (
        <Typography.Text type="secondary" className="admin-provider-updated">
          Last saved {new Date(initial.updated_at).toLocaleString()}
        </Typography.Text>
      ) : null}
    </Form>
  );
}
