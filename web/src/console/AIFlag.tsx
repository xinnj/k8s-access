import { Tooltip } from 'antd';
import type { ConsoleStatus } from '../api';

/**
 * The AI flag. `AI off` has two causes and the wording must fit both: a provider that is
 * configured but switched off, and a deployment with no provider at all. The hint is a
 * state, never an accusation, because the second case has no administrator decision behind
 * it and no way for the user to know which it is without the tooltip.
 */
export default function AIFlag({ status }: { status: ConsoleStatus | null }) {
  if (!status) return null;
  if (status.ai_enabled) {
    return (
      <span className="ai-flag on" role="status">
        <span className="ai-flag-dot" aria-hidden="true" />
        AI on
      </span>
    );
  }
  const reason = status.configured
    ? 'The AI provider is switched off'
    : 'No AI provider is configured';
  return (
    <Tooltip title={reason}>
      <span className="ai-flag off" role="status" data-reason={status.configured ? 'disabled' : 'missing'}>
        <span className="ai-flag-dot" aria-hidden="true" />
        AI off
      </span>
    </Tooltip>
  );
}
