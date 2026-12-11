import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { LogSearchDTO } from '../api';
import type { ConsoleEvent } from './sse';
import {
  applyLogSearchEvent,
  liveLogSearchDTO,
  mergeLiveLogSearch,
  type LiveLogSearch,
} from './liveLogSearch.ts';

/** The reducer only reads the fields a test names; the rest of the event is irrelevant. */
function event(fields: Partial<ConsoleEvent>): ConsoleEvent {
  return { type: '', ...fields };
}

function started(overrides: Partial<ConsoleEvent> = {}): ConsoleEvent {
  return event({
    type: 'log_search_started',
    tool_call_id: 'call1',
    log_search_id: 'search1',
    purpose: 'Search the checkout errors',
    summary: 'checkout errors in the last hour',
    ...overrides,
  });
}

function finished(overrides: Partial<ConsoleEvent> = {}): ConsoleEvent {
  return event({
    type: 'log_search_finished',
    tool_call_id: 'call1',
    log_search_id: 'search1',
    status: 'finished',
    ...overrides,
  });
}

function liveState(overrides: Partial<LiveLogSearch> = {}): LiveLogSearch {
  return {
    id: 'search1',
    toolCallID: 'call1',
    purpose: 'Search the checkout errors',
    summary: 'checkout errors in the last hour',
    status: 'running',
    totalHits: 0,
    truncated: false,
    output: '',
    ...overrides,
  };
}

function storedSearch(id: string, toolCallID: string): LogSearchDTO {
  return {
    id,
    tool_call_id: toolCallID,
    query: { namespace: 'checkout' },
    summary: 'stored summary',
    mode: 'sample',
    status: 'finished',
    total_hits: 3,
    returned_hits: 3,
    truncated: false,
    output: 'stored output',
    created_at: '2026-12-11T10:00:00Z',
    finished_at: '2026-12-11T10:00:05Z',
  };
}

test('log_search_started opens a live card with its purpose', () => {
  const live = applyLogSearchEvent([], started());
  assert.deepEqual(live, [
    {
      id: 'search1',
      toolCallID: 'call1',
      purpose: 'Search the checkout errors',
      summary: 'checkout errors in the last hour',
      status: 'running',
      totalHits: 0,
      truncated: false,
      output: '',
    },
  ]);
});

test('log_search_started without an id is ignored', () => {
  assert.deepEqual(applyLogSearchEvent([], started({ log_search_id: '' })), []);
});

test('a finished card stays while the next search starts', () => {
  // Up to six searches run in one turn; replacing the list on every started event would
  // make the first card vanish (design §9.5).
  let live = applyLogSearchEvent([], started());
  live = applyLogSearchEvent(
    live,
    finished({ total_hits: 47, output: '2026-12-11T10:00:00Z ERROR checkout failed' }),
  );
  live = applyLogSearchEvent(
    live,
    started({
      log_search_id: 'search2',
      tool_call_id: 'call2',
      purpose: 'Count the errors by app',
      summary: 'count by app',
    }),
  );
  assert.equal(live.length, 2);
  assert.deepEqual(
    live.map((search) => [search.id, search.status, search.totalHits]),
    [
      ['search1', 'finished', 47],
      ['search2', 'running', 0],
    ],
  );
  assert.equal(live[1].purpose, 'Count the errors by app');
});

test('a replayed started event replaces the same row in place', () => {
  let live = applyLogSearchEvent([], started());
  live = applyLogSearchEvent(live, started({ purpose: 'Search again' }));
  assert.equal(live.length, 1);
  assert.equal(live[0].purpose, 'Search again');
  assert.equal(live[0].status, 'running');
});

test('log_search_finished keeps the card with its output and hits', () => {
  let live = applyLogSearchEvent([], started());
  live = applyLogSearchEvent(
    live,
    finished({
      summary: 'checkout errors: 47 matches',
      total_hits: 47,
      truncated: true,
      output: '2026-12-11T10:00:00Z ERROR checkout failed\n2026-12-11T10:00:01Z ERROR retry',
    }),
  );
  assert.equal(live.length, 1);
  assert.equal(live[0].status, 'finished');
  assert.equal(live[0].summary, 'checkout errors: 47 matches');
  assert.equal(live[0].totalHits, 47);
  assert.equal(live[0].truncated, true);
  assert.equal(
    live[0].output,
    '2026-12-11T10:00:00Z ERROR checkout failed\n2026-12-11T10:00:01Z ERROR retry',
  );
  // The step sentence survives the finish; the card must not lose it mid-turn.
  assert.equal(live[0].purpose, 'Search the checkout errors');
});

test('log_search_finished updates only the matching search', () => {
  let live = applyLogSearchEvent([], started());
  live = applyLogSearchEvent(
    live,
    started({ log_search_id: 'search2', tool_call_id: 'call2', purpose: 'Second search' }),
  );
  live = applyLogSearchEvent(live, finished({ output: 'first output', total_hits: 2 }));
  assert.deepEqual(
    live.map((search) => [search.id, search.status, search.output]),
    [
      ['search1', 'finished', 'first output'],
      ['search2', 'running', ''],
    ],
  );
});

test('a missing total_hits is zero, never unknown', () => {
  // Event.TotalHits is omitempty on the server, so a search that matched nothing sends
  // no total_hits at all. That is a real zero, not an unknown count.
  let live = applyLogSearchEvent([], started());
  live = applyLogSearchEvent(live, finished({ output: 'no matches' }));
  assert.equal(live[0].totalHits, 0);
  assert.equal(live[0].truncated, false);
});

test('log_search_finished keeps a failed search failed', () => {
  // Failed searches store total_hits=0, so a wrong status would let the card read as a
  // successful search with zero hits; the card must keep the failed status instead.
  let live = applyLogSearchEvent([], started());
  live = applyLogSearchEvent(live, finished({ status: 'failed', reason: 'log store unavailable' }));
  assert.equal(live[0].status, 'failed');
});

test('run_finished marks every still-running search interrupted', () => {
  let live = applyLogSearchEvent([], started());
  live = applyLogSearchEvent(
    live,
    started({ log_search_id: 'search2', tool_call_id: 'call2', purpose: 'Second search' }),
  );
  live = applyLogSearchEvent(live, finished({ total_hits: 1, output: 'done' }));
  const ended = applyLogSearchEvent(live, event({ type: 'run_finished' }));
  assert.deepEqual(
    ended.map((search) => [search.id, search.status]),
    [
      ['search1', 'finished'],
      ['search2', 'interrupted'],
    ],
  );
  assert.equal(ended[1].output, '');
});

test('run_finished leaves an already-finished search alone', () => {
  const finishedSearch = liveState({ status: 'finished', totalHits: 2, output: 'two lines' });
  const input = [finishedSearch];
  const ended = applyLogSearchEvent(input, event({ type: 'run_finished' }));
  assert.equal(ended[0].status, 'finished');
  assert.equal(ended[0].output, 'two lines');
  // Nothing changed, so the reducer returns the same list and React can skip the render.
  assert.equal(ended, input);
});

test('error interrupts a running search and ignores unrelated events', () => {
  const running = applyLogSearchEvent([], started());
  assert.equal(
    applyLogSearchEvent(running, event({ type: 'text_delta', text: 'hi' }))[0].status,
    'running',
  );
  assert.equal(applyLogSearchEvent(running, event({ type: 'error' }))[0].status, 'interrupted');
  assert.deepEqual(applyLogSearchEvent([], event({ type: 'error' })), []);
});

test('mergeLiveLogSearch drops the live copy when the stored row arrives', () => {
  const stored = storedSearch('search1', 'call1');
  const live = liveState({ status: 'finished', totalHits: 47, output: 'live output' });
  const merged = mergeLiveLogSearch([stored], [live]);
  assert.equal(merged.length, 1);
  assert.equal(merged[0], stored);
});

test('mergeLiveLogSearch drops only the live cards the reload replaced', () => {
  const stored = storedSearch('search1', 'call1');
  const done = liveState({ status: 'finished', totalHits: 47, output: 'live output' });
  const running = liveState({
    id: 'search2',
    toolCallID: 'call2',
    purpose: 'Count the errors',
    summary: 'count by app',
  });
  const merged = mergeLiveLogSearch([stored], [done, running]);
  assert.equal(merged.length, 2);
  assert.equal(merged[0], stored);
  assert.equal(merged[1].id, 'search2');
  assert.equal(merged[1].tool_call_id, 'call2');
  assert.equal(merged[1].Purpose, 'Count the errors');
  assert.equal(merged[1].status, 'running');
});

test('mergeLiveLogSearch appends the live card until its stored row arrives', () => {
  const other = storedSearch('search0', 'call0');
  const live = liveState();
  const merged = mergeLiveLogSearch([other], [live]);
  assert.equal(merged.length, 2);
  assert.equal(merged[0], other);
  assert.equal(merged[1].id, 'search1');
  assert.equal(merged[1].tool_call_id, 'call1');
  assert.equal(merged[1].status, 'running');
  assert.equal(merged[1].output, '');
  assert.deepEqual(mergeLiveLogSearch([other], []), [other]);
});

test('a live search renders as a DTO card carrying its purpose', () => {
  const dto = liveLogSearchDTO(
    liveState({ status: 'interrupted', totalHits: 47, truncated: true, output: 'a\nb' }),
  );
  assert.equal(dto.id, 'search1');
  assert.equal(dto.tool_call_id, 'call1');
  assert.equal(dto.Purpose, 'Search the checkout errors');
  assert.equal(dto.summary, 'checkout errors in the last hour');
  assert.equal(dto.status, 'interrupted');
  assert.equal(dto.total_hits, 47);
  assert.equal(dto.truncated, true);
  assert.equal(dto.output, 'a\nb');
  assert.deepEqual(dto.query, {});
  assert.ok(!Number.isNaN(Date.parse(dto.created_at)));
});
