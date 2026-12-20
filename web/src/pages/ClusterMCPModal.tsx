import { useEffect, useState } from 'react';
import { Alert, Button, Checkbox, Modal, Spin, Switch, Tag, message } from 'antd';
import {
  ApiError,
  fetchAdminClusterMCPServers,
  saveAdminClusterMCPServers,
  type AdminClusterMCPServer,
} from '../api';
import { useT } from '../i18n';

interface ClusterMCPModalProps {
  cluster: { id: string; name: string } | null;
  onSessionExpired: () => void;
  onClose: () => void;
}

function trustTag(server: AdminClusterMCPServer, t: ReturnType<typeof useT>) {
  return server.auto_run ? (
    <Tag color="gold">{t.mcp.tagAutoRun}</Tag>
  ) : (
    <Tag color="blue">{t.mcp.tagAsksFirst}</Tag>
  );
}

function serverMeta(server: AdminClusterMCPServer, t: ReturnType<typeof useT>) {
  return (
    <div className="cluster-mcp-desc">
      <span className="cluster-mcp-tools">{t.mcp.toolsCount(server.tool_count)}</span>
      {server.description ? <> · {server.description}</> : null}
    </div>
  );
}

/** Per-cluster MCP server picker: global servers as switches, cluster servers as checkboxes. */
export default function ClusterMCPModal({
  cluster,
  onSessionExpired,
  onClose,
}: ClusterMCPModalProps) {
  const t = useT();
  const [servers, setServers] = useState<AdminClusterMCPServer[]>([]);
  const [choice, setChoice] = useState<Record<string, boolean>>({});
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState('');
  const [saveError, setSaveError] = useState('');
  const [saving, setSaving] = useState(false);

  useEffect(() => {
    if (!cluster) return;
    let cancelled = false;
    setLoading(true);
    setError('');
    setSaveError('');
    fetchAdminClusterMCPServers(cluster.id)
      .then((response) => {
        if (cancelled) return;
        setServers(response.servers ?? []);
        const next: Record<string, boolean> = {};
        for (const server of response.servers ?? []) next[server.id] = server.effective;
        setChoice(next);
      })
      .catch((err) => {
        if (cancelled) return;
        if (err instanceof ApiError && err.status === 401) {
          onSessionExpired();
          return;
        }
        setError(err instanceof Error ? err.message : t.clusters.configureMcpLoadFailed);
      })
      .finally(() => {
        if (!cancelled) setLoading(false);
      });
    return () => {
      cancelled = true;
    };
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [cluster?.id]);

  const save = async () => {
    if (!cluster) return;
    setSaving(true);
    setSaveError('');
    try {
      const choices = servers
        .filter((server) => server.enabled)
        .map((server) => ({ id: server.id, included: Boolean(choice[server.id]) }));
      await saveAdminClusterMCPServers(cluster.id, choices);
      message.success(t.clusters.configureMcpSaved);
      onClose();
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setSaveError(err instanceof Error ? err.message : t.clusters.configureMcpSaveFailed);
    } finally {
      setSaving(false);
    }
  };

  const globalServers = servers.filter((server) => server.global);
  const clusterServers = servers.filter((server) => !server.global);
  const enabledCount = servers.filter((server) => server.enabled && choice[server.id]).length;
  const hasEnabled = servers.some((server) => server.enabled);

  return (
    <Modal
      open={cluster !== null}
      onCancel={onClose}
      width={680}
      destroyOnClose
      title={t.clusters.configureMcpTitle(cluster?.name ?? '')}
      footer={
        <div className="cluster-mcp-footer">
          <span className="muted">
            {cluster ? t.clusters.configureMcpCount(enabledCount, cluster.name) : ''}
          </span>
          <div className="cluster-mcp-footer-buttons">
            <Button onClick={onClose}>{t.common.cancel}</Button>
            <Button type="primary" loading={saving} onClick={() => void save()}>
              {t.common.save}
            </Button>
          </div>
        </div>
      }
    >
      <p className="cluster-mcp-sub">{t.clusters.configureMcpSub}</p>
      {loading ? (
        <div className="centered-loading">
          <Spin />
        </div>
      ) : error ? (
        <Alert type="error" showIcon message={error} />
      ) : (
        <>
          {saveError ? (
            <Alert type="error" showIcon message={saveError} className="cluster-mcp-error" />
          ) : null}
          {!hasEnabled ? (
            <Alert type="info" showIcon message={t.clusters.configureMcpEmpty} />
          ) : (
            <>
              <div className="cluster-mcp-group">
                <div className="cluster-mcp-group-head">
                  <span className="cluster-mcp-group-title">
                    {t.clusters.configureMcpGlobal}
                  </span>
                  <span className="cluster-mcp-group-hint">
                    {t.clusters.configureMcpGlobalHint}
                  </span>
                </div>
                {globalServers.map((server) => (
                  <div
                    key={server.id}
                    className={`cluster-mcp-row${server.enabled ? '' : ' disabled'}`}
                  >
                    <div className="cluster-mcp-main">
                      <div className="cluster-mcp-name">
                        {server.name} {trustTag(server, t)}
                        {!server.enabled ? <Tag>{t.mcp.tagDisabled}</Tag> : null}
                      </div>
                      {serverMeta(server, t)}
                    </div>
                    <Switch
                      size="small"
                      aria-label={server.name}
                      checked={server.enabled && Boolean(choice[server.id])}
                      disabled={!server.enabled}
                      onChange={(checked) =>
                        setChoice((current) => ({ ...current, [server.id]: checked }))
                      }
                    />
                  </div>
                ))}
              </div>
              <div className="cluster-mcp-group">
                <div className="cluster-mcp-group-head">
                  <span className="cluster-mcp-group-title">
                    {t.clusters.configureMcpCluster}
                  </span>
                  <span className="cluster-mcp-group-hint">
                    {cluster ? t.clusters.configureMcpClusterHint(cluster.name) : ''}
                  </span>
                </div>
                {clusterServers.map((server) => (
                  <div
                    key={server.id}
                    className={`cluster-mcp-row${server.enabled ? '' : ' disabled'}`}
                  >
                    <Checkbox
                      aria-label={server.name}
                      checked={server.enabled && Boolean(choice[server.id])}
                      disabled={!server.enabled}
                      onChange={(event) =>
                        setChoice((current) => ({
                          ...current,
                          [server.id]: event.target.checked,
                        }))
                      }
                    />
                    <div className="cluster-mcp-main">
                      <div className="cluster-mcp-name">
                        {server.name} {trustTag(server, t)}
                        {!server.enabled ? <Tag>{t.mcp.tagDisabled}</Tag> : null}
                      </div>
                      {serverMeta(server, t)}
                    </div>
                  </div>
                ))}
              </div>
            </>
          )}
        </>
      )}
    </Modal>
  );
}
