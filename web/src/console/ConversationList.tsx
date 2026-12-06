import { useState } from 'react';
import { Button, Dropdown, Input, Modal, message } from 'antd';
import {
  DeleteOutlined,
  EditOutlined,
  InboxOutlined,
  MoreOutlined,
} from '@ant-design/icons';
import type { ConsoleConversation } from '../api';

interface ConversationListProps {
  conversations: ConsoleConversation[];
  activeId: string;
  onSelect: (id: string) => void;
  onRename: (id: string, title: string) => Promise<void>;
  onArchive: (id: string) => Promise<void>;
  onDelete: (id: string) => Promise<void>;
}

/**
 * The conversations of one cluster. Each row carries its own actions menu, revealed on
 * hover or keyboard focus, so a row's Rename/Archive/Delete always names that conversation
 * and never a different open one.
 */
export default function ConversationList({
  conversations,
  activeId,
  onSelect,
  onRename,
  onArchive,
  onDelete,
}: ConversationListProps) {
  const [renameTarget, setRenameTarget] = useState<ConsoleConversation | null>(null);
  const [title, setTitle] = useState('');
  const [saving, setSaving] = useState(false);

  const openRename = (conversation: ConsoleConversation) => {
    setTitle(conversation.title ?? '');
    setRenameTarget(conversation);
  };

  const submitRename = async () => {
    const trimmed = title.trim();
    if (!renameTarget || trimmed === '') return;
    setSaving(true);
    try {
      await onRename(renameTarget.id, trimmed);
      setRenameTarget(null);
      message.success('Conversation renamed.');
    } finally {
      setSaving(false);
    }
  };

  return (
    <aside className="console-list" aria-label="Conversations">
      <div className="console-list-label">Conversations</div>
      {conversations.length === 0 ? (
        <div className="console-list-empty">No conversations yet</div>
      ) : (
        conversations.map((conversation) => {
          const name = conversation.title || 'Untitled';
          return (
            <div
              key={conversation.id}
              className={`console-convo-row${
                conversation.id === activeId ? ' selected' : ''
              }`}
            >
              <button
                type="button"
                className="console-convo"
                onClick={() => onSelect(conversation.id)}
              >
                <span className="console-convo-title">{name}</span>
              </button>
              <Dropdown
                trigger={['click']}
                menu={{
                  items: [
                    { key: 'rename', icon: <EditOutlined />, label: 'Rename' },
                    { key: 'archive', icon: <InboxOutlined />, label: 'Archive' },
                    { type: 'divider' },
                    {
                      key: 'delete',
                      icon: <DeleteOutlined />,
                      label: 'Delete conversation',
                      danger: true,
                    },
                  ],
                  onClick: ({ key }) => {
                    if (key === 'rename') openRename(conversation);
                    if (key === 'archive') {
                      void onArchive(conversation.id).then(() => message.success('Archived.'));
                    }
                    if (key === 'delete') {
                      // A hard delete cannot be undone, so it never fires from one click.
                      Modal.confirm({
                        title: 'Delete this conversation?',
                        content:
                          'The conversation, its messages and its command history are permanently removed.',
                        okText: 'Delete',
                        okButtonProps: { danger: true },
                        onOk: () => onDelete(conversation.id),
                      });
                    }
                  },
                }}
              >
                <Button
                  type="text"
                  size="small"
                  className="console-convo-actions"
                  aria-label="Conversation actions"
                  icon={<MoreOutlined />}
                />
              </Dropdown>
            </div>
          );
        })
      )}
      <Modal
        title="Rename conversation"
        open={renameTarget !== null}
        confirmLoading={saving}
        onCancel={() => setRenameTarget(null)}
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
    </aside>
  );
}
