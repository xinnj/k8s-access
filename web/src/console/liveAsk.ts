import type { ConsoleEvent } from './sse';

/** One ask_user call during the running turn, from `question_required` to its answer. */
export interface LiveAsk {
  toolCallID: string;
  question: string;
  options: string[];
  /** The user's answer; empty while the question is pending. */
  answer: string;
  status: 'pending' | 'answered' | 'interrupted';
}

/**
 * Folds one stream event into the live ask items. `question_required` adds the question
 * and `question_answered` fills in the answer by tool call id; any other event returns
 * the same array reference so unrelated events cause no re-render.
 */
export function applyAskEvent(asks: LiveAsk[], event: ConsoleEvent): LiveAsk[] {
  if (event.type === 'question_required') {
    const toolCallID = event.tool_call_id ?? '';
    if (toolCallID === '' || !event.question) return asks;
    const next: LiveAsk = {
      toolCallID,
      question: event.question,
      options: (event.options ?? []).filter((option) => option.trim() !== ''),
      answer: '',
      status: 'pending',
    };
    if (asks.some((ask) => ask.toolCallID === toolCallID)) {
      return asks.map((ask) => (ask.toolCallID === toolCallID ? next : ask));
    }
    return [...asks, next];
  }
  if (event.type === 'question_answered') {
    const toolCallID = event.tool_call_id ?? '';
    if (toolCallID === '') return asks;
    const answered = event.status !== 'interrupted';
    const answer = answered ? event.answer ?? '' : '';
    const status = answered ? 'answered' : 'interrupted';
    if (!asks.some((ask) => ask.toolCallID === toolCallID)) {
      return asks;
    }
    return asks.map((ask) =>
      ask.toolCallID === toolCallID ? { ...ask, answer, status } : ask,
    );
  }
  return asks;
}
