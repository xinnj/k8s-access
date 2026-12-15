import assert from 'node:assert/strict';
import test from 'node:test';
import { resolveLanguage } from './language.ts';

test('a saved language wins over the browser language', () => {
  assert.equal(resolveLanguage('zh-CN', 'en-US'), 'zh-CN');
  assert.equal(resolveLanguage('en', 'zh-CN'), 'en');
});

test('without a saved language, a Chinese browser gets Simplified Chinese', () => {
  assert.equal(resolveLanguage(null, 'zh-CN'), 'zh-CN');
  assert.equal(resolveLanguage(undefined, 'zh-TW'), 'zh-CN');
  assert.equal(resolveLanguage('', 'zh'), 'zh-CN');
});

test('other browser languages and unknown values fall back to English', () => {
  assert.equal(resolveLanguage(null, 'en-US'), 'en');
  assert.equal(resolveLanguage(null, 'fr-FR'), 'en');
  assert.equal(resolveLanguage(null, undefined), 'en');
  assert.equal(resolveLanguage('fr', 'zh-CN'), 'zh-CN');
});
