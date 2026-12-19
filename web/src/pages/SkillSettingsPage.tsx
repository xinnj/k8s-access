import { useCallback, useEffect, useState } from 'react';
import { Alert, Button, Card, Popconfirm, Space, Spin, Switch, message } from 'antd';
import {
  ApiError,
  deleteAdminSkill,
  fetchAdminSkill,
  replaceAdminSkill,
  updateAdminSkillSettings,
  type AdminSkill,
  type SkillUploadInput,
} from '../api';
import PageHeader from '../components/PageHeader';
import { useT } from '../i18n';
import SkillUploadModal from './SkillUploadModal';

interface SkillSettingsPageProps {
  skillId: string;
  onSessionExpired: () => void;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  return `${(bytes / 1024).toFixed(1)} KB`;
}

/** One skill's page: content on the left, availability and delete on the right. */
export default function SkillSettingsPage({ skillId, onSessionExpired }: SkillSettingsPageProps) {
  const t = useT();
  const [skill, setSkill] = useState<AdminSkill | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [settingsError, setSettingsError] = useState('');
  const [replaceOpen, setReplaceOpen] = useState(false);

  const load = useCallback(async () => {
    try {
      const response = await fetchAdminSkill(skillId);
      setSkill(response.skill);
      setError('');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setError(err instanceof Error ? err.message : t.skills.settings.loadFailed);
    } finally {
      setLoading(false);
    }
    // Load once; a language switch must not refetch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [skillId, onSessionExpired]);

  useEffect(() => {
    void load();
  }, [load]);

  const updateSetting = async (field: 'enabled' | 'global', next: boolean) => {
    if (!skill) return;
    const enabled = field === 'enabled' ? next : skill.enabled;
    const global = field === 'global' ? next : skill.global;
    try {
      const response = await updateAdminSkillSettings(skill.id, enabled, global);
      setSkill((current) =>
        current ? { ...current, ...response.skill, files: current.files } : response.skill,
      );
      setSettingsError('');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setSettingsError(err instanceof Error ? err.message : t.skills.settings.saveFailed);
    }
  };

  const replace = async (input: SkillUploadInput) => {
    if (!skill) return;
    try {
      await replaceAdminSkill(skill.id, input);
      const detail = await fetchAdminSkill(skill.id);
      setSkill(detail.skill);
      message.success(t.skills.replaced);
      setReplaceOpen(false);
    } catch (err) {
      throw err instanceof Error ? err : new Error(t.skills.settings.replaceFailed);
    }
  };

  const remove = async () => {
    if (!skill) return;
    try {
      await deleteAdminSkill(skill.id);
      message.success(t.skills.deleted);
      window.location.hash = '#/settings/skills';
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      message.error(err instanceof Error ? err.message : t.skills.saveFailed);
    }
  };

  if (loading) {
    return (
      <div className="centered-loading">
        <Spin />
      </div>
    );
  }
  if (error || !skill) {
    return <Alert type="error" showIcon message={error || t.skills.settings.loadFailed} />;
  }

  const skillFile = skill.files.find((file) => file.path === 'SKILL.md');
  const supportingFiles = skill.files.filter((file) => file.path !== 'SKILL.md');

  return (
    <>
      <Button
        type="link"
        className="skill-back"
        onClick={() => {
          window.location.hash = '#/settings/skills';
        }}
      >
        ← {t.skills.settings.back}
      </Button>
      <PageHeader
        kicker={`${t.nav.settings} · ${t.nav.skills}`}
        title={skill.name}
        subtitle={skill.description}
        extra={
          <Button onClick={() => setReplaceOpen(true)}>{t.skills.settings.replace}</Button>
        }
      />
      <div className="skill-settings-cols">
        <Card className="skill-content-card">
          <h3 className="skill-card-title">{t.skills.settings.content}</h3>
          <p className="skill-card-sub">{t.skills.settings.contentSub}</p>
          <div className="skill-md-label">{t.skills.settings.skillMd}</div>
          <pre className="skill-code-block">{skillFile?.content ?? ''}</pre>
          <div className="skill-supporting">
            <div className="skill-md-label">
              {t.skills.settings.supportingFiles(supportingFiles.length)}
            </div>
            {supportingFiles.length === 0 ? (
              <div className="muted">{t.skills.settings.noSupportingFiles}</div>
            ) : (
              supportingFiles.map((file) => (
                <div key={file.path} className="skill-supporting-file">
                  <span className="skill-file-path">{file.path}</span>
                  <span className="muted">{formatBytes(file.size)}</span>
                </div>
              ))
            )}
          </div>
        </Card>
        <div className="skill-settings-side">
          <Card>
            <h3 className="skill-card-title">{t.skills.settings.availability}</h3>
            <p className="skill-card-sub">{t.skills.settings.availabilitySub}</p>
            {settingsError ? (
              <Alert type="error" showIcon message={settingsError} className="skill-settings-error" />
            ) : null}
            <div className="skill-setting-block">
              <div className="skill-setting-top">
                <span className="skill-setting-label">{t.skills.settings.enabled}</span>
                <Switch
                  checked={skill.enabled}
                  aria-label={t.skills.toggleEnabled(skill.name)}
                  onChange={(checked) => void updateSetting('enabled', checked)}
                />
              </div>
              <div className="skill-setting-help">{t.skills.settings.enabledHelp}</div>
            </div>
            <div className="skill-setting-block">
              <div className="skill-setting-top">
                <span className="skill-setting-label">{t.skills.settings.global}</span>
                <Switch
                  checked={skill.global}
                  aria-label={t.skills.toggleGlobal(skill.name)}
                  onChange={(checked) => void updateSetting('global', checked)}
                />
              </div>
              <div className="skill-setting-help">{t.skills.settings.globalHelp}</div>
              <div className="skill-override-note">
                <span className="skill-override-label">{t.skills.settings.overrides}</span>
                {skill.overrides.length === 0 ? (
                  <span>{t.skills.settings.noOverrides}</span>
                ) : (
                  skill.overrides.map((override) => (
                    <span key={override.id}>
                      {override.included
                        ? t.skills.overrideOn(override.name)
                        : t.skills.overrideOff(override.name)}
                    </span>
                  ))
                )}
                <span className="muted">{t.skills.settings.overridesHint}</span>
              </div>
            </div>
          </Card>
          <Card className="skill-delete-card">
            <div className="skill-delete-row">
              <div>
                <div className="skill-setting-label skill-danger-text">
                  {t.skills.settings.deleteTitle}
                </div>
                <div className="skill-setting-help">{t.skills.settings.deleteDescription}</div>
              </div>
              <Popconfirm
                title={t.skills.deleteTitle(skill.name)}
                description={t.skills.deleteDescription}
                okText={t.common.delete}
                cancelText={t.common.cancel}
                okButtonProps={{ danger: true }}
                onConfirm={() => void remove()}
              >
                <Button danger>{t.skills.settings.deleteButton}</Button>
              </Popconfirm>
            </div>
          </Card>
        </div>
      </div>
      <SkillUploadModal
        open={replaceOpen}
        mode="replace"
        skillName={skill.name}
        onCancel={() => setReplaceOpen(false)}
        onSubmit={replace}
      />
    </>
  );
}
