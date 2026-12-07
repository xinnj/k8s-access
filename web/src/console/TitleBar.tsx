import { Button } from 'antd';
import {
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  PlusOutlined,
  SearchOutlined,
} from '@ant-design/icons';
import type { ConsoleCluster, ConsoleConversation, ConsoleStatus } from '../api';
import AIFlag from './AIFlag';

interface TitleBarProps {
  /** The cluster whose console is open; it is named once, here (D36). */
  cluster: ConsoleCluster | null;
  status: ConsoleStatus | null;
  conversation: ConsoleConversation | null;
  listVisible: boolean;
  onToggleList: () => void;
  onNew: () => void;
  onSearch: () => void;
}

/**
 * One title bar for the console: the list toggle, the cluster, the AI state and the open
 * conversation, then New conversation and search. Per-conversation actions live on each
 * row of the list, not here.
 *
 * Order follows the mockup: list toggle, cluster, AI flag, divider, conversation title.
 */
export default function TitleBar({
  cluster,
  status,
  conversation,
  listVisible,
  onToggleList,
  onNew,
  onSearch,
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
      <span className="console-tb-divider" aria-hidden="true" />
      <span className="console-tb-title">
        {conversation ? conversation.title || 'Untitled' : 'Cluster console'}
      </span>
      <span className="console-tb-actions">
        <Button type="primary" icon={<PlusOutlined />} onClick={onNew}>
          New conversation
        </Button>
        <Button
          aria-label="Search this conversation"
          title="Search this conversation (Ctrl/Cmd+F)"
          icon={<SearchOutlined />}
          onClick={onSearch}
          disabled={!conversation}
        />
      </span>
    </div>
  );
}
