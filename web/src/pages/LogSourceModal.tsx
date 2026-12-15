import { useEffect, useState } from 'react';
import {
  Alert,
  Button,
  Collapse,
  Modal,
  Form,
  Input,
  Popconfirm,
  Radio,
  Select,
  Space,
  Spin,
  Switch,
  Typography,
  message,
} from 'antd';
import {
  ApiError,
  copyText,
  deleteLogSource,
  fetchLogSource,
  saveLogSource,
  testLogSource,
  type Cluster,
  type LogSourceDTO,
  type LogSourceInput,
  type LogSourceTestResult,
} from '../api';
import { useLanguage, useT } from '../i18n';

const DEFAULT_INDEX_PATTERN = 'logstash-*';

/** The conventional in-cluster Elasticsearch address the bootstrap script expects. */
const DEFAULT_LOG_URL = 'http://elasticsearch.logging.svc:9200';

/** The adapter's default field map, shown in the Advanced panel. */
const DEFAULT_FIELD_MAP: Record<string, string> = {
  time: '@timestamp',
  message: 'log',
  namespace: 'namespace',
  namespace_keyword: 'namespace.keyword',
  app: 'app',
  app_keyword: 'app.keyword',
  level: 'level',
  pod: 'kubernetes.pod_name',
  container: 'kubernetes.container_name',
  host: 'kubernetes.host',
};

const DEFAULT_FIELD_MAP_PLACEHOLDER = JSON.stringify(DEFAULT_FIELD_MAP, null, 2);

interface LogSourceFormValues {
  enabled: boolean;
  access_mode: 'api_proxy' | 'direct';
  url: string;
  index_pattern: string;
  auth_type: 'none' | 'basic' | 'api_key';
  username: string;
  secret: string;
  ca_pem: string;
  field_map: string;
}

interface LogSourceModalProps {
  /** The cluster whose source is edited; null keeps the modal closed. */
  cluster: Cluster | null;
  onClose: () => void;
  onSessionExpired: () => void;
  onSaved?: () => void;
}

/** The stored overrides as editable JSON; blank means "use the defaults". */
function fieldMapText(fieldMap: Record<string, string> | null | undefined): string {
  if (!fieldMap) return '';
  const entries = Object.entries(fieldMap).filter(([, value]) => value !== '');
  if (entries.length === 0) return '';
  return JSON.stringify(Object.fromEntries(entries), null, 2);
}

/**
 * The backend names the cluster in the route, so its response omits cluster_id, and an
 * unconfigured source is just {configured: false}. Normalise the reply before rendering.
 */
function normaliseSource(clusterId: string, source: LogSourceDTO): LogSourceDTO {
  const accessMode = source.access_mode === 'direct' ? 'direct' : 'api_proxy';
  return {
    cluster_id: clusterId,
    configured: source.configured === true,
    enabled: source.enabled ?? true,
    kind: source.kind || 'elasticsearch',
    access_mode: accessMode,
    // A new api_proxy source starts at the conventional address; direct mode has no
    // sensible default and must be entered by the administrator.
    url: source.url || (accessMode === 'api_proxy' ? DEFAULT_LOG_URL : ''),
    index_pattern: source.index_pattern || DEFAULT_INDEX_PATTERN,
    auth_type:
      source.auth_type === 'basic' || source.auth_type === 'api_key'
        ? source.auth_type
        : 'none',
    username: source.username || '',
    has_secret: source.has_secret === true,
    secret_hint: source.secret_hint,
    ca_pem: source.ca_pem || '',
    field_map: source.field_map ?? {},
    updated_at: source.updated_at || '',
    log_reader_manifest: source.log_reader_manifest,
  };
}

function toFormValues(source: LogSourceDTO): LogSourceFormValues {
  return {
    enabled: source.enabled,
    access_mode: source.access_mode === 'direct' ? 'direct' : 'api_proxy',
    url: source.url,
    index_pattern: source.index_pattern || DEFAULT_INDEX_PATTERN,
    auth_type: source.auth_type === 'basic' || source.auth_type === 'api_key' ? source.auth_type : 'none',
    username: source.username,
    secret: '',
    ca_pem: source.ca_pem,
    field_map: fieldMapText(source.field_map),
  };
}

/**
 * The admin write body. An api_proxy source carries no credentials and no CA, and blank
 * advanced fields are omitted so the backend keeps its defaults.
 */
function buildPayload(values: LogSourceFormValues): LogSourceInput {
  const mode = values.access_mode === 'direct' ? 'direct' : 'api_proxy';
  const authType = mode === 'api_proxy' ? 'none' : values.auth_type || 'none';
  const payload: LogSourceInput = {
    access_mode: mode,
    url: (values.url ?? '').trim(),
    index_pattern: (values.index_pattern ?? '').trim() || DEFAULT_INDEX_PATTERN,
    auth_type: authType,
    enabled: values.enabled !== false,
  };
  if (mode === 'direct') {
    const username = (values.username ?? '').trim();
    if (authType === 'basic' && username) payload.username = username;
    if (authType !== 'none' && values.secret) payload.secret = values.secret;
    const caPem = (values.ca_pem ?? '').trim();
    if (caPem) payload.ca_pem = caPem;
  }
  const fieldMap = (values.field_map ?? '').trim();
  if (fieldMap) payload.field_map = JSON.parse(fieldMap) as Record<string, string>;
  return payload;
}

/**
 * The per-cluster log-source form. It fetches the stored source on open, tests the
 * unsaved form values, and never receives the stored secret: a blank secret field keeps
 * the stored one, exactly like the save endpoint's rule.
 */
export default function LogSourceModal({
  cluster,
  onClose,
  onSessionExpired,
  onSaved,
}: LogSourceModalProps) {
  const t = useT();
  const { language } = useLanguage();
  const [form] = Form.useForm<LogSourceFormValues>();
  const [loaded, setLoaded] = useState<LogSourceDTO | null>(null);
  const [loading, setLoading] = useState(false);
  const [saving, setSaving] = useState(false);
  const [testing, setTesting] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState('');
  const [testResult, setTestResult] = useState<LogSourceTestResult | null>(null);

  const open = Boolean(cluster);
  const clusterId = cluster?.id ?? '';
  const accessMode = Form.useWatch('access_mode', form) ?? 'api_proxy';
  const authType = Form.useWatch('auth_type', form) ?? 'none';

  const handleError = (err: unknown) => {
    if (err instanceof ApiError && err.status === 401) {
      onSessionExpired();
      return;
    }
    setError(err instanceof Error ? err.message : t.common.requestFailed);
  };

  // Load once per open. A stale reply must not overwrite a newer modal.
  useEffect(() => {
    if (!open || !clusterId) return;
    let cancelled = false;
    setLoading(true);
    setError('');
    setTestResult(null);
    const initial = normaliseSource(clusterId, { configured: false } as LogSourceDTO);
    setLoaded(initial);
    form.resetFields();
    form.setFieldsValue(toFormValues(initial));
    void (async () => {
      try {
        const fetched = normaliseSource(clusterId, await fetchLogSource(clusterId));
        if (cancelled) return;
        setLoaded(fetched);
        form.setFieldsValue(toFormValues(fetched));
      } catch (err) {
        if (cancelled) return;
        handleError(err);
      } finally {
        if (!cancelled) setLoading(false);
      }
    })();
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, clusterId, form]);

  const submit = async () => {
    if (!cluster) return;
    let payload: LogSourceInput;
    try {
      payload = buildPayload(await form.validateFields());
    } catch {
      return; // The form shows its own validation errors.
    }
    setSaving(true);
    setError('');
    setTestResult(null);
    try {
      const saved = normaliseSource(cluster.id, await saveLogSource(cluster.id, payload));
      setLoaded(saved);
      form.setFieldsValue(toFormValues(saved));
      message.success(t.logSource.saved);
      onSaved?.();
    } catch (err) {
      handleError(err);
    } finally {
      setSaving(false);
    }
  };

  const runTest = async () => {
    if (!cluster) return;
    let payload: LogSourceInput;
    try {
      payload = buildPayload(await form.validateFields());
    } catch {
      return;
    }
    setTesting(true);
    setError('');
    setTestResult(null);
    try {
      setTestResult(await testLogSource(cluster.id, payload));
    } catch (err) {
      handleError(err);
    } finally {
      setTesting(false);
    }
  };

  const remove = async () => {
    if (!cluster) return;
    setDeleting(true);
    setError('');
    setTestResult(null);
    try {
      await deleteLogSource(cluster.id);
      const cleared = normaliseSource(cluster.id, { configured: false } as LogSourceDTO);
      setLoaded(cleared);
      form.resetFields();
      form.setFieldsValue(toFormValues(cleared));
      message.success(t.logSource.removed);
      onSaved?.();
    } catch (err) {
      handleError(err);
    } finally {
      setDeleting(false);
    }
  };

  const copyManifest = () => {
    if (!loaded?.log_reader_manifest) return;
    void copyText(loaded.log_reader_manifest).then(
      () => message.success(t.logSource.manifestCopied),
      () => message.error(t.logSource.manifestCopyFailed),
    );
  };

  const configured = loaded?.configured === true;
  const manifest = accessMode === 'api_proxy' ? loaded?.log_reader_manifest ?? '' : '';
  const hasSecret = loaded?.has_secret === true;
  const secretHint = loaded?.secret_hint;

  return (
    <Modal
      title={t.logSource.title(cluster?.name ?? '')}
      open={open}
      onCancel={onClose}
      width={820}
      forceRender
      className="log-source-modal"
      style={{ top: 24 }}
      styles={{ body: { maxHeight: 'calc(100vh - 165px)', overflowY: 'auto' } }}
      footer={
        <div className="log-source-footer">
          <div className="log-source-footer-left">
            {configured ? (
              <Popconfirm
                title={t.logSource.removeTitle}
                description={t.logSource.removeDescription}
                okText={t.common.delete}
                okButtonProps={{ danger: true }}
                onConfirm={() => void remove()}
              >
                <Button danger loading={deleting}>
                  {t.common.delete}
                </Button>
              </Popconfirm>
            ) : null}
            {loaded?.updated_at ? (
              <Typography.Text type="secondary" className="small">
                {t.logSource.lastSaved(new Date(loaded.updated_at).toLocaleString(language))}
              </Typography.Text>
            ) : null}
          </div>
          <Space>
            <Button onClick={onClose}>{t.common.cancel}</Button>
            <Button loading={testing} onClick={() => void runTest()}>
              {t.logSource.testConnection}
            </Button>
            <Button type="primary" loading={saving} onClick={() => void submit()}>
              {t.common.save}
            </Button>
          </Space>
        </div>
      }
    >
      <Alert
        className="modal-alert"
        type={configured ? 'success' : 'info'}
        showIcon
        message={
          configured
            ? t.logSource.onAlert
            : t.logSource.offAlert
        }
      />

      <Spin spinning={loading}>
        <Form form={form} layout="vertical" requiredMark={false}>
          <Form.Item label={t.common.enabled} name="enabled" valuePropName="checked">
            <Switch aria-label={t.common.enabled} />
          </Form.Item>
          <Form.Item
            label={t.clusters.accessMode}
            name="access_mode"
            extra={t.logSource.accessModeExtra}
          >
            <Radio.Group
              optionType="button"
              onChange={(event) => {
                if (event.target.value === 'api_proxy') {
                  // Hidden credentials must not survive the switch and be submitted later.
                  form.setFieldsValue({
                    auth_type: 'none',
                    username: '',
                    secret: '',
                    ca_pem: '',
                  });
                }
                setTestResult(null);
              }}
            >
              <Radio.Button value="api_proxy">{t.logSource.apiProxy}</Radio.Button>
              <Radio.Button value="direct">{t.clusters.direct}</Radio.Button>
            </Radio.Group>
          </Form.Item>
          <Form.Item
            label={t.logSource.url}
            name="url"
            extra={
              accessMode === 'api_proxy'
                ? t.logSource.urlExtraProxy
                : t.logSource.urlExtraDirect
            }
            rules={[
              { required: true, message: t.logSource.urlRequired },
              {
                validator: async (_rule, value: string) => {
                  const text = (value ?? '').trim();
                  if (!text) return;
                  if (accessMode === 'api_proxy') {
                    if (!/^http:\/\/[^/.:]+\.[^/.:]+\.svc:\d+\/?$/.test(text)) {
                      throw new Error(t.logSource.urlProxyRule);
                    }
                    return;
                  }
                  if (!/^https?:\/\/[^/]+\/?$/.test(text)) {
                    throw new Error(t.logSource.urlRule);
                  }
                  if (authType !== 'none' && !/^https:\/\//.test(text)) {
                    throw new Error(t.logSource.httpsRule);
                  }
                },
              },
            ]}
          >
            <Input
              placeholder={
                accessMode === 'api_proxy' ? DEFAULT_LOG_URL : 'https://elasticsearch.example.com'
              }
            />
          </Form.Item>
          <Form.Item
            label={t.logSource.indexPattern}
            name="index_pattern"
            extra={t.logSource.indexPatternExtra}
            rules={[
              { required: true, message: t.logSource.indexPatternRequired },
              {
                pattern: /^[A-Za-z0-9_.*,@-]+$/,
                message: t.logSource.indexPatternRule,
              },
            ]}
          >
            <Input placeholder={DEFAULT_INDEX_PATTERN} />
          </Form.Item>

          {accessMode === 'direct' ? (
            <>
              <Form.Item
                label={t.logSource.authType}
                name="auth_type"
                extra={t.logSource.authTypeExtra}
              >
                <Select
                  options={[
                    { value: 'none', label: t.common.none },
                    { value: 'basic', label: t.logSource.basicAuth },
                    { value: 'api_key', label: t.logSource.apiKey },
                  ]}
                />
              </Form.Item>
              <Form.Item
                label={t.logSource.username}
                name="username"
                rules={
                  authType === 'basic'
                    ? [{ required: true, message: t.logSource.usernameRequired }]
                    : []
                }
              >
                <Input autoComplete="off" placeholder="elastic" />
              </Form.Item>
              <Form.Item label={t.logSource.secret} name="secret">
                <Input.Password
                  autoComplete="new-password"
                  placeholder={
                    hasSecret
                      ? t.logSource.secretStored(secretHint ?? '')
                      : authType === 'none'
                        ? t.logSource.secretUnused
                        : t.logSource.secretRequired
                  }
                />
              </Form.Item>
            </>
          ) : null}

          <Collapse
            ghost
            items={[
              {
                key: 'advanced',
                label: t.logSource.advanced,
                forceRender: true,
                children: (
                  <>
                    {accessMode === 'direct' ? (
                      <Form.Item
                        label={t.logSource.caPem}
                        name="ca_pem"
                        extra={t.logSource.caPemExtra}
                      >
                        <Input.TextArea rows={3} />
                      </Form.Item>
                    ) : null}
                    <Form.Item
                      label={t.logSource.fieldMap}
                      name="field_map"
                      extra={t.logSource.fieldMapExtra}
                      rules={[
                        {
                          validator: async (_rule, value: string) => {
                            const text = (value ?? '').trim();
                            if (!text) return;
                            try {
                              const parsed = JSON.parse(text) as unknown;
                              if (
                                parsed === null ||
                                typeof parsed !== 'object' ||
                                Array.isArray(parsed)
                              ) {
                                throw new Error('not an object');
                              }
                            } catch {
                              throw new Error(t.logSource.fieldMapInvalid);
                            }
                          },
                        },
                      ]}
                    >
                      <Input.TextArea
                        rows={6}
                        placeholder={DEFAULT_FIELD_MAP_PLACEHOLDER}
                      />
                    </Form.Item>
                  </>
                ),
              },
            ]}
          />

          {error ? (
            <Alert className="modal-alert" type="error" showIcon message={error} />
          ) : null}
          {testResult ? (
            testResult.ok ? (
              <Alert
                className="modal-alert"
                type="success"
                showIcon
                message={
                  testResult.product
                    ? `${testResult.product} ${testResult.version ?? ''}`.trim()
                    : t.logSource.connectionWorks
                }
                description={
                  <Space size="large">
                    <span>
                      {t.logSource.status} <strong>{testResult.status || t.logSource.unknown}</strong>
                    </span>
                    <span>
                      <strong>{testResult.indices ?? 0}</strong> {t.logSource.matchingIndices}
                    </span>
                  </Space>
                }
              />
            ) : (
              <Alert
                className="modal-alert"
                type="error"
                showIcon
                message={t.logSource.testFailed(testResult.error ?? t.logSource.defaultRejected)}
              />
            )
          ) : null}

          {manifest ? (
            <div>
              <div className="script-heading">
                <strong>{t.logSource.manifestTitle}</strong>
                <Button size="small" onClick={copyManifest}>
                  {t.common.copy}
                </Button>
              </div>
              <Typography.Paragraph type="secondary" className="small">
                {t.logSource.manifestHint}
              </Typography.Paragraph>
              <pre className="kubeconfig-preview log-manifest-preview">{manifest}</pre>
            </div>
          ) : null}

        </Form>
      </Spin>
    </Modal>
  );
}
