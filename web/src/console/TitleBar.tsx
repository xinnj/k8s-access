import type { ReactNode } from 'react';
import { Button, Tooltip } from 'antd';
import { MenuFoldOutlined, MenuUnfoldOutlined } from '@ant-design/icons';
import type { ConsoleCluster, ConsoleConversation, ConsoleStatus } from '../api';
import AIFlag from './AIFlag';

interface TitleBarProps {
  /** The cluster whose console is open; it is named once, here (D36). */
  cluster: ConsoleCluster | null;
  status: ConsoleStatus | null;
  conversation: ConsoleConversation | null;
  /** True when this cluster has a log source the user may search through AI. */
  logsAvailable?: boolean;
  listVisible: boolean;
  onToggleList: () => void;
  /** The inline conversation search, rendered at the right end of the bar. */
  search?: ReactNode;
}

/**
 * One title bar for the console: the list toggle, the cluster, the AI state, the Logs
 * availability chip and the open conversation, then search. New conversation lives in
 * the list panel. Per-conversation actions live on each row of the list, not here.
 *
 * Order follows the mockup: list toggle, cluster, AI flag, Logs chip, divider,
 * conversation title.
 */
export default function TitleBar({
  cluster,
  status,
  conversation,
  logsAvailable = false,
  listVisible,
  onToggleList,
  search,
}: TitleBarProps) {
  return (
    <div className="console-titlebar">
      <Button
        type="text"
        aria-label={listVisible ? 'Hide conversation list' : 'Show conversation list'}
        aria-pressed={!listVisible}
        icon={listVisible ? <MenuFoldOutlined /> : <MenuUnfoldOutlined />}
        onClick={onToggleList}
      />
      {cluster ? (
        <span className="console-tb-cluster">
          <span className="console-tb-dot" aria-hidden="true" />
          {cluster.name}
        </span>
      ) : null}
      <AIFlag status={status} />
      {logsAvailable ? (
        <Tooltip title="Application logs are searchable with AI">
          <span className="console-logs-chip">Logs</span>
        </Tooltip>
      ) : null}
      <span className="console-tb-divider" aria-hidden="true" />
      <span className="console-tb-title">
        {conversation ? conversation.title || 'Untitled' : 'Cluster console'}
      </span>
      <span className="console-tb-actions">{search}</span>
    </div>
  );
}
