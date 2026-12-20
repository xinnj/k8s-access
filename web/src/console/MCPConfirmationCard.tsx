import { Button } from 'antd';
import { useT } from '../i18n';

interface MCPConfirmationCardProps {
  server: string;
  tool: string;
  arguments: string;
  busy?: boolean;
  onDecision: (approved: boolean) => void;
}

/**
 * An MCP tool call waiting for the user's click. The card names the server and tool and
 * shows the exact arguments text; nothing runs until Approve is pressed.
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
        <Button disabled={busy} onClick={() => onDecision(false)}>
          {t.mcpConfirm.deny}
        </Button>
        <Button type="primary" loading={busy} disabled={busy} onClick={() => onDecision(true)}>
          {t.mcpConfirm.approve}
        </Button>
      </div>
    </div>
  );
}
