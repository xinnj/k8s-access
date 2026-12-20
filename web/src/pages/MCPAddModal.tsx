import { useEffect, useRef, useState } from 'react';
import { Alert, Button, Input, Modal, Radio } from 'antd';
import { PlusOutlined } from '@ant-design/icons';
import { ApiError, createAdminMCPServer, type AdminMCPServer } from '../api';
import { useT } from '../i18n';

interface MCPAddModalProps {
  open: boolean;
  onCancel: () => void;
  onCreated: (server: AdminMCPServer) => void;
  onSessionExpired: () => void;
}

interface HeaderDraft {
  key: number;
  name: string;
  value: string;
}

/**
 * Add dialog for an external MCP server. A new server starts enabled, not global, off on
 * every cluster, and adds itself only after the portal discovers its tools.
 */
export default function MCPAddModal({
  open,
  onCancel,
  onCreated,
  onSessionExpired,
}: MCPAddModalProps) {
  const t = useT();
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [url, setUrl] = useState('');
  const [headers, setHeaders] = useState<HeaderDraft[]>([]);
  const [autoRun, setAutoRun] = useState(false);
  const [error, setError] = useState('');
  const [saving, setSaving] = useState(false);
  const nextKey = useRef(1);

  useEffect(() => {
    if (!open) return;
    setName('');
    setDescription('');
    setUrl('');
    setHeaders([]);
    setAutoRun(false);
    setError('');
    setSaving(false);
  }, [open]);

  const addHeader = () => {
    setHeaders((current) => [...current, { key: nextKey.current++, name: '', value: '' }]);
  };

  const updateHeader = (key: number, field: 'name' | 'value', value: string) => {
    setHeaders((current) =>
      current.map((row) => (row.key === key ? { ...row, [field]: value } : row)),
    );
  };

  const removeHeader = (key: number) => {
    setHeaders((current) => current.filter((row) => row.key !== key));
  };

  const submit = async () => {
    const trimmedName = name.trim();
    const trimmedUrl = url.trim();
    if (trimmedName === '') {
      setError(t.mcp.modal.nameRequired);
      return;
    }
    if (trimmedUrl === '') {
      setError(t.mcp.modal.urlRequired);
      return;
    }
    const headerInputs = headers
      .filter((row) => row.name.trim() !== '' || row.value !== '')
      .map((row) => ({ name: row.name.trim(), value: row.value }));
    setSaving(true);
    setError('');
    try {
      const response = await createAdminMCPServer({
        name: trimmedName,
        description: description.trim(),
        url: trimmedUrl,
        headers: headerInputs,
        enabled: true,
        global: false,
        auto_run: autoRun,
      });
      onCreated(response.server);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setError(err instanceof Error ? err.message : t.mcp.modal.failed);
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal
      open={open}
      onCancel={onCancel}
      title={t.mcp.addTitle}
      width={660}
      destroyOnClose
      footer={
        <div className="skill-upload-footer">
          <span className="skill-upload-footer-note">{t.mcp.streamableHttp}</span>
          <div className="skill-upload-footer-buttons">
            <Button onClick={onCancel}>{t.common.cancel}</Button>
            <Button type="primary" loading={saving} onClick={() => void submit()}>
              {t.mcp.modal.addButton}
            </Button>
          </div>
        </div>
      }
    >
      <p className="mcp-modal-sub">{t.mcp.addSubtitle}</p>
      {error ? <Alert type="error" showIcon message={error} className="mcp-modal-error" /> : null}
      <div className="mcp-field">
        <label className="mcp-field-label" htmlFor="mcp-add-name">
          {t.mcp.modal.name}
        </label>
        <Input
          id="mcp-add-name"
          value={name}
          onChange={(event) => setName(event.target.value)}
          placeholder={t.mcp.modal.namePlaceholder}
        />
        <p className="mcp-field-hint">{t.mcp.modal.nameHelp}</p>
      </div>
      <div className="mcp-field">
        <label className="mcp-field-label" htmlFor="mcp-add-description">
          {t.mcp.modal.description}
        </label>
        <Input
          id="mcp-add-description"
          value={description}
          onChange={(event) => setDescription(event.target.value)}
          placeholder={t.mcp.modal.descriptionPlaceholder}
        />
      </div>
      <div className="mcp-field">
        <label className="mcp-field-label" htmlFor="mcp-add-url">
          {t.mcp.modal.url}
        </label>
        <Input
          id="mcp-add-url"
          className="mcp-input-mono"
          value={url}
          onChange={(event) => setUrl(event.target.value)}
          placeholder={t.mcp.modal.urlPlaceholder}
        />
        <p className="mcp-field-hint">{t.mcp.modal.urlHelp}</p>
      </div>
      <div className="mcp-field">
        <div className="mcp-field-head">
          <span className="mcp-field-label">{t.mcp.modal.headers}</span>
          <Button size="small" type="dashed" icon={<PlusOutlined />} onClick={addHeader}>
            {t.mcp.addHeader}
          </Button>
        </div>
        {headers.map((row) => (
          <div className="mcp-header-row mcp-header-row-add" key={row.key}>
            <Input
              aria-label={t.mcp.headerName}
              placeholder={t.mcp.headerName}
              value={row.name}
              onChange={(event) => updateHeader(row.key, 'name', event.target.value)}
            />
            <Input
              aria-label={t.mcp.headerValue}
              placeholder={t.mcp.headerValue}
              value={row.value}
              onChange={(event) => updateHeader(row.key, 'value', event.target.value)}
            />
            <Button size="small" onClick={() => removeHeader(row.key)}>
              {t.mcp.removeHeader}
            </Button>
          </div>
        ))}
        <p className="mcp-field-hint">{t.mcp.modal.headersHelp}</p>
      </div>
      <div className="mcp-field">
        <span className="mcp-field-label">{t.mcp.modal.toolCalls}</span>
        <Radio.Group
          className="mcp-radio-group"
          value={autoRun ? 'auto' : 'ask'}
          onChange={(event) => setAutoRun(event.target.value === 'auto')}
        >
          <Radio value="ask">{t.mcp.toolCallsAsk}</Radio>
          <Radio value="auto">{t.mcp.toolCallsAuto}</Radio>
        </Radio.Group>
        <p className="mcp-field-hint">{t.mcp.modal.toolCallsHelp}</p>
      </div>
      <div className="mcp-modal-note">{t.mcp.modal.note}</div>
    </Modal>
  );
}
