// Pure helpers for the AI provider settings form. Kept free of React and browser APIs so
// node:test can import them directly.

export interface AdminSettingsForm {
  provider: 'anthropic' | 'openai';
  baseUrl: string;
  model: string;
  maxTokens: number;
  timeout: number;
  enabled: boolean;
  /** Only read when the caller says the field was edited. */
  apiKey?: string;
}

/** The server trims trailing slashes; the form should show the value it will store. */
export function normaliseBaseURL(value: string): string {
  return value.trim().replace(/\/+$/, '');
}

/**
 * Builds the PUT body. `api_key` is omitted unless the field was edited, so the server keeps
 * the stored key instead of blanking it. `enabled` is always sent: in Go an omitted boolean
 * decodes as false, so leaving it out would silently turn AI off.
 */
export function toSavePayload(
  form: AdminSettingsForm,
  keyTouched: boolean,
): Record<string, unknown> {
  const payload: Record<string, unknown> = {
    provider: form.provider,
    base_url: normaliseBaseURL(form.baseUrl),
    model: form.model.trim(),
    max_output_tokens: form.maxTokens,
    timeout_seconds: form.timeout,
    enabled: form.enabled,
  };
  if (keyTouched) {
    payload.api_key = form.apiKey ?? '';
  }
  return payload;
}
