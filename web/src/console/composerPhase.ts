/**
 * True while the work the user can see is a command: a typed one, or one the model
 * started during its turn (the live card exists). A model turn with no command running
 * stays in the chat phase, so the composer can say what is actually happening now.
 */
export function commandPhase(
  busy: boolean,
  busyKind: 'command' | 'chat' | null,
  commandRunning: boolean,
): boolean {
  return busy && (busyKind === 'command' || commandRunning);
}
