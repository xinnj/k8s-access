import { useState } from 'react';
import { Button, Dropdown, Input, Modal, message } from 'antd';
import {
  DeleteOutlined,
  EditOutlined,
  InboxOutlined,
  MenuFoldOutlined,
  MenuUnfoldOutlined,
  MoreOutlined,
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
  onRename: (title: string) => Promise<void>;
  onArchive: () => Promise<void>;
  onDelete: () => Promise<void>;
}

/**
 * One title bar for the console. It holds the single "New conversation" control, the list
 * toggle, and one menu for the open conversation, so there is never a second button doing
 * the same job or an unlabelled arrow standing in for "archive".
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
  onRename,
  onArchive,
  onDelete,
}: TitleBarProps) {
  const [renameOpen, setRenameOpen] = useState(false);
  const [title, setTitle] = useState('');

  const openRename = () => {
    setTitle(conversation?.title ?? '');
    setRenameOpen(true);
  };

  const submitRename = async () => {
    const trimmed = title.trim();
    if (trimmed === '') return;
    await onRename(trimmed);
    setRenameOpen(false);
    message.success('Conversation renamed.');
  };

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
      <span className="console-tb-title">{conversation?.title || 'Cluster console'}</span>
      <span className="console-tb-actions">
        <Button type="primary" size="small" icon={<PlusOutlined />} onClick={onNew}>
          New conversation
        </Button>
        <Button
          aria-label="Search this conversation"
          title="Search this conversation (Ctrl/Cmd+F)"
          icon={<SearchOutlined />}
          onClick={onSearch}
          disabled={!conversation}
        />
        <Dropdown
          trigger={['click']}
          disabled={!conversation}
          menu={{
            items: [
              { key: 'rename', icon: <EditOutlined />, label: 'Rename' },
              { key: 'archive', icon: <InboxOutlined />, label: 'Archive' },
              { type: 'divider' },
              { key: 'delete', icon: <DeleteOutlined />, label: 'Delete conversation', danger: true },
            ],
            onClick: ({ key }) => {
              if (key === 'rename') openRename();
              if (key === 'archive') void onArchive().then(() => message.success('Archived.'));
              if (key === 'delete') {
                // A hard delete cannot be undone, so it never fires from one click.
                Modal.confirm({
                  title: 'Delete this conversation?',
                  content: 'The conversation, its messages and its command history are permanently removed.',
                  okText: 'Delete',
                  okButtonProps: { danger: true },
                  onOk: () => onDelete(),
                });
              }
            },
          }}
        >
          <Button aria-label="Conversation actions" icon={<MoreOutlined />} />
        </Dropdown>
      </span>
      <Modal
        title="Rename conversation"
        open={renameOpen}
        onCancel={() => setRenameOpen(false)}
        onOk={() => void submitRename()}
        okText="Save"
        destroyOnClose
      >
        <Input
          aria-label="Conversation title"
          value={title}
          onChange={(event) => setTitle(event.target.value)}
          onPressEnter={() => void submitRename()}
        />
      </Modal>
    </div>
  );
}
