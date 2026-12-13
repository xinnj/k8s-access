import { useState } from 'react';
import { Button, Dropdown, Input, Modal, Popover, Tooltip, message } from 'antd';
import { DeleteOutlined, EditOutlined, MoreOutlined, PlusOutlined } from '@ant-design/icons';
import type { ConsoleConversation, ConsoleStatus } from '../api';
import AIFlag from './AIFlag';
import { formatDateTime } from './formatTime';

interface ConversationListProps {
  conversations: ConsoleConversation[];
  activeId: string;
  /** AI availability for this cluster. */
  status: ConsoleStatus | null;
  /** True when this cluster has a log source the user may search through AI. */
  logsAvailable?: boolean;
  /** Conversations kept per user per cluster from Settings → Retention; 0 or absent
   * means no cap. The count is the list length because retention counts rows, including
   * conversations whose only content is a canceled command. */
  limit?: number;
  onSelect: (id: string) => void;
  onNew: () => void;
  onRename: (id: string, title: string) => Promise<void>;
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
  status,
  logsAvailable = false,
  limit,
  onSelect,
  onNew,
  onRename,
  onDelete,
}: ConversationListProps) {
  const [renameTarget, setRenameTarget] = useState<ConsoleConversation | null>(null);
  const [title, setTitle] = useState('');
  const [saving, setSaving] = useState(false);

  const capped = limit !== undefined && limit > 0;
  const atCap = capped && conversations.length >= (limit ?? 0);
  const countLabel = capped ? `${conversations.length} / ${limit}` : `${conversations.length}`;
  const limitNote = !capped
    ? limit === undefined
      ? 'Your conversations on this cluster.'
      : 'All your conversations on this cluster are kept; there is no limit.'
    : `Your newest ${limit} conversations on this cluster are kept. Creating another deletes the oldest one.`;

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
      <div className="console-list-label">
        <span className="console-list-flags">
          <AIFlag status={status} />
          {logsAvailable ? (
            <Tooltip title="Application logs are searchable with AI">
              <span className="console-logs-chip">Logs</span>
            </Tooltip>
          ) : null}
        </span>
        <span className="console-list-title-row">
          <span className="console-list-title">Conversations</span>
          <Tooltip title={limitNote}>
            <span
              className={`console-count${atCap ? ' full' : ''}`}
              aria-label={
                capped
                  ? `${conversations.length} of ${limit} conversations kept`
                  : `${conversations.length} conversations kept`
              }
            >
              {countLabel}
            </span>
          </Tooltip>
        </span>
      </div>
      <Button
        type="primary"
        block
        icon={<PlusOutlined />}
        className="console-new"
        onClick={onNew}
      >
        New conversation
      </Button>
      {atCap ? (
        <div className="console-list-hint">The next new conversation deletes the oldest one.</div>
      ) : null}
      {conversations.length === 0 ? (
        <div className="console-list-empty">No conversations yet — type below to start one.</div>
      ) : (
        conversations.map((conversation) => {
          const name = conversation.title || 'Untitled';
          const created = formatDateTime(conversation.created_at);
          return (
            <Popover
              key={conversation.id}
              overlayClassName="convo-hover-pop"
              placement="rightTop"
              trigger={['hover', 'focus']}
              mouseEnterDelay={0.2}
              content={
                <div className="convo-hover">
                  <span className="convo-hover-title">{name}</span>
                  {created ? <span className="convo-hover-time">{created}</span> : null}
                </div>
              }
            >
              <div
                data-conversation-id={conversation.id}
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
                  {created ? <span className="sr-only">, {created}</span> : null}
                </button>
                <Dropdown
                  trigger={['click']}
                  menu={{
                    items: [
                      { key: 'rename', icon: <EditOutlined />, label: 'Rename' },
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
            </Popover>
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
