import { useEffect, useState } from 'react';
import { Alert, Button, Checkbox, Modal, Spin, Switch, Tag, message } from 'antd';
import {
  ApiError,
  fetchAdminClusterSkills,
  saveAdminClusterSkills,
  type AdminClusterSkill,
} from '../api';
import { useT } from '../i18n';

interface ClusterSkillsModalProps {
  cluster: { id: string; name: string } | null;
  onSessionExpired: () => void;
  onClose: () => void;
}

/** Per-cluster skill picker: global skills as switches, cluster skills as checkboxes. */
export default function ClusterSkillsModal({
  cluster,
  onSessionExpired,
  onClose,
}: ClusterSkillsModalProps) {
  const t = useT();
  const [skills, setSkills] = useState<AdminClusterSkill[]>([]);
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
    fetchAdminClusterSkills(cluster.id)
      .then((response) => {
        if (cancelled) return;
        setSkills(response.skills ?? []);
        const next: Record<string, boolean> = {};
        for (const skill of response.skills ?? []) next[skill.id] = skill.effective;
        setChoice(next);
      })
      .catch((err) => {
        if (cancelled) return;
        if (err instanceof ApiError && err.status === 401) {
          onSessionExpired();
          return;
        }
        setError(err instanceof Error ? err.message : t.clusters.configureSkillsLoadFailed);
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
      const choices = skills
        .filter((skill) => skill.enabled)
        .map((skill) => ({ skill_id: skill.id, enabled: Boolean(choice[skill.id]) }));
      await saveAdminClusterSkills(cluster.id, choices);
      message.success(t.clusters.configureSkillsSaved);
      onClose();
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setSaveError(err instanceof Error ? err.message : t.clusters.configureSkillsSaveFailed);
    } finally {
      setSaving(false);
    }
  };

  const globalSkills = skills.filter((skill) => skill.global);
  const clusterSkills = skills.filter((skill) => !skill.global);
  const enabledCount = skills.filter((skill) => skill.enabled && choice[skill.id]).length;
  const hasEnabled = skills.some((skill) => skill.enabled);

  return (
    <Modal
      open={cluster !== null}
      onCancel={onClose}
      width={680}
      destroyOnClose
      title={t.clusters.configureSkillsTitle(cluster?.name ?? '')}
      footer={
        <div className="cluster-skills-footer">
          <span className="muted">
            {cluster
              ? t.clusters.configureSkillsCount(enabledCount, cluster.name)
              : ''}
          </span>
          <div className="cluster-skills-footer-buttons">
            <Button onClick={onClose}>{t.common.cancel}</Button>
            <Button type="primary" loading={saving} onClick={() => void save()}>
              {t.common.save}
            </Button>
          </div>
        </div>
      }
    >
      <p className="cluster-skills-sub">{t.clusters.configureSkillsSub}</p>
      {loading ? (
        <div className="centered-loading">
          <Spin />
        </div>
      ) : error ? (
        <Alert type="error" showIcon message={error} />
      ) : (
        <>
          {saveError ? (
            <Alert type="error" showIcon message={saveError} className="cluster-skills-error" />
          ) : null}
          {!hasEnabled ? (
            <Alert type="info" showIcon message={t.clusters.configureSkillsEmpty} />
          ) : (
            <>
              <div className="cluster-skills-group">
                <div className="cluster-skills-group-head">
                  <span className="cluster-skills-group-title">
                    {t.clusters.configureSkillsGlobal}
                  </span>
                  <span className="cluster-skills-group-hint">
                    {t.clusters.configureSkillsGlobalHint}
                  </span>
                </div>
                {globalSkills.map((skill) => (
                  <div
                    key={skill.id}
                    className={`cluster-skills-row${skill.enabled ? '' : ' disabled'}`}
                  >
                    <div className="cluster-skills-main">
                      <div className="cluster-skills-name">
                        {skill.name} <Tag color="blue">{t.skills.globalTag}</Tag>
                        {!skill.enabled ? <Tag>{t.skills.disabledLabel}</Tag> : null}
                      </div>
                      <div className="cluster-skills-desc">{skill.description}</div>
                    </div>
                    <Switch
                      size="small"
                      aria-label={skill.name}
                      checked={skill.enabled && Boolean(choice[skill.id])}
                      disabled={!skill.enabled}
                      onChange={(checked) =>
                        setChoice((current) => ({ ...current, [skill.id]: checked }))
                      }
                    />
                  </div>
                ))}
              </div>
              <div className="cluster-skills-group">
                <div className="cluster-skills-group-head">
                  <span className="cluster-skills-group-title">
                    {t.clusters.configureSkillsCluster}
                  </span>
                  <span className="cluster-skills-group-hint">
                    {t.clusters.configureSkillsClusterHint}
                  </span>
                </div>
                {clusterSkills.map((skill) => (
                  <div
                    key={skill.id}
                    className={`cluster-skills-row${skill.enabled ? '' : ' disabled'}`}
                  >
                    <Checkbox
                      aria-label={skill.name}
                      checked={skill.enabled && Boolean(choice[skill.id])}
                      disabled={!skill.enabled}
                      onChange={(event) =>
                        setChoice((current) => ({
                          ...current,
                          [skill.id]: event.target.checked,
                        }))
                      }
                    />
                    <div className="cluster-skills-main">
                      <div className="cluster-skills-name">
                        {skill.name}{' '}
                        {!skill.enabled ? <Tag>{t.skills.disabledLabel}</Tag> : null}
                      </div>
                      <div className="cluster-skills-desc">{skill.description}</div>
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
