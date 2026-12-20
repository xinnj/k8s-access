import { useState } from 'react';
import { Button, Dropdown, Input, Modal, Popover, Tooltip, message } from 'antd';
import { DeleteOutlined, EditOutlined, MoreOutlined, PlusOutlined } from '@ant-design/icons';
import type {
  ClusterMCPServerSummary,
  ClusterSkillSummary,
  ConsoleConversation,
  ConsoleStatus,
} from '../api';
import AIFlag from './AIFlag';
import { formatDateTime } from './formatTime';
import { useLanguage, useT } from '../i18n';

interface ConversationListProps {
  conversations: ConsoleConversation[];
  activeId: string;
  /** AI availability for this cluster. */
  status: ConsoleStatus | null;
  /** True when this cluster has a log source the user may search through AI. */
  logsAvailable?: boolean;
  /** Effective skills the user may use on this cluster; empty hides the chip. */
  skills?: ClusterSkillSummary[];
  /** Effective MCP servers on this cluster; empty hides the chip. */
  mcpServers?: ClusterMCPServerSummary[];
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
  skills = [],
  mcpServers = [],
  limit,
  onSelect,
  onNew,
  onRename,
  onDelete,
}: ConversationListProps) {
  const t = useT();
  const { language } = useLanguage();
  const [renameTarget, setRenameTarget] = useState<ConsoleConversation | null>(null);
  const [title, setTitle] = useState('');
  const [saving, setSaving] = useState(false);

  const capped = limit !== undefined && limit > 0;
  const atCap = capped && conversations.length >= (limit ?? 0);
  const countLabel = capped ? `${conversations.length} / ${limit}` : `${conversations.length}`;
  const limitNote = !capped
    ? limit === undefined
      ? t.conversationList.yourConversations
      : t.conversationList.noLimit
    : t.conversationList.limitNote(limit ?? 0);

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
      message.success(t.conversationList.renamed);
    } finally {
      setSaving(false);
    }
  };

  return (
    <aside className="console-list" aria-label={t.conversationList.ariaConversations}>
      <div className="console-list-label">
        <span className="console-list-flags">
          <AIFlag status={status} />
          {logsAvailable ? (
            <Tooltip title={t.conversationList.logsTooltip}>
              <span className="console-logs-chip">{t.conversationList.logs}</span>
            </Tooltip>
          ) : null}
          {skills.length > 0 ? (
            <Tooltip
              title={
                <span className="console-skills-tip">
                  {skills.map((skill) => (
                    <span key={skill.name} className="console-skills-tip-row">
                      <b>{skill.name}</b> {skill.description}
                    </span>
                  ))}
                </span>
              }
            >
              <span className="console-skills-chip" role="status">
                <span aria-hidden="true">✦</span>
                {t.conversationList.skills}
                <span className="console-skills-count">{skills.length}</span>
              </span>
            </Tooltip>
          ) : null}
          {mcpServers.length > 0 ? (
            <Tooltip
              title={
                <span className="console-mcp-tip">
                  {mcpServers.map((server) => (
                    <span key={server.name} className="console-mcp-tip-row">
                      <b>{server.name}</b>{' '}
                      {t.conversationList.mcpTools(server.tools.length)} ·{' '}
                      {server.auto_run
                        ? t.conversationList.mcpAutoRun
                        : t.conversationList.mcpAsksFirst}
                    </span>
                  ))}
                </span>
              }
            >
              <span className="console-mcp-chip" role="status">
                {t.conversationList.mcp}
                <span className="console-mcp-count">{mcpServers.length}</span>
              </span>
            </Tooltip>
          ) : null}
        </span>
        <span className="console-list-title-row">
          <span className="console-list-title">{t.conversationList.title}</span>
          <Tooltip title={limitNote}>
            <span
              className={`console-count${atCap ? ' full' : ''}`}
              aria-label={
                capped
                  ? t.conversationList.atCapAria(conversations.length, limit ?? 0)
                  : t.conversationList.keptAria(conversations.length)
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
        {t.conversationList.newConversation}
      </Button>
      {atCap ? (
        <div className="console-list-hint">{t.conversationList.capHint}</div>
      ) : null}
      {conversations.length === 0 ? (
        <div className="console-list-empty">{t.conversationList.empty}</div>
      ) : (
        conversations.map((conversation) => {
          const name = conversation.title || t.conversationList.untitled;
          const created = formatDateTime(conversation.created_at, language);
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
                      { key: 'rename', icon: <EditOutlined />, label: t.conversationList.rename },
                      { type: 'divider' },
                      {
                        key: 'delete',
                        icon: <DeleteOutlined />,
                        label: t.conversationList.deleteConversation,
                        danger: true,
                      },
                    ],
                    onClick: ({ key }) => {
                      if (key === 'rename') openRename(conversation);
                      if (key === 'delete') {
                        // A hard delete cannot be undone, so it never fires from one click.
                        Modal.confirm({
                          title: t.conversationList.deleteTitle,
                          content: t.conversationList.deleteContent,
                          okText: t.common.delete,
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
                    aria-label={t.conversationList.actionsAria}
                    icon={<MoreOutlined />}
                  />
                </Dropdown>
              </div>
            </Popover>
          );
        })
      )}
      <Modal
        title={t.conversationList.renameTitle}
        open={renameTarget !== null}
        confirmLoading={saving}
        onCancel={() => setRenameTarget(null)}
        onOk={() => void submitRename()}
        okText={t.common.save}
        destroyOnClose
      >
        <Input
          aria-label={t.conversationList.titleAria}
          value={title}
          onChange={(event) => setTitle(event.target.value)}
          onPressEnter={() => void submitRename()}
        />
      </Modal>
    </aside>
  );
}
