import { Tooltip } from 'antd';
import type { ConsoleStatus } from '../api';
import { useT } from '../i18n';

/**
 * The AI flag. `AI off` has two causes and the wording must fit both: a provider that is
 * configured but switched off, and a deployment with no provider at all. The hint is a
 * state, never an accusation, because the second case has no administrator decision behind
 * it and no way for the user to know which it is without the tooltip.
 */
export default function AIFlag({ status }: { status: ConsoleStatus | null }) {
  const t = useT();
  if (!status) return null;
  if (status.ai_enabled) {
    return (
      <span className="ai-flag on" role="status">
        <span className="ai-flag-dot" aria-hidden="true" />
        {t.aiFlag.on}
      </span>
    );
  }
  // A third cause now exists: the deployment is fine, but this user's groups do not
  // include the AI permission. It is the first thing to say because it is the user's
  // situation, and an admin can change it.
  const noAccess = status.ai_allowed === false;
  const reason = noAccess
    ? t.aiFlag.noAccess
    : status.configured
      ? t.aiFlag.providerOff
      : t.aiFlag.notConfigured;
  const reasonKey = noAccess ? 'no-access' : status.configured ? 'disabled' : 'missing';
  return (
    <Tooltip title={reason}>
      <span className="ai-flag off" role="status" data-reason={reasonKey}>
        <span className="ai-flag-dot" aria-hidden="true" />
        {t.aiFlag.off}
      </span>
    </Tooltip>
  );
}
