import { Button } from 'antd';
import { useT } from '../i18n';

interface ConfirmationCardProps {
  command: string;
  reason?: string;
  busy?: boolean;
  onDecision: (approved: boolean) => void;
}

/**
 * A mutation waiting for the user's click (D1, D2, D14). Nothing runs until one of these
 * buttons is pressed, so the exact command is shown, not a summary of it. Cancel denies the
 * run and puts the command back into the composer so the user can refine it.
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
        <Button danger type="primary" loading={busy} onClick={() => onDecision(true)}>
          {t.confirmation.approve}
        </Button>
        <Button loading={busy} onClick={() => onDecision(false)}>
          {t.common.cancel}
        </Button>
      </div>
    </div>
  );
}
