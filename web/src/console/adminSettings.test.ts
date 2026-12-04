import { test } from 'node:test';
import assert from 'node:assert/strict';
import { normaliseBaseURL, toSavePayload } from './adminSettings.ts';

test('normalises a trailing slash', () => {
  assert.equal(normaliseBaseURL('https://api.example.com/'), 'https://api.example.com');
  assert.equal(normaliseBaseURL('  https://api.example.com//  '), 'https://api.example.com');
});

test('leaves a URL without a trailing slash alone', () => {
  assert.equal(normaliseBaseURL('https://api.example.com/v1'), 'https://api.example.com/v1');
});

test('omits the key when it was not edited', () => {
  const payload = toSavePayload(
    { provider: 'anthropic', baseUrl: 'https://a', model: 'm', maxTokens: 4096, timeout: 120, enabled: true },
    false,
  );
  assert.equal('api_key' in payload, false);
});

test('sends the key when it was edited', () => {
  const payload = toSavePayload(
    { provider: 'anthropic', baseUrl: 'https://a', model: 'm', maxTokens: 4096, timeout: 120, enabled: true, apiKey: 'sk-1' },
    true,
  );
  assert.equal(payload.api_key, 'sk-1');
});

test('always sends enabled explicitly', () => {
  const payload = toSavePayload(
    { provider: 'openai', baseUrl: 'https://a', model: 'm', maxTokens: 1, timeout: 1, enabled: false },
    false,
  );
  assert.equal(payload.enabled, false);
  assert.equal('enabled' in payload, true);
});

test('normalises the base url inside the payload', () => {
  const payload = toSavePayload(
    { provider: 'anthropic', baseUrl: 'https://a/', model: 'm', maxTokens: 1, timeout: 1, enabled: true },
    false,
  );
  assert.equal(payload.base_url, 'https://a');
});

test('uses the wire field names the server expects', () => {
  const payload = toSavePayload(
    { provider: 'anthropic', baseUrl: 'https://a', model: 'm', maxTokens: 4096, timeout: 120, enabled: true },
    false,
  );
  assert.deepEqual(Object.keys(payload).sort(), [
    'base_url',
    'enabled',
    'max_output_tokens',
    'model',
    'provider',
    'timeout_seconds',
  ]);
});
