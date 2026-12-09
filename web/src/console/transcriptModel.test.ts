import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { ConsoleMessage, ToolRunDTO } from '../api';
import { messageText, transcriptItems, visibleRuns } from './transcriptModel.ts';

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

function userTurn(overrides: Partial<ConsoleMessage>): ConsoleMessage {
  return {
    ID: 'u1',
    Role: 'user',
    Seq: 1,
    CreatedAt: '2026-12-04T10:00:01Z',
    Content: [{ type: 'text', text: 'show the logs' }],
    ...overrides,
  };
}

function modelRun(overrides: Partial<ToolRunDTO>): ToolRunDTO {
  return toolRun({ Initiator: 'assistant', ...overrides });
}

test('only the final model command in a user turn keeps its card', () => {
  const messages = [userTurn({})];
  const discovery = modelRun({ ID: 'r1', CreatedAt: '2026-12-04T10:00:02Z' });
  const logs = modelRun({ ID: 'r2', CreatedAt: '2026-12-04T10:00:03Z' });
  assert.deepEqual(
    visibleRuns(messages, [discovery, logs]).map((run) => [run.ID, run.HideCard === true]),
    [
      ['r1', true],
      ['r2', false],
    ],
  );
});

test('each user turn keeps its own final command', () => {
  const messages = [
    userTurn({ ID: 'u1', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z' }),
    userTurn({ ID: 'u2', Seq: 3, CreatedAt: '2026-12-04T10:00:04Z' }),
  ];
  const runs = [
    modelRun({ ID: 'r1', CreatedAt: '2026-12-04T10:00:02Z' }),
    modelRun({ ID: 'r2', CreatedAt: '2026-12-04T10:00:03Z' }),
    modelRun({ ID: 'r3', CreatedAt: '2026-12-04T10:00:05Z' }),
    modelRun({ ID: 'r4', CreatedAt: '2026-12-04T10:00:06Z' }),
  ];
  assert.deepEqual(
    visibleRuns(messages, runs).map((run) => [run.ID, run.HideCard === true]),
    [
      ['r1', true],
      ['r2', false],
      ['r3', true],
      ['r4', false],
    ],
  );
});

test('a typed command always keeps its card', () => {
  const messages = [userTurn({})];
  const typed = toolRun({ ID: 'typed', CreatedAt: '2026-12-04T10:00:02Z' });
  const model = modelRun({ ID: 'model', CreatedAt: '2026-12-04T10:00:03Z' });
  assert.deepEqual(
    visibleRuns(messages, [typed, model]).map((run) => [run.ID, run.HideCard === true]),
    [
      ['typed', false],
      ['model', false],
    ],
  );
});

test('a live intermediate step keeps its sentence but no card', () => {
  // The console marks the live DTO itself: an analysis run is a step, not the result.
  // visibleRuns must not clear that flag even though the live run is the turn's latest.
  const messages = [userTurn({})];
  const live = modelRun({
    ID: 'live',
    Mode: 'analysis',
    Purpose: '查找 controller Pod',
    HideCard: true,
    CreatedAt: '2026-12-04T10:00:02Z',
  });
  const runs = visibleRuns(messages, [live]);
  assert.equal(runs[0].HideCard, true);
  const items = transcriptItems(messages, runs).map((item) =>
    item.kind === 'thinking' ? `step:${item.text}` : item.kind === 'run' ? 'run' : 'msg',
  );
  assert.deepEqual(items, ['msg', 'step:查找 controller Pod']);
});

test('an analysis-only turn keeps no card', () => {
  // Analysis output went to the model, not to the user. The turn's result is the text
  // answer; its commands stay as step sentences.
  const messages = [userTurn({})];
  const discovery = modelRun({
    ID: 'r1', Mode: 'analysis', Purpose: 'Find the pods', CreatedAt: '2026-12-04T10:00:02Z',
  });
  const read = modelRun({
    ID: 'r2', Mode: 'analysis', Purpose: 'Count them', CreatedAt: '2026-12-04T10:00:03Z',
  });
  const visible = visibleRuns(messages, [discovery, read]);
  assert.deepEqual(
    visible.map((run) => [run.ID, run.HideCard === true]),
    [
      ['r1', true],
      ['r2', true],
    ],
  );
  const items = transcriptItems(messages, visible);
  assert.equal(items.filter((item) => item.kind === 'run').length, 0);
  assert.equal(items.filter((item) => item.kind === 'thinking').length, 2);
});

test('a turn still keeps a card when its last command is display', () => {
  const messages = [userTurn({})];
  const discovery = modelRun({
    ID: 'r1', Mode: 'analysis', Purpose: 'Find the pods', CreatedAt: '2026-12-04T10:00:02Z',
  });
  const logs = modelRun({
    ID: 'r2', Mode: 'display', Purpose: 'Follow the logs', CreatedAt: '2026-12-04T10:00:03Z',
  });
  const visible = visibleRuns(messages, [discovery, logs]);
  assert.deepEqual(
    visible.map((run) => [run.ID, run.HideCard === true]),
    [
      ['r1', true],
      ['r2', false],
    ],
  );
});

test('the live model command hides the stored intermediate', () => {
  const messages = [userTurn({})];
  const stored = modelRun({ ID: 'discovery', CreatedAt: '2026-12-04T10:00:02Z' });
  const live = modelRun({ ID: 'live', CreatedAt: '2026-12-04T10:00:03Z' });
  assert.deepEqual(
    visibleRuns(messages, [stored, live]).map((run) => [run.ID, run.HideCard === true]),
    [
      ['discovery', true],
      ['live', false],
    ],
  );
});

test('the optimistic echo does not start a new turn', () => {
  const messages = [
    userTurn({ ID: 'u1', CreatedAt: '2026-12-04T10:00:01Z' }),
    userTurn({ ID: 'pending-1', Seq: 99, CreatedAt: '2026-12-04T10:00:04Z' }),
  ];
  const runs = [
    modelRun({ ID: 'r1', CreatedAt: '2026-12-04T10:00:02Z' }),
    modelRun({ ID: 'r2', CreatedAt: '2026-12-04T10:00:03Z' }),
  ];
  assert.deepEqual(
    visibleRuns(messages, runs).map((run) => [run.ID, run.HideCard === true]),
    [
      ['r1', true],
      ['r2', false],
    ],
  );
});

test('a purpose sentence is a step, and an intermediate step has no card', () => {
  const messages: ConsoleMessage[] = [
    {
      ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', text: 'show the logs' }],
    },
    {
      ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:09Z',
      Content: [{ Type: 'tool_call', ToolCallID: 'c1' }],
    },
    {
      ID: 'm3', Role: 'assistant', Seq: 3, CreatedAt: '2026-12-04T10:00:10Z',
      Content: [{ Type: 'tool_call', ToolCallID: 'c2' }],
    },
  ];
  const discovery = modelRun({
    ID: 'r1',
    ToolCallID: 'c1',
    Purpose: '查找 ingress-nginx Pod',
    CreatedAt: '2026-12-04T10:00:02Z',
  });
  const logs = modelRun({
    ID: 'r2',
    ToolCallID: 'c2',
    Purpose: '找到 3 个 Pod，下面启动日志跟随',
    CreatedAt: '2026-12-04T10:00:03Z',
  });
  const items = transcriptItems(messages, visibleRuns(messages, [discovery, logs]));
  const summary = items.map((item) =>
    item.kind === 'thinking'
      ? `step:${item.text}`
      : item.kind === 'run'
        ? 'run'
        : 'msg',
  );
  assert.deepEqual(summary, [
    'msg',
    'msg',
    'step:查找 ingress-nginx Pod',
    'msg',
    'step:找到 3 个 Pod，下面启动日志跟随',
    'run',
  ]);
});

test('a card follows the narration that announced it', () => {
  // The assistant message is saved after the whole turn, so its CreatedAt is later than
  // the run's. Matching the tool call id keeps the narration before its card anyway.
  const messages: ConsoleMessage[] = [
    {
      ID: 'm1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z',
      Content: [{ type: 'text', text: 'show the logs' }],
    },
    {
      ID: 'm2', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:09Z',
      Content: [
        { type: 'text', text: '明白，我再执行一次持续跟踪。' },
        { type: 'tool_call', ToolCallID: 'call_1', ToolName: 'run_command' },
      ],
    },
    {
      ID: 'm3', Role: 'user', Seq: 3, CreatedAt: '2026-12-04T10:00:09Z',
      Content: [{ type: 'tool_result', ToolCallID: 'call_1', Text: 'the user stopped this run' }],
    },
    {
      ID: 'm4', Role: 'assistant', Seq: 4, CreatedAt: '2026-12-04T10:00:10Z',
      Content: [{ type: 'text', text: '你在运行途中停止了这次跟踪。' }],
    },
  ];
  const run = toolRun({
    ID: 'run1',
    ToolCallID: 'call_1',
    CreatedAt: '2026-12-04T10:00:03Z',
  });
  const items = transcriptItems(messages, [run]);
  const summary = items.map((item) =>
    item.kind === 'run'
      ? 'run'
      : item.kind === 'thinking'
        ? `step:${item.text}`
        : `${item.message.Role}:${messageText(item.message.Content)}`,
  );
  assert.deepEqual(summary, [
    'user:show the logs',
    'assistant:明白，我再执行一次持续跟踪。',
    'run',
    'user:',
    'assistant:你在运行途中停止了这次跟踪。',
  ]);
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
