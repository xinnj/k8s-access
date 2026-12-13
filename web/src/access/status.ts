export type StatusChip =
  | 'connected'
  | 'pending'
  | 'degraded'
  | 'direct'
  | 'tunnel'
  | 'tls'
  | 'disabled';

export interface StatusInput {
  validationState: string;
  accessMode: string;
  disabled: boolean;
}

/** The four approved status chips, in order. Disabled replaces the connection chip. */
export function statusChips(input: StatusInput): StatusChip[] {
  const chips: StatusChip[] = [];
  if (input.disabled) chips.push('disabled');
  else if (input.validationState === 'Ready') chips.push('connected');
  else if (input.validationState === 'Degraded') chips.push('degraded');
  else chips.push('pending');
  chips.push(input.accessMode === 'tunnel' ? 'tunnel' : 'direct');
  chips.push('tls');
  return chips;
}
