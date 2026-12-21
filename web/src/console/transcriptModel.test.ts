import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { ConsoleMessage, LogSearchDTO, MCPCallDTO, ToolRunDTO } from '../api';
import type { LiveAsk } from './liveAsk.ts';
import type { LiveMCPCall, LiveWait } from './liveMCP.ts';
import { messageSkill, messageText, transcriptItems, transcriptSearchItems, visibleRuns } from './transcriptModel.ts';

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

/** The rendered items only: empty plumbing messages are dropped, like the Transcript does. */
function renderedSummary(items: ReturnType<typeof transcriptItems>): string[] {
  return items
    .filter((item) => item.kind !== 'message' || messageText(item.message.Content).trim() !== '')
    .map((item) => {
      if (item.kind === 'trace') return `trace:${item.steps.map((step) => step.text).join('|')}`;
      if (item.kind === 'run') return 'run';
      if (item.kind === 'log') return `log:${item.search.id}`;
      if (item.kind === 'skill') return `skill:${item.name}`;
      if (item.kind === 'mcp') return `mcp:${item.call.id}`;
      if (item.kind === 'wait') return `wait:${item.seconds}:${item.status}`;
      if (item.kind === 'ask') return `ask:${item.question}:${item.answer}:${item.status}`;
      return `${item.message.Role}:${messageText(item.message.Content)}`;
    });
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
  const items = renderedSummary(transcriptItems(messages, runs));
  assert.deepEqual(items, ['user:show the logs', 'trace:查找 controller Pod']);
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
  const traces = items.filter((item) => item.kind === 'trace');
  assert.equal(traces.length, 1);
  if (traces[0].kind === 'trace') {
    assert.deepEqual(
      traces[0].steps.map((step) => step.text),
      ['Find the pods', 'Count them'],
    );
  }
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

test('a turn folds its step sentences into one trace', () => {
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
  assert.deepEqual(renderedSummary(items), [
    'user:show the logs',
    'trace:查找 ingress-nginx Pod|找到 3 个 Pod，下面启动日志跟随',
    'run',
  ]);
  const trace = items.find((item) => item.kind === 'trace');
  assert.equal(trace?.kind === 'trace' ? trace.id : '', 'trace-m1');
});

test('two turns keep separate traces', () => {
  const messages: ConsoleMessage[] = [
    { ID: 'u1', Role: 'user', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z', Content: [{ type: 'text', text: 'first' }] },
    { ID: 'm1', Role: 'assistant', Seq: 2, CreatedAt: '2026-12-04T10:00:09Z', Content: [{ Type: 'tool_call', ToolCallID: 'c1' }] },
    { ID: 'm2', Role: 'assistant', Seq: 3, CreatedAt: '2026-12-04T10:00:10Z', Content: [{ Type: 'text', Text: 'one' }] },
    { ID: 'u2', Role: 'user', Seq: 4, CreatedAt: '2026-12-04T10:00:20Z', Content: [{ type: 'text', text: 'second' }] },
    { ID: 'm3', Role: 'assistant', Seq: 5, CreatedAt: '2026-12-04T10:00:29Z', Content: [{ Type: 'tool_call', ToolCallID: 'c2' }] },
    { ID: 'm4', Role: 'assistant', Seq: 6, CreatedAt: '2026-12-04T10:00:30Z', Content: [{ Type: 'text', Text: 'two' }] },
  ];
  const runs = [
    modelRun({ ID: 'r1', ToolCallID: 'c1', Purpose: 'first step', CreatedAt: '2026-12-04T10:00:02Z' }),
    modelRun({ ID: 'r2', ToolCallID: 'c2', Purpose: 'second step', CreatedAt: '2026-12-04T10:00:21Z' }),
  ];
  const traces = transcriptItems(messages, visibleRuns(messages, runs)).filter(
    (item) => item.kind === 'trace',
  );
  assert.deepEqual(
    traces.map((item) => (item.kind === 'trace' ? [item.id, item.steps.map((step) => step.text)] : [])),
    [
      ['trace-u1', ['first step']],
      ['trace-u2', ['second step']],
    ],
  );
});

test('a typed run alone produces no trace', () => {
  const messages = [userTurn({})];
  const typed = toolRun({ ID: 'typed', Initiator: 'user', CreatedAt: '2026-12-04T10:00:02Z' });
  const items = transcriptItems(messages, [typed]);
  assert.equal(items.filter((item) => item.kind === 'trace').length, 0);
  assert.equal(items.filter((item) => item.kind === 'run').length, 1);
});

test('the pending echo starts its own trace', () => {
  const messages = [userTurn({ ID: 'pending-1', CreatedAt: '2026-12-04T10:00:01Z' })];
  const run = modelRun({ ID: 'r1', Purpose: 'Find the pods', CreatedAt: '2026-12-04T10:00:02Z' });
  const items = transcriptItems(messages, visibleRuns(messages, [run]));
  const trace = items.find((item) => item.kind === 'trace');
  assert.equal(trace?.kind === 'trace' ? trace.id : '', 'trace-pending-1');
  assert.deepEqual(renderedSummary(items), ['user:show the logs', 'trace:Find the pods', 'run']);
});

test('the model narration is hidden but the final answer remains', () => {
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
  const run = modelRun({
    ID: 'run1', ToolCallID: 'call_1', Purpose: 'Follow the logs', CreatedAt: '2026-12-04T10:00:03Z',
  });
  const items = transcriptItems(messages, [run]);
  assert.deepEqual(renderedSummary(items), [
    'user:show the logs',
    'trace:Follow the logs',
    'run',
    'assistant:你在运行途中停止了这次跟踪。',
  ]);
  assert.ok(!JSON.stringify(items).includes('明白，我再执行一次持续跟踪。'));
});

test('trace steps are searchable', () => {
  const messages = [userTurn({})];
  const first = modelRun({ ID: 'r1', Purpose: '查找 ingress-nginx Pod', CreatedAt: '2026-12-04T10:00:02Z' });
  const second = modelRun({ ID: 'r2', Purpose: '找到 3 个 Pod', CreatedAt: '2026-12-04T10:00:03Z' });
  const searches = transcriptSearchItems(messages, visibleRuns(messages, [first, second]));
  assert.deepEqual(
    searches.filter((item) => item.id.startsWith('thinking-')),
    [
      { kind: 'message', id: 'thinking-r1', text: '查找 ingress-nginx Pod' },
      { kind: 'message', id: 'thinking-r2', text: '找到 3 个 Pod' },
    ],
  );
});

/** A stored log search row, shaped like the conversation detail response. */
function logSearch(overrides: Partial<LogSearchDTO> = {}): LogSearchDTO {
  return {
    id: 'ls1',
    tool_call_id: 'call_logs',
    query: {},
    summary: 'namespaces=my app=api level=ERROR',
    mode: 'sample',
    status: 'finished',
    total_hits: 1234,
    returned_hits: 20,
    truncated: false,
    output: '2026-12-10T10:32:01Z my api-1 api ERROR payment timeout',
    created_at: '2026-12-04T10:00:02Z',
    finished_at: '2026-12-04T10:00:03Z',
    ...overrides,
  };
}

/** The stored assistant message that announced one tool call per entry, in order. */
function toolCallMessage(
  overrides: Partial<ConsoleMessage>,
  calls: Array<{ id: string; purpose?: string }>,
): ConsoleMessage {
  return {
    ID: 'a1',
    Role: 'assistant',
    Seq: 2,
    CreatedAt: '2026-12-04T10:00:09Z',
    Content: calls.map((call) => ({
      Type: 'tool_call',
      ToolCallID: call.id,
      ToolName: 'run_command',
      Input: call.purpose === undefined ? {} : { purpose: call.purpose },
    })),
    ...overrides,
  };
}

test('a log card follows the tool call that announced it', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    toolCallMessage({}, [
      { id: 'call_cmd', purpose: 'List the pods' },
      { id: 'call_logs', purpose: 'Search the checkout errors' },
    ]),
    {
      ID: 'a2', Role: 'assistant', Seq: 3, CreatedAt: '2026-12-04T10:00:10Z',
      Content: [{ type: 'text', Text: 'Four errors.' }],
    },
  ];
  const run = modelRun({ ID: 'r1', ToolCallID: 'call_cmd', CreatedAt: '2026-12-04T10:00:03Z' });
  // The stored search row is older than both the run and the announcing message, so only
  // the tool call id can place it after the command that preceded it.
  const search = logSearch({ created_at: '2026-12-04T10:00:02Z' });
  const items = transcriptItems(messages, [run], [search]);
  assert.deepEqual(renderedSummary(items), [
    'user:show the logs',
    'run',
    'trace:Search the checkout errors',
    'log:ls1',
    'assistant:Four errors.',
  ]);
});

test('a log card stays visible while a command step is hidden', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    toolCallMessage({}, [
      { id: 'call_discovery', purpose: 'Find the pods' },
      { id: 'call_logs', purpose: 'Search the checkout errors' },
    ]),
    toolCallMessage(
      { ID: 'a2', Seq: 3, CreatedAt: '2026-12-04T10:00:10Z' },
      [{ id: 'call_final', purpose: 'Show the last logs' }],
    ),
  ];
  const discovery = modelRun({
    ID: 'r1', ToolCallID: 'call_discovery', Purpose: 'Find the pods',
    CreatedAt: '2026-12-04T10:00:02Z',
  });
  const final = modelRun({
    ID: 'r2', ToolCallID: 'call_final', Purpose: 'Show the last logs',
    CreatedAt: '2026-12-04T10:00:03Z',
  });
  const visible = visibleRuns(messages, [discovery, final]);
  assert.deepEqual(
    visible.map((run) => [run.ID, run.HideCard === true]),
    [
      ['r1', true],
      ['r2', false],
    ],
  );
  const items = transcriptItems(messages, visible, [logSearch()]);
  // The intermediate command keeps its step sentence but loses its card; the log card
  // is not a command and never disappears with it.
  assert.equal(items.filter((item) => item.kind === 'run').length, 1);
  assert.equal(items.filter((item) => item.kind === 'log').length, 1);
  assert.deepEqual(renderedSummary(items), [
    'user:show the logs',
    'trace:Find the pods|Search the checkout errors|Show the last logs',
    'log:ls1',
    'run',
  ]);
});

test('only the last log card of a turn keeps its card', () => {
  const messages = [
    userTurn({}),
    toolCallMessage({}, [
      { id: 'call_count', purpose: 'Count errors by time' },
      { id: 'call_apps', purpose: 'Count errors by app' },
      { id: 'call_sample', purpose: 'Sample the error lines' },
    ]),
  ];
  const searches = [
    logSearch({ id: 'ls-count', tool_call_id: 'call_count', created_at: '2026-12-04T10:00:02Z' }),
    logSearch({ id: 'ls-apps', tool_call_id: 'call_apps', created_at: '2026-12-04T10:00:03Z' }),
    logSearch({
      id: 'ls-sample', tool_call_id: 'call_sample', created_at: '2026-12-04T10:00:04Z',
    }),
  ];
  const items = transcriptItems(messages, [], searches);
  // The earlier searches stay as step sentences in one trace; only the search that ends
  // the turn keeps a card, like the final display command.
  assert.deepEqual(renderedSummary(items), [
    'user:show the logs',
    'trace:Count errors by time|Count errors by app|Sample the error lines',
    'log:ls-sample',
  ]);
  // A hidden card's output must not produce a search hit with no visible card.
  assert.deepEqual(
    transcriptSearchItems(messages, [], searches)
      .filter((item) => item.kind === 'output')
      .map((item) => item.id),
    ['ls-sample'],
  );
});

test('each user turn keeps its own last log card', () => {
  const messages = [
    userTurn({ ID: 'u1', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z' }),
    userTurn({ ID: 'u2', Seq: 2, CreatedAt: '2026-12-04T10:00:05Z' }),
  ];
  const searches = [
    logSearch({ id: 'ls-1a', tool_call_id: 'call_1a', created_at: '2026-12-04T10:00:02Z' }),
    logSearch({ id: 'ls-1b', tool_call_id: 'call_1b', created_at: '2026-12-04T10:00:03Z' }),
    logSearch({ id: 'ls-2a', tool_call_id: 'call_2a', created_at: '2026-12-04T10:00:06Z' }),
  ];
  assert.deepEqual(renderedSummary(transcriptItems(messages, [], searches)), [
    'user:show the logs',
    'log:ls-1b',
    'user:show the logs',
    'log:ls-2a',
  ]);
});

test('a live log card replaces an earlier stored card in the same turn', () => {
  const messages = [userTurn({})];
  const stored = logSearch({
    id: 'ls-stored', tool_call_id: 'call_stored', created_at: '2026-12-04T10:00:02Z',
  });
  const live = logSearch({
    id: 'ls-live', tool_call_id: 'call_live', Purpose: 'Live sample',
    created_at: '2026-12-04T10:00:05Z',
  });
  assert.deepEqual(renderedSummary(transcriptItems(messages, [], [stored, live])), [
    'user:show the logs',
    'trace:Live sample',
    'log:ls-live',
  ]);
});

test('log search text includes the summary and output', () => {
  const messages = [
    userTurn({}),
    toolCallMessage({}, [{ id: 'call_logs', purpose: 'Search the checkout errors' }]),
  ];
  const searches = transcriptSearchItems(messages, [], [
    logSearch({ output: 'api-1 ERROR payment timeout' }),
  ]);
  assert.deepEqual(searches, [
    { kind: 'message', id: 'u1', text: 'show the logs' },
    { kind: 'message', id: 'thinking-ls1', text: 'Search the checkout errors' },
    {
      kind: 'output',
      id: 'ls1',
      text: 'namespaces=my app=api level=ERROR\napi-1 ERROR payment timeout',
    },
  ]);
});

test('an interrupted log search keeps its status', () => {
  const messages = [
    userTurn({}),
    toolCallMessage({}, [{ id: 'call_logs', purpose: 'Search the checkout errors' }]),
  ];
  const search = logSearch({
    status: 'interrupted', total_hits: null, output: '', finished_at: null,
  });
  const items = transcriptItems(messages, [], [search]);
  const log = items.find((item) => item.kind === 'log');
  assert.ok(log?.kind === 'log');
  assert.equal(log?.kind === 'log' ? log.search.status : '', 'interrupted');
});

test('the log step sentence comes from the announcing tool call purpose', () => {
  const messages = [
    userTurn({}),
    toolCallMessage({}, [{ id: 'call_logs', purpose: 'Search payment errors' }]),
  ];
  const items = transcriptItems(messages, [], [logSearch()]);
  const trace = items.find((item) => item.kind === 'trace');
  assert.deepEqual(trace?.kind === 'trace' ? trace.steps : [], [
    { id: 'thinking-ls1', text: 'Search payment errors' },
  ]);
});

test('a live log purpose takes precedence over the stored tool-call input', () => {
  // While the stream is open the card carries the started event's purpose; the row and
  // its announcing message may both already be in state from a mid-stream reload.
  const messages = [
    userTurn({}),
    toolCallMessage({}, [{ id: 'call_logs', purpose: 'Stored purpose' }]),
  ];
  const items = transcriptItems(messages, [], [
    logSearch({ Purpose: 'Live purpose sentence' }),
  ]);
  const trace = items.find((item) => item.kind === 'trace');
  assert.deepEqual(trace?.kind === 'trace' ? trace.steps : [], [
    { id: 'thinking-ls1', text: 'Live purpose sentence' },
  ]);

  // Without a live purpose (a reloaded row), the announcing tool call supplies it.
  const reloaded = transcriptItems(messages, [], [logSearch()]);
  const reloadedTrace = reloaded.find((item) => item.kind === 'trace');
  assert.deepEqual(reloadedTrace?.kind === 'trace' ? reloadedTrace.steps : [], [
    { id: 'thinking-ls1', text: 'Stored purpose' },
  ]);
});

test('a log with no announcing message interleaves by time', () => {
  const messages = [
    userTurn({ ID: 'u1', Seq: 1, CreatedAt: '2026-12-04T10:00:01Z' }),
    userTurn({ ID: 'u2', Seq: 2, CreatedAt: '2026-12-04T10:00:05Z' }),
  ];
  const early = logSearch({
    id: 'ls-early', tool_call_id: 'call_missing', created_at: '2026-12-04T10:00:02Z',
  });
  const late = logSearch({
    id: 'ls-late', tool_call_id: '', created_at: '2026-12-04T10:00:06Z',
  });
  const typed = toolRun({ ID: 'typed', CreatedAt: '2026-12-04T10:00:03Z' });
  const items = transcriptItems(messages, [typed], [early, late]);
  assert.deepEqual(renderedSummary(items), [
    'user:show the logs',
    'log:ls-early',
    'run',
    'user:show the logs',
    'log:ls-late',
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

function skillCallMessage(): ConsoleMessage {
  return {
    ID: 'skill-call',
    Role: 'assistant',
    Seq: 2,
    CreatedAt: '2026-12-19T10:00:02Z',
    Content: [
      {
        Type: 'tool_call',
        ToolCallID: 'tc1',
        ToolName: 'load_skill',
        Input: { name: 'checkout', file: '' },
      },
    ],
  };
}

function skillResultMessage(isError: boolean): ConsoleMessage {
  return {
    ID: 'skill-result',
    Role: 'user',
    Seq: 3,
    CreatedAt: '2026-12-19T10:00:03Z',
    Content: [{ Type: 'tool_result', ToolCallID: 'tc1', Text: 'body', IsError: isError }],
  };
}

test('messageSkill reads the stored skill field', () => {
  assert.equal(
    messageSkill([{ type: 'text', text: 'hi', skill: 'checkout' }]),
    'checkout',
  );
  assert.equal(messageSkill([{ type: 'text', text: 'hi' }]), '');
  assert.equal(messageSkill('plain'), '');
});

test('a successful load_skill call renders a skill item where it was announced', () => {
  const items = transcriptItems(
    [userMessage(), skillCallMessage(), skillResultMessage(false)],
    [],
    [],
  );
  const skills = items.filter((item) => item.kind === 'skill');
  assert.equal(skills.length, 1);
  assert.deepEqual(items.find((item) => item.kind === 'skill'), {
    kind: 'skill',
    id: 'skill-tc1',
    name: 'checkout',
    file: '',
  });
});

test('a supporting file path is shown and failed or missing results render nothing', () => {
  const withFile = transcriptItems(
    [
      userMessage(),
      {
        ...skillCallMessage(),
        Content: [
          {
            Type: 'tool_call',
            ToolCallID: 'tc1',
            ToolName: 'load_skill',
            Input: { name: 'checkout', file: 'references/runbook.md' },
          },
        ],
      },
      skillResultMessage(false),
    ],
    [],
    [],
  );
  const item = withFile.find((entry) => entry.kind === 'skill');
  assert.equal(item && item.kind === 'skill' ? item.file : '', 'references/runbook.md');

  const failed = transcriptItems(
    [userMessage(), skillCallMessage(), skillResultMessage(true)],
    [],
    [],
  );
  assert.equal(failed.filter((entry) => entry.kind === 'skill').length, 0);

  const missing = transcriptItems([userMessage(), skillCallMessage()], [], []);
  assert.equal(missing.filter((entry) => entry.kind === 'skill').length, 0);
});

test('a live skill load is not duplicated once its stored call is in the transcript', () => {
  const items = transcriptItems(
    [userMessage(), skillCallMessage(), skillResultMessage(false)],
    [],
    [],
    [{ toolCallID: 'tc1', name: 'checkout', file: '' }],
  );
  assert.deepEqual(
    items.filter((item) => item.kind === 'skill').map((item) => item.id),
    ['skill-tc1'],
  );
});

test('live skill loads append as items and search ignores skill items', () => {
  const items = transcriptItems([userMessage()], [], [], [
    { toolCallID: 'live-1', name: 'checkout', file: '' },
  ]);
  assert.deepEqual(items[items.length - 1], {
    kind: 'skill',
    id: 'live-skill-live-1',
    name: 'checkout',
    file: '',
  });
  const searched = transcriptSearchItems(
    [userMessage(), skillCallMessage(), skillResultMessage(false)],
    [],
    [],
  );
  assert.equal(searched.some((entry) => entry.id.startsWith('skill-')), false);
});

/** A stored MCP call row, shaped like the conversation detail response. */
function mcpCall(overrides: Partial<MCPCallDTO> = {}): MCPCallDTO {
  return {
    id: 'mcp1',
    tool_call_id: 'call_mcp',
    server: 'support',
    tool: 'ask_agent',
    arguments: { question: 'Are the pods healthy?' },
    auto_run: false,
    status: 'finished',
    is_error: false,
    output: 'healthy',
    output_bytes: 7,
    reason: '',
    created_at: '2026-12-20T10:00:02Z',
    started_at: '2026-12-20T10:00:03Z',
    finished_at: '2026-12-20T10:00:04Z',
    ...overrides,
  };
}

function liveCall(overrides: Partial<LiveMCPCall> = {}): LiveMCPCall {
  return {
    id: 'mcp-live',
    toolCallID: 'call_live',
    server: 'monitoring',
    tool: 'get_alerts',
    arguments: '{"service":"api"}',
    status: 'running',
    isError: false,
    output: '',
    reason: '',
    ...overrides,
  };
}

function liveWait(overrides: Partial<LiveWait> = {}): LiveWait {
  return { toolCallID: 'call-wait', seconds: 4, status: 'finished', ...overrides };
}

test('a stored MCP call renders as a card after its tool call message', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    {
      ID: 'a1',
      Role: 'assistant',
      Seq: 2,
      CreatedAt: '2026-12-04T10:00:09Z',
      Content: [
        { Type: 'tool_call', ToolCallID: 'call_cmd', ToolName: 'run_command', Input: {} },
        { Type: 'tool_call', ToolCallID: 'call_mcp', ToolName: 'mcp_support_ask_agent', Input: {} },
      ],
    },
  ];
  const run = modelRun({ ID: 'r1', ToolCallID: 'call_cmd', CreatedAt: '2026-12-04T10:00:03Z' });
  const call = mcpCall({ arguments: { question: 'status?', nested: { a: 1 } } });
  const items = transcriptItems(messages, [run], [], [], [call]);
  assert.deepEqual(renderedSummary(items), ['user:show the logs', 'run', 'mcp:mcp1']);
  const mcp = items.find((item) => item.kind === 'mcp');
  assert.ok(mcp?.kind === 'mcp');
  assert.deepEqual(mcp.kind === 'mcp' ? mcp.call : null, {
    id: 'mcp1',
    toolCallID: 'call_mcp',
    server: 'support',
    tool: 'ask_agent',
    arguments: JSON.stringify({ question: 'status?', nested: { a: 1 } }, null, 2),
    status: 'finished',
    isError: false,
    output: 'healthy',
    reason: '',
  });
});

test('string MCP arguments are kept verbatim and live MCP calls append', () => {
  const stored = mcpCall({ arguments: '{"question":"raw"}', tool_call_id: '' });
  const items = transcriptItems(
    [userMessage()],
    [],
    [],
    [],
    [stored],
    [liveCall()],
  );
  const cards = items.filter((item) => item.kind === 'mcp');
  assert.equal(cards.length, 2);
  assert.equal(cards[0].kind === 'mcp' ? cards[0].call.arguments : '', '{"question":"raw"}');
  assert.deepEqual(cards[1], {
    kind: 'mcp',
    id: 'mcp-live',
    call: {
      id: 'mcp-live',
      toolCallID: 'call_live',
      server: 'monitoring',
      tool: 'get_alerts',
      arguments: '{"service":"api"}',
      status: 'running',
      isError: false,
      output: '',
      reason: '',
    },
  });
});

test('a live MCP card with the same id as a stored call is not duplicated', () => {
  const stored = mcpCall();
  const items = transcriptItems(
    [userMessage()],
    [],
    [],
    [],
    [stored],
    [liveCall({ id: 'mcp1', output: 'live output' })],
  );
  const cards = items.filter((item) => item.kind === 'mcp');
  assert.equal(cards.length, 1);
  assert.equal(cards[0].kind === 'mcp' ? cards[0].call.output : '', 'healthy');
});

function waitCallMessage(
  id: string,
  callId: string,
  seq: number,
  createdAt: string,
): ConsoleMessage {
  return {
    ID: id,
    Role: 'assistant',
    Seq: seq,
    CreatedAt: createdAt,
    Content: [{ Type: 'tool_call', ToolCallID: callId, ToolName: 'wait', Input: { seconds: 10 } }],
  };
}

function waitResultMessage(
  id: string,
  callId: string,
  seq: number,
  createdAt: string,
  text: string,
  isError = false,
): ConsoleMessage {
  return {
    ID: id,
    Role: 'user',
    Seq: seq,
    CreatedAt: createdAt,
    Content: [{ Type: 'tool_result', ToolCallID: callId, Text: text, IsError: isError }],
  };
}

test('a stored wait call and its result become a wait line in tool-call order', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    waitCallMessage('a1', 'call-wait-1', 2, '2026-12-20T10:00:09Z'),
    waitCallMessage('a2', 'call-wait-2', 3, '2026-12-20T10:00:10Z'),
    waitResultMessage('r1', 'call-wait-1', 4, '2026-12-20T10:00:11Z', 'waited 10 seconds'),
    waitResultMessage('r2', 'call-wait-2', 5, '2026-12-20T10:00:12Z', 'wait interrupted', true),
  ];
  const waits = transcriptItems(messages, []).filter((item) => item.kind === 'wait');
  assert.deepEqual(waits, [
    { kind: 'wait', id: 'wait-call-wait-1', seconds: 10, status: 'finished' },
    { kind: 'wait', id: 'wait-call-wait-2', seconds: 0, status: 'interrupted' },
  ]);
});

test('a stored wait error result becomes an interrupted wait line', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    waitCallMessage('a1', 'call-wait-err', 2, '2026-12-20T10:00:09Z'),
    waitResultMessage(
      'r1',
      'call-wait-err',
      3,
      '2026-12-20T10:00:10Z',
      'wait limit reached for this run (10 waits)',
      true,
    ),
  ];
  const waits = transcriptItems(messages, []).filter((item) => item.kind === 'wait');
  assert.deepEqual(waits, [
    { kind: 'wait', id: 'wait-call-wait-err', seconds: 0, status: 'interrupted' },
  ]);
});

test('a live wait is not duplicated once its stored call is in the transcript', () => {
  const messages = [
    waitCallMessage('a1', 'call-wait', 2, '2026-12-20T10:00:09Z'),
    waitResultMessage('r1', 'call-wait', 3, '2026-12-20T10:00:10Z', 'waited 4 seconds'),
  ];
  const waits = transcriptItems(messages, [], [], [], [], [], [
    liveWait({ toolCallID: 'call-wait' }),
  ]).filter((item) => item.kind === 'wait');
  assert.deepEqual(waits, [
    { kind: 'wait', id: 'wait-call-wait', seconds: 4, status: 'finished' },
  ]);
});

test('live waits append as wait lines', () => {
  const items = transcriptItems(
    [userMessage()],
    [],
    [],
    [],
    [],
    [],
    [liveWait(), liveWait({ toolCallID: 'call-wait-2', seconds: 0, status: 'interrupted' })],
  );
  assert.deepEqual(
    items.filter((item) => item.kind === 'wait'),
    [
      { kind: 'wait', id: 'live-wait-call-wait', seconds: 4, status: 'finished' },
      { kind: 'wait', id: 'live-wait-call-wait-2', seconds: 0, status: 'interrupted' },
    ],
  );
});

test('transcript search includes MCP text and skips wait lines', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    {
      ID: 'a1',
      Role: 'assistant',
      Seq: 2,
      CreatedAt: '2026-12-20T10:00:09Z',
      Content: [
        { Type: 'tool_call', ToolCallID: 'call_mcp', ToolName: 'mcp_support_ask_agent', Input: {} },
        { Type: 'tool_call', ToolCallID: 'call-wait', ToolName: 'wait', Input: { seconds: 10 } },
      ],
    },
    {
      ID: 'r1',
      Role: 'user',
      Seq: 3,
      CreatedAt: '2026-12-20T10:00:10Z',
      Content: [
        { Type: 'tool_result', ToolCallID: 'call_mcp', Text: 'healthy' },
        { Type: 'tool_result', ToolCallID: 'call-wait', Text: 'waited 10 seconds' },
      ],
    },
  ];
  const searches = transcriptSearchItems(messages, [], [], [], [mcpCall()]);
  const outputs = searches.filter((item) => item.kind === 'output');
  assert.deepEqual(outputs, [
    {
      kind: 'output',
      id: 'mcp1',
      text: [
        'support',
        'ask_agent',
        JSON.stringify({ question: 'Are the pods healthy?' }, null, 2),
        'healthy',
      ].join('\n'),
    },
  ]);
  assert.equal(
    searches.some((item) => item.id.startsWith('wait-') || item.text.includes('waited 10')),
    false,
  );
});


function askCallMessage(
  id: string,
  callId: string,
  seq: number,
  createdAt: string,
  input: Record<string, unknown>,
): ConsoleMessage {
  return {
    ID: id,
    Role: 'assistant',
    Seq: seq,
    CreatedAt: createdAt,
    Content: [{ Type: 'tool_call', ToolCallID: callId, ToolName: 'ask_user', Input: input }],
  };
}

function askResultMessage(
  id: string,
  callId: string,
  seq: number,
  createdAt: string,
  text: string,
  isError = false,
): ConsoleMessage {
  return {
    ID: id,
    Role: 'user',
    Seq: seq,
    CreatedAt: createdAt,
    Content: [{ Type: 'tool_result', ToolCallID: callId, Text: text, IsError: isError }],
  };
}

function liveAsk(overrides: Partial<LiveAsk> = {}): LiveAsk {
  return {
    toolCallID: 'ask-1',
    question: 'Which pod should I delete?',
    options: ['web-0', 'web-1'],
    answer: '',
    status: 'pending',
    ...overrides,
  };
}

test('a stored ask_user call and its answer become an ask item', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    askCallMessage('a1', 'call-ask-1', 2, '2026-12-22T10:00:09Z', {
      question: 'Which pod should I delete?',
      options: ['web-0', 'web-1'],
    }),
    askResultMessage('r1', 'call-ask-1', 3, '2026-12-22T10:00:10Z', 'user answered: web-0'),
  ];
  const asks = transcriptItems(messages, []).filter((item) => item.kind === 'ask');
  assert.deepEqual(asks, [
    {
      kind: 'ask',
      id: 'ask-call-ask-1',
      question: 'Which pod should I delete?',
      options: ['web-0', 'web-1'],
      answer: 'web-0',
      status: 'answered',
    },
  ]);
});

test('a stored ask_user error result becomes interrupted', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    askCallMessage('a1', 'call-ask-2', 2, '2026-12-22T10:00:09Z', { question: 'Which pod?' }),
    askResultMessage('r1', 'call-ask-2', 3, '2026-12-22T10:00:10Z', 'the user did not answer', true),
  ];
  const asks = transcriptItems(messages, []).filter((item) => item.kind === 'ask');
  assert.deepEqual(asks, [
    {
      kind: 'ask',
      id: 'ask-call-ask-2',
      question: 'Which pod?',
      options: [],
      answer: '',
      status: 'interrupted',
    },
  ]);
});

test('an ask_user call with no result yet has no stored ask item', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    askCallMessage('a1', 'call-ask-3', 2, '2026-12-22T10:00:09Z', { question: 'Which pod?' }),
  ];
  assert.equal(transcriptItems(messages, []).filter((item) => item.kind === 'ask').length, 0);
});

test('live asks append as ask items and are not duplicated by stored calls', () => {
  const items = transcriptItems([userMessage()], [], [], [], [], [], [], [liveAsk()]);
  assert.deepEqual(
    items.filter((item) => item.kind === 'ask'),
    [
      {
        kind: 'ask',
        id: 'live-ask-ask-1',
        question: 'Which pod should I delete?',
        options: ['web-0', 'web-1'],
        answer: '',
        status: 'pending',
      },
    ],
  );
  const stored: ConsoleMessage[] = [
    askCallMessage('a1', 'ask-1', 2, '2026-12-22T10:00:09Z', { question: 'Which pod should I delete?' }),
    askResultMessage('r1', 'ask-1', 3, '2026-12-22T10:00:10Z', 'user answered: web-0'),
  ];
  const deduped = transcriptItems(stored, [], [], [], [], [], [], [
    liveAsk({ answer: 'web-0', status: 'answered' }),
  ]);
  assert.deepEqual(
    deduped.filter((item) => item.kind === 'ask'),
    [
      {
        kind: 'ask',
        id: 'ask-ask-1',
        question: 'Which pod should I delete?',
        options: [],
        answer: 'web-0',
        status: 'answered',
      },
    ],
  );
});

test('transcript search includes the ask question, options and answer', () => {
  const messages: ConsoleMessage[] = [
    userTurn({}),
    askCallMessage('a1', 'call-ask-4', 2, '2026-12-22T10:00:09Z', {
      question: 'Which pod should I delete?',
      options: ['web-0', 'web-1'],
    }),
    askResultMessage('r1', 'call-ask-4', 3, '2026-12-22T10:00:10Z', 'user answered: web-0'),
  ];
  const searches = transcriptSearchItems(messages, []);
  assert.deepEqual(
    searches.filter((item) => item.kind === 'output' && item.id === 'ask-call-ask-4'),
    [
      {
        kind: 'output',
        id: 'ask-call-ask-4',
        text: 'Which pod should I delete?\nweb-0\nweb-1\nweb-0',
      },
    ],
  );
});
