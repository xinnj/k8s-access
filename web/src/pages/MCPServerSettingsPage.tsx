import { useCallback, useEffect, useRef, useState } from 'react';
import { Alert, Button, Card, Input, Popconfirm, Radio, Spin, Switch, Table, Tag, message } from 'antd';
import { PlusOutlined } from '@ant-design/icons';
import {
  ApiError,
  deleteAdminMCPServer,
  fetchAdminMCPServer,
  refreshAdminMCPServerTools,
  testAdminMCPServer,
  updateAdminMCPServer,
  updateAdminMCPSettings,
  type AdminMCPServer,
  type AdminMCPTool,
  type MCPHeaderInput,
} from '../api';
import PageHeader from '../components/PageHeader';
import { useT } from '../i18n';

interface MCPServerSettingsPageProps {
  serverId: string;
  onSessionExpired: () => void;
}

type HeaderRow =
  | {
      key: number;
      kind: 'stored';
      name: string;
      hint: string;
      replacing: boolean;
      value: string;
    }
  | { key: number; kind: 'new'; name: string; value: string };

/** One MCP server: connection and tools on the left, availability, trust and delete on the right. */
export default function MCPServerSettingsPage({
  serverId,
  onSessionExpired,
}: MCPServerSettingsPageProps) {
  const t = useT();
  const [server, setServer] = useState<AdminMCPServer | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [settingsError, setSettingsError] = useState('');
  const [name, setName] = useState('');
  const [description, setDescription] = useState('');
  const [url, setUrl] = useState('');
  const [headers, setHeaders] = useState<HeaderRow[]>([]);
  const [testTools, setTestTools] = useState<AdminMCPTool[] | null>(null);
  const [testError, setTestError] = useState('');
  const [testing, setTesting] = useState(false);
  const [saving, setSaving] = useState(false);
  const [saveError, setSaveError] = useState('');
  const [refreshing, setRefreshing] = useState(false);
  const nextKey = useRef(1);

  const applyForm = (value: AdminMCPServer) => {
    setName(value.name);
    setDescription(value.description);
    setUrl(value.url);
    setHeaders(
      (value.headers ?? []).map((header) => ({
        key: nextKey.current++,
        kind: 'stored' as const,
        name: header.name,
        hint: header.hint,
        replacing: false,
        value: '',
      })),
    );
  };

  const load = useCallback(async () => {
    try {
      const response = await fetchAdminMCPServer(serverId);
      setServer(response.server);
      applyForm(response.server);
      setError('');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setError(err instanceof Error ? err.message : t.mcp.settings.loadFailed);
    } finally {
      setLoading(false);
    }
    // Load once; a language switch must not refetch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [serverId, onSessionExpired]);

  useEffect(() => {
    void load();
  }, [load]);

  const buildHeaders = (): MCPHeaderInput[] => {
    const result: MCPHeaderInput[] = [];
    for (const row of headers) {
      if (row.kind === 'stored') {
        // An empty value keeps the stored value for an existing header name.
        result.push({ name: row.name, value: row.replacing ? row.value : '' });
      } else {
        const headerName = row.name.trim();
        if (headerName === '' && row.value === '') continue;
        result.push({ name: headerName, value: row.value });
      }
    }
    return result;
  };

  const startReplace = (key: number) => {
    setHeaders((current) =>
      current.map((row) =>
        row.key === key && row.kind === 'stored'
          ? { ...row, replacing: true, value: '' }
          : row,
      ),
    );
  };

  const setStoredValue = (key: number, value: string) => {
    setHeaders((current) =>
      current.map((row) =>
        row.key === key && row.kind === 'stored' ? { ...row, value } : row,
      ),
    );
  };

  const updateNewRow = (key: number, field: 'name' | 'value', value: string) => {
    setHeaders((current) =>
      current.map((row) =>
        row.key === key && row.kind === 'new' ? { ...row, [field]: value } : row,
      ),
    );
  };

  const removeRow = (key: number) => {
    setHeaders((current) => current.filter((row) => row.key !== key));
  };

  const addRow = () => {
    setHeaders((current) => [
      ...current,
      { key: nextKey.current++, kind: 'new', name: '', value: '' },
    ]);
  };

  const updateSetting = async (patch: {
    enabled?: boolean;
    global?: boolean;
    auto_run?: boolean;
  }) => {
    if (!server) return;
    const previous = {
      enabled: server.enabled,
      global: server.global,
      auto_run: server.auto_run,
    };
    const settings = {
      enabled: patch.enabled ?? previous.enabled,
      global: patch.global ?? previous.global,
      auto_run: patch.auto_run ?? previous.auto_run,
    };
    setServer((current) => (current ? { ...current, ...settings } : current));
    try {
      const response = await updateAdminMCPSettings(server.id, settings);
      setServer((current) =>
        current ? { ...response.server, tools: current.tools } : response.server,
      );
      setSettingsError('');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setServer((current) => (current ? { ...current, ...previous } : current));
      setSettingsError(err instanceof Error ? err.message : t.mcp.saveFailed);
    }
  };

  const testConnection = async () => {
    setTesting(true);
    setTestError('');
    setTestTools(null);
    try {
      const response = await testAdminMCPServer({
        id: serverId,
        url: url.trim(),
        headers: buildHeaders(),
      });
      setTestTools(response.tools ?? []);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setTestError(err instanceof Error ? err.message : t.mcp.testFailed);
    } finally {
      setTesting(false);
    }
  };

  const save = async () => {
    if (!server) return;
    setSaving(true);
    setSaveError('');
    try {
      const response = await updateAdminMCPServer(server.id, {
        name: name.trim(),
        description: description.trim(),
        url: url.trim(),
        headers: buildHeaders(),
      });
      setServer(response.server);
      applyForm(response.server);
      message.success(t.mcp.saved);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setSaveError(err instanceof Error ? err.message : t.mcp.saveFailed);
    } finally {
      setSaving(false);
    }
  };

  const refresh = async () => {
    if (!server) return;
    setRefreshing(true);
    try {
      const response = await refreshAdminMCPServerTools(server.id);
      setServer(response.server);
      message.success(t.mcp.toolsRefreshed);
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      message.error(err instanceof Error ? err.message : t.mcp.saveFailed);
    } finally {
      setRefreshing(false);
    }
  };

  const remove = async () => {
    if (!server) return;
    try {
      await deleteAdminMCPServer(server.id);
      message.success(t.mcp.deleted);
      window.location.hash = '#/settings/mcp-servers';
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      message.error(err instanceof Error ? err.message : t.mcp.saveFailed);
    }
  };

  if (loading) {
    return (
      <div className="centered-loading">
        <Spin />
      </div>
    );
  }
  if (error || !server) {
    return <Alert type="error" showIcon message={error || t.mcp.settings.loadFailed} />;
  }

  return (
    <>
      <Button
        type="link"
        className="skill-back"
        onClick={() => {
          window.location.hash = '#/settings/mcp-servers';
        }}
      >
        ← {t.mcp.settings.back}
      </Button>
      <PageHeader
        kicker={`${t.nav.settings} · ${t.nav.mcpServers}`}
        title={server.name}
        subtitle={server.description}
        extra={
          <div className="mcp-title-tags">
            {server.enabled ? (
              <Tag color="green">{t.mcp.tagEnabled}</Tag>
            ) : (
              <Tag>{t.mcp.tagDisabled}</Tag>
            )}
            {server.global ? <Tag color="blue">{t.mcp.tagGlobal}</Tag> : null}
            {server.auto_run ? (
              <Tag color="gold">{t.mcp.tagAutoRun}</Tag>
            ) : (
              <Tag color="blue">{t.mcp.tagAsksFirst}</Tag>
            )}
          </div>
        }
      />
      <div className="skill-settings-cols">
        <div className="mcp-settings-main">
          <Card>
            <div className="mcp-card-head">
              <div>
                <h3 className="skill-card-title">{t.mcp.settings.connection}</h3>
                <p className="skill-card-sub">{t.mcp.settings.connectionSub}</p>
              </div>
              <Button loading={testing} onClick={() => void testConnection()}>
                {t.mcp.settings.testConnection}
              </Button>
            </div>
            <div className="mcp-field">
              <label className="mcp-field-label" htmlFor="mcp-name">
                {t.mcp.settings.name}
              </label>
              <Input
                id="mcp-name"
                value={name}
                onChange={(event) => setName(event.target.value)}
              />
              <p className="mcp-field-hint">{t.mcp.settings.nameHelp}</p>
            </div>
            <div className="mcp-field">
              <label className="mcp-field-label" htmlFor="mcp-description">
                {t.mcp.settings.description}
              </label>
              <Input
                id="mcp-description"
                value={description}
                onChange={(event) => setDescription(event.target.value)}
              />
            </div>
            <div className="mcp-field">
              <label className="mcp-field-label" htmlFor="mcp-url">
                {t.mcp.settings.url}
              </label>
              <Input
                id="mcp-url"
                className="mcp-input-mono"
                value={url}
                onChange={(event) => setUrl(event.target.value)}
              />
            </div>
            <div className="mcp-field">
              <div className="mcp-field-head">
                <span className="mcp-field-label">{t.mcp.settings.headers}</span>
                <Button size="small" type="dashed" icon={<PlusOutlined />} onClick={addRow}>
                  {t.mcp.addHeader}
                </Button>
              </div>
              {headers.map((row) =>
                row.kind === 'stored' ? (
                  <div className="mcp-header-row" key={row.key}>
                    <Input
                      className="mcp-input-mono"
                      value={row.name}
                      readOnly
                      aria-label={t.mcp.headerName}
                    />
                    {row.replacing ? (
                      <Input
                        aria-label={t.mcp.settings.replaceValueAria(row.name)}
                        placeholder={t.mcp.settings.newHeaderValue}
                        value={row.value}
                        onChange={(event) => setStoredValue(row.key, event.target.value)}
                      />
                    ) : (
                      <div className="mcp-secret">
                        <span className="mcp-secret-hint">{row.hint}</span>
                        <Button size="small" onClick={() => startReplace(row.key)}>
                          {t.mcp.settings.replace}
                        </Button>
                      </div>
                    )}
                    <Button
                      size="small"
                      aria-label={t.mcp.settings.removeHeaderFor(row.name)}
                      onClick={() => removeRow(row.key)}
                    >
                      {t.mcp.removeHeader}
                    </Button>
                  </div>
                ) : (
                  <div className="mcp-header-row mcp-header-row-add" key={row.key}>
                    <Input
                      aria-label={t.mcp.settings.newHeaderName}
                      placeholder={t.mcp.settings.newHeaderName}
                      value={row.name}
                      onChange={(event) => updateNewRow(row.key, 'name', event.target.value)}
                    />
                    <Input
                      aria-label={t.mcp.settings.newHeaderValue}
                      placeholder={t.mcp.settings.newHeaderValue}
                      value={row.value}
                      onChange={(event) => updateNewRow(row.key, 'value', event.target.value)}
                    />
                    <Button size="small" onClick={() => removeRow(row.key)}>
                      {t.mcp.removeHeader}
                    </Button>
                  </div>
                ),
              )}
              <p className="mcp-field-hint">{t.mcp.settings.headersHelp}</p>
            </div>
            {testError ? (
              <Alert type="error" showIcon message={testError} className="mcp-test-error" />
            ) : null}
            {testTools ? (
              <div className="mcp-test-result">
                <div className="mcp-test-result-head">
                  ✓ {t.mcp.settings.testConnected(testTools.length)}
                </div>
                {testTools.length === 0 ? (
                  <div className="mcp-tool-desc">{t.mcp.settings.noTools}</div>
                ) : (
                  testTools.map((tool) => (
                    <div className="mcp-test-tool" key={tool.provider_name}>
                      <div className="mcp-tool-name">
                        {tool.name}{' '}
                        <Tag
                          color={tool.read_only ? 'green' : undefined}
                          className="mcp-tool-tag"
                        >
                          {tool.read_only ? t.mcp.readOnlyTag : t.mcp.noReadOnlyHintTag}
                        </Tag>
                      </div>
                      <div className="mcp-tool-desc">{tool.description}</div>
                    </div>
                  ))
                )}
              </div>
            ) : null}
            {saveError ? (
              <Alert type="error" showIcon message={saveError} className="mcp-save-error" />
            ) : null}
            <div className="mcp-save-row">
              <Button type="primary" loading={saving} onClick={() => void save()}>
                {t.mcp.settings.saveChanges}
              </Button>
            </div>
          </Card>
          <Card>
            <div className="mcp-card-head">
              <div>
                <h3 className="skill-card-title">{t.mcp.settings.toolsDiscovered}</h3>
                <p className="skill-card-sub">{t.mcp.settings.toolsDiscoveredSub}</p>
              </div>
              <Button loading={refreshing} onClick={() => void refresh()}>
                {t.mcp.settings.refreshTools}
              </Button>
            </div>
            <Table<AdminMCPTool>
              className="mcp-tools-table"
              rowKey="provider_name"
              size="small"
              pagination={false}
              dataSource={server.tools ?? []}
              locale={{ emptyText: t.mcp.settings.noTools }}
              columns={[
                {
                  title: t.mcp.settings.colTool,
                  key: 'tool',
                  render: (_: unknown, tool: AdminMCPTool) => (
                    <span className="mcp-tool-name">{tool.name}</span>
                  ),
                },
                {
                  title: t.mcp.settings.colDescription,
                  key: 'description',
                  render: (_: unknown, tool: AdminMCPTool) => tool.description,
                },
                {
                  title: t.mcp.settings.colAccess,
                  key: 'access',
                  render: (_: unknown, tool: AdminMCPTool) => (
                    <Tag color={tool.read_only ? 'green' : undefined}>
                      {tool.read_only ? t.mcp.readOnlyTag : t.mcp.noReadOnlyHintTag}
                    </Tag>
                  ),
                },
              ]}
            />
          </Card>
        </div>
        <div className="skill-settings-side">
          <Card>
            <h3 className="skill-card-title">{t.mcp.settings.availability}</h3>
            <p className="skill-card-sub">{t.mcp.settings.availabilitySub}</p>
            {settingsError ? (
              <Alert
                type="error"
                showIcon
                message={settingsError}
                className="skill-settings-error"
              />
            ) : null}
            <div className="skill-setting-block">
              <div className="skill-setting-top">
                <span className="skill-setting-label">{t.mcp.settings.enabled}</span>
                <Switch
                  checked={server.enabled}
                  aria-label={t.mcp.toggleEnabled(server.name)}
                  onChange={(checked) => void updateSetting({ enabled: checked })}
                />
              </div>
              <div className="skill-setting-help">{t.mcp.settings.enabledHelp}</div>
            </div>
            <div className="skill-setting-block">
              <div className="skill-setting-top">
                <span className="skill-setting-label">{t.mcp.settings.global}</span>
                <Switch
                  checked={server.global}
                  aria-label={t.mcp.toggleGlobal(server.name)}
                  onChange={(checked) => void updateSetting({ global: checked })}
                />
              </div>
              <div className="skill-setting-help">{t.mcp.settings.globalHelp}</div>
              <div className="skill-override-note">
                <span className="skill-override-label">{t.mcp.settings.overrides}</span>
                {server.overrides.length === 0 ? (
                  <span>{t.mcp.settings.noOverrides}</span>
                ) : (
                  server.overrides.map((override) => (
                    <span key={override.id}>
                      {override.included
                        ? t.mcp.overridePicked(override.name)
                        : t.mcp.overrideOff(override.name)}
                    </span>
                  ))
                )}
                <span className="muted">{t.mcp.settings.overridesHint}</span>
              </div>
            </div>
            <div className="skill-setting-block">
              <span className="skill-setting-label">{t.mcp.settings.toolCalls}</span>
              <Radio.Group
                className="mcp-radio-group mcp-radio-group-settings"
                value={server.auto_run ? 'auto' : 'ask'}
                onChange={(event) =>
                  void updateSetting({ auto_run: event.target.value === 'auto' })
                }
              >
                <Radio value="ask">
                  <span className="mcp-radio-name">{t.mcp.toolCallsAsk}</span>
                  <span className="mcp-radio-help">{t.mcp.settings.toolCallsAskHelp}</span>
                </Radio>
                <Radio value="auto">
                  <span className="mcp-radio-name">{t.mcp.toolCallsAuto}</span>
                  <span className="mcp-radio-help">{t.mcp.settings.toolCallsAutoHelp}</span>
                </Radio>
              </Radio.Group>
              {server.auto_run ? (
                <div className="mcp-warn-note">{t.mcp.settings.autoRunWarning}</div>
              ) : null}
            </div>
          </Card>
          <Card className="skill-delete-card">
            <div className="skill-delete-row">
              <div>
                <div className="skill-setting-label skill-danger-text">
                  {t.mcp.settings.deleteTitle}
                </div>
                <div className="skill-setting-help">{t.mcp.settings.deleteDescription}</div>
              </div>
              <Popconfirm
                title={t.mcp.deleteTitle(server.name)}
                description={t.mcp.deleteDescription}
                okText={t.common.delete}
                cancelText={t.common.cancel}
                okButtonProps={{ danger: true }}
                onConfirm={() => void remove()}
              >
                <Button danger>{t.mcp.settings.deleteButton}</Button>
              </Popconfirm>
            </div>
          </Card>
        </div>
      </div>
    </>
  );
}
