import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { ConsoleMessage, ToolRunDTO } from '../api';
import { messageText, transcriptItems } from './transcriptModel.ts';

function toolRun(overrides: Partial<ToolRunDTO> = {}): ToolRunDTO {
  return {
    ID: 'run1',
    Command: 'kubectl get pods',
    Classification: 'read_only',
    Mode: 'display',
    Initiator: 'user',
    Status: 'finished',
    Sensitive: false,
    ExitCode: 0,
    Output: 'NAME READY',
    OutputBytes: 10,
    OutputLines: 1,
    CreatedAt: '2026-12-04T10:00:00Z',
    ...overrides,
  };
}

function userMessage(): ConsoleMessage {
  return {
    ID: 'm1',
    Role: 'user',
    Seq: 1,
    CreatedAt: '2026-12-04T10:00:01Z',
    Content: [{ type: 'text', text: 'show pods' }],
  };
}

test('a canceled run adds no card to the transcript', () => {
  const items = transcriptItems([userMessage()], [toolRun({ Status: 'denied', Output: '' })]);
  assert.equal(items.filter((item) => item.kind === 'run').length, 0);
});

test('a finished run keeps its card', () => {
  const items = transcriptItems([userMessage()], [toolRun()]);
  assert.equal(items.filter((item) => item.kind === 'run').length, 1);
});

test('messageText prefers display_text over the full prompt', () => {
  const content = [
    {
      type: 'text',
      text: 'I ran this command in the cluster console.\n\nMy question: why?',
      display_text: 'why?',
    },
  ];
  assert.equal(messageText(content), 'why?');
});

test('messageText falls back to lowercase and uppercase text', () => {
  assert.equal(messageText([{ type: 'text', text: 'hello' }]), 'hello');
  assert.equal(messageText([{ type: 'text', Text: 'hello' }]), 'hello');
});
