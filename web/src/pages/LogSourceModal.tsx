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
    setError(err instanceof Error ? err.message : 'request failed');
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
      message.success('Log source saved.');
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
      message.success('Log source removed.');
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
      () => message.success('Manifest copied.'),
      () => message.error('Could not copy the manifest.'),
    );
  };

  const configured = loaded?.configured === true;
  const manifest = accessMode === 'api_proxy' ? loaded?.log_reader_manifest ?? '' : '';
  const hasSecret = loaded?.has_secret === true;
  const secretHint = loaded?.secret_hint;

  return (
    <Modal
      title={cluster ? `Configure logs: ${cluster.name}` : 'Configure logs'}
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
                title="Remove log source"
                description="Log search turns off for this cluster. The stored source and its secret are deleted."
                okText="Delete"
                okButtonProps={{ danger: true }}
                onConfirm={() => void remove()}
              >
                <Button danger loading={deleting}>
                  Delete
                </Button>
              </Popconfirm>
            ) : null}
            {loaded?.updated_at ? (
              <Typography.Text type="secondary" className="small">
                Last saved {new Date(loaded.updated_at).toLocaleString()}
              </Typography.Text>
            ) : null}
          </div>
          <Space>
            <Button onClick={onClose}>Cancel</Button>
            <Button loading={testing} onClick={() => void runTest()}>
              Test connection
            </Button>
            <Button type="primary" loading={saving} onClick={() => void submit()}>
              Save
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
            ? 'Log search is on for this cluster.'
            : 'Log search is off for this cluster.'
        }
      />

      <Spin spinning={loading}>
        <Form form={form} layout="vertical" requiredMark={false}>
          <Form.Item label="Enabled" name="enabled" valuePropName="checked">
            <Switch aria-label="Enabled" />
          </Form.Item>
          <Form.Item
            label="Access mode"
            name="access_mode"
            extra="The kube-apiserver service proxy reaches an in-cluster Service; a direct source must be reachable from the portal."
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
              <Radio.Button value="api_proxy">API proxy</Radio.Button>
              <Radio.Button value="direct">Direct</Radio.Button>
            </Radio.Group>
          </Form.Item>
          <Form.Item
            label="URL"
            name="url"
            extra={
              accessMode === 'api_proxy'
                ? 'Use http://<service>.<namespace>.svc:<port>'
                : 'Use an address the portal can reach'
            }
            rules={[
              { required: true, message: 'Enter the log store URL' },
              {
                validator: async (_rule, value: string) => {
                  const text = (value ?? '').trim();
                  if (!text) return;
                  if (accessMode === 'api_proxy') {
                    if (!/^http:\/\/[^/.:]+\.[^/.:]+\.svc:\d+\/?$/.test(text)) {
                      throw new Error('Use http://<service>.<namespace>.svc:<port>');
                    }
                    return;
                  }
                  if (!/^https?:\/\/[^/]+\/?$/.test(text)) {
                    throw new Error('Use an http or https URL with a host');
                  }
                  if (authType !== 'none' && !/^https:\/\//.test(text)) {
                    throw new Error('Basic auth and API key require an https URL');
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
            label="Index pattern"
            name="index_pattern"
            extra="The adapter adds the wildcard pattern to every count and search."
            rules={[
              { required: true, message: 'Enter an index pattern' },
              {
                pattern: /^[A-Za-z0-9_.*,@-]+$/,
                message: 'Use index characters such as logstash-* or app-2026.12',
              },
            ]}
          >
            <Input placeholder={DEFAULT_INDEX_PATTERN} />
          </Form.Item>

          {accessMode === 'direct' ? (
            <>
              <Form.Item
                label="Auth type"
                name="auth_type"
                extra="Basic auth and API key secrets are stored encrypted and never returned."
              >
                <Select
                  options={[
                    { value: 'none', label: 'None' },
                    { value: 'basic', label: 'Basic auth' },
                    { value: 'api_key', label: 'API key' },
                  ]}
                />
              </Form.Item>
              <Form.Item
                label="Username"
                name="username"
                rules={
                  authType === 'basic'
                    ? [{ required: true, message: 'Basic auth requires a username' }]
                    : []
                }
              >
                <Input autoComplete="off" placeholder="elastic" />
              </Form.Item>
              <Form.Item label="Secret" name="secret">
                <Input.Password
                  autoComplete="new-password"
                  placeholder={
                    hasSecret
                      ? `A secret is stored${secretHint ? ` (${secretHint})` : ''}; leave blank to keep it.`
                      : authType === 'none'
                        ? 'Not used with auth type none.'
                        : 'Required for basic auth or API key.'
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
                label: 'Advanced',
                forceRender: true,
                children: (
                  <>
                    {accessMode === 'direct' ? (
                      <Form.Item
                        label="CA PEM (optional)"
                        name="ca_pem"
                        extra="Add a private CA when the log store's certificate is not signed by a public authority."
                      >
                        <Input.TextArea rows={3} />
                      </Form.Item>
                    ) : null}
                    <Form.Item
                      label="Field map (JSON, optional)"
                      name="field_map"
                      extra="Override how the adapter maps document fields. Leave blank to use the defaults below."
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
                              throw new Error('Enter a JSON object, or leave blank for the defaults');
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
                    : 'Connection works.'
                }
                description={
                  <Space size="large">
                    <span>
                      Status: <strong>{testResult.status || 'unknown'}</strong>
                    </span>
                    <span>
                      <strong>{testResult.indices ?? 0}</strong> matching indices
                    </span>
                  </Space>
                }
              />
            ) : (
              <Alert
                className="modal-alert"
                type="error"
                showIcon
                message={`Test failed: ${testResult.error ?? 'the log store rejected the request'}`}
              />
            )
          ) : null}

          {manifest ? (
            <div>
              <div className="script-heading">
                <strong>Log-reader manifest</strong>
                <Button size="small" onClick={copyManifest}>
                  Copy
                </Button>
              </div>
              <Typography.Paragraph type="secondary" className="small">
                Apply this Role and RoleBinding in the log store namespace for older bootstraps.
              </Typography.Paragraph>
              <pre className="kubeconfig-preview log-manifest-preview">{manifest}</pre>
            </div>
          ) : null}

        </Form>
      </Spin>
    </Modal>
  );
}
