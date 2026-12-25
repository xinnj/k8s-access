import { Button } from 'antd';
import type { ConfirmationDecision } from '../api';
import { useT } from '../i18n';

interface ConfirmationCardProps {
  command: string;
  reason?: string;
  busy?: boolean;
  onDecision: (decision: ConfirmationDecision) => void;
}

/**
 * A mutation waiting for the user's click (D1, D2, D14, D185). Nothing runs until one of
 * these buttons is pressed, so the exact command is shown, not a summary of it. Cancel
 * denies the run and puts the command back into the composer so the user can refine it.
 * Allow all similar approves this command and remembers its kind for the conversation.
 */
export default function ConfirmationCard({
  command,
  reason,
  busy = false,
  onDecision,
}: ConfirmationCardProps) {
  const t = useT();
  return (
    <div className="console-confirm" role="alertdialog" aria-label={t.confirmation.aria}>
      <div className="console-confirm-title">{t.confirmation.title}</div>
      <pre className="console-confirm-cmd">{command}</pre>
      {reason ? <div className="console-confirm-reason">{reason}</div> : null}
      <div className="console-confirm-actions">
        <Button danger type="primary" loading={busy} onClick={() => onDecision('approve')}>
          {t.confirmation.approve}
        </Button>
        <Button
          loading={busy}
          title={t.confirmation.allowSimilarHint}
          onClick={() => onDecision('approve_similar')}
        >
          {t.confirmation.allowSimilar}
        </Button>
        <Button loading={busy} onClick={() => onDecision('deny')}>
          {t.common.cancel}
        </Button>
      </div>
    </div>
  );
}
