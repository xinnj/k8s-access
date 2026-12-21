import type { ConsoleStatus } from '../api';
import { useT } from '../i18n';

/** The reason the AI is unavailable, in the precedence the console settled on (D49):
 * no group access, then a provider switched off, then no provider configured. Null when
 * AI is enabled or the status is unknown. */
export function useAIOffReason(
  status: ConsoleStatus | null | undefined,
): { key: 'no-access' | 'disabled' | 'missing'; text: string } | null {
  const t = useT();
  if (!status || status.ai_enabled) return null;
  if (status.ai_allowed === false) {
    return { key: 'no-access', text: t.aiFlag.noAccess };
  }
  if (status.configured) {
    return { key: 'disabled', text: t.aiFlag.providerOff };
  }
  return { key: 'missing', text: t.aiFlag.notConfigured };
}
