// Pure console rules. This module must not touch `window` or any browser API, so the
// node:test runner can import it directly.

/**
 * Reports whether typed input is a kubectl or helm command line rather than a question.
 * Mirrors the server rule in internal/portal/assistant_typed.go: only the first
 * whitespace-separated token is inspected.
 */
export function isTypedCommand(text: string): boolean {
  const first = text.trim().split(/\s+/)[0];
  return first === 'kubectl' || first === 'helm';
}
