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
import type { ConsoleConversation } from '../api';

interface TitleBarProps {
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
 */
export default function TitleBar({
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
              if (key === 'delete') onDelete();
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
