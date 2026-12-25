import { Button } from 'antd';
import type { ConfirmationDecision } from '../api';
import { useT } from '../i18n';

interface MCPConfirmationCardProps {
  server: string;
  tool: string;
  arguments: string;
  busy?: boolean;
  onDecision: (decision: ConfirmationDecision) => void;
}

/**
 * An MCP tool call waiting for the user's click. The card names the server and tool and
 * shows the exact arguments text; nothing runs until Approve is pressed. Allow all
 * similar approves this call and remembers the server+tool for the conversation.
 */
export default function MCPConfirmationCard({
  server,
  tool,
  arguments: argsText,
  busy = false,
  onDecision,
}: MCPConfirmationCardProps) {
  const t = useT();
  return (
    <div
      className="console-mcp-confirm"
      role="alertdialog"
      aria-label={t.mcpConfirm.title}
    >
      <div className="console-mcp-confirm-title">{t.mcpConfirm.title}</div>
      <div className="console-mcp-confirm-desc">{t.mcpConfirm.description}</div>
      <div className="console-mcp-confirm-target">
        <span className="console-mcp-server">{t.mcpCard.server(server)}</span>
        <span className="console-mcp-tool">{tool}</span>
      </div>
      <div className="console-mcp-confirm-label">{t.mcpCard.arguments}</div>
      <pre className="console-mcp-code console-mcp-confirm-args">{argsText}</pre>
      <div className="console-mcp-confirm-actions">
        <Button disabled={busy} onClick={() => onDecision('deny')}>
          {t.mcpConfirm.deny}
        </Button>
        <Button
          disabled={busy}
          title={t.mcpConfirm.allowSimilarHint}
          onClick={() => onDecision('approve_similar')}
        >
          {t.mcpConfirm.allowSimilar}
        </Button>
        <Button type="primary" loading={busy} disabled={busy} onClick={() => onDecision('approve')}>
          {t.mcpConfirm.approve}
        </Button>
      </div>
    </div>
  );
}
