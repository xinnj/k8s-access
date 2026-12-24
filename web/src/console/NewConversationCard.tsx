import { Button } from 'antd';
import { useT } from '../i18n';

interface NewConversationCardProps {
  /** The message that triggered the suggestion, shown so the user knows what moves. */
  text: string;
  busy?: boolean;
  onDecision: (createNew: boolean) => void;
}

/**
 * The server's suggestion that the pending message belongs to a different topic than the
 * open conversation. Nothing was stored. "Create new conversation" opens a new
 * conversation on the same cluster and sends the text there; "Continue here" sends it in
 * the current conversation, skipping the check.
 */
export default function NewConversationCard({
  text,
  busy = false,
  onDecision,
}: NewConversationCardProps) {
  const t = useT();
  const firstLine = text.split('\n')[0] ?? '';
  const preview = firstLine.length > 160 ? `${firstLine.slice(0, 160)}…` : firstLine;
  return (
    <div className="console-confirm" role="alertdialog" aria-label={t.newConversationCard.aria}>
      <div className="console-confirm-title">{t.newConversationCard.title}</div>
      <div className="console-confirm-reason">{t.newConversationCard.question}</div>
      <pre className="console-confirm-cmd">{preview}</pre>
      <div className="console-confirm-actions">
        <Button type="primary" loading={busy} onClick={() => onDecision(true)}>
          {t.newConversationCard.create}
        </Button>
        <Button loading={busy} onClick={() => onDecision(false)}>
          {t.newConversationCard.continue}
        </Button>
      </div>
    </div>
  );
}
