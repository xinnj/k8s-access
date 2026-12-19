import { useCallback, useEffect, useState } from 'react';
import { Alert, Button, Card, Popconfirm, Space, Spin, Switch, Table, Tag, message } from 'antd';
import { PlusOutlined } from '@ant-design/icons';
import {
  ApiError,
  createAdminSkill,
  deleteAdminSkill,
  fetchAdminSkills,
  updateAdminSkillSettings,
  type AdminSkill,
  type SkillUploadInput,
} from '../api';
import PageHeader from '../components/PageHeader';
import { useT } from '../i18n';
import SkillUploadModal from './SkillUploadModal';

interface SkillsSettingsPageProps {
  onSessionExpired: () => void;
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`;
  return `${(bytes / 1024).toFixed(1)} KB`;
}

/** Admin page listing every skill with inline Enabled/Global switches. */
export default function SkillsSettingsPage({ onSessionExpired }: SkillsSettingsPageProps) {
  const t = useT();
  const [skills, setSkills] = useState<AdminSkill[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [uploadOpen, setUploadOpen] = useState(false);

  const load = useCallback(async () => {
    try {
      const response = await fetchAdminSkills();
      setSkills(response.skills ?? []);
      setError('');
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      setError(err instanceof Error ? err.message : t.skills.loadFailed);
    } finally {
      setLoading(false);
    }
    // Load once; a language switch must not refetch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [onSessionExpired]);

  useEffect(() => {
    void load();
  }, [load]);

  const toggle = async (row: AdminSkill, field: 'enabled' | 'global', next: boolean) => {
    const enabled = field === 'enabled' ? next : row.enabled;
    const global = field === 'global' ? next : row.global;
    try {
      const response = await updateAdminSkillSettings(row.id, enabled, global);
      setSkills((current) =>
        current.map((skill) => (skill.id === row.id ? response.skill : skill)),
      );
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      message.error(err instanceof Error ? err.message : t.skills.saveFailed);
    }
  };

  const remove = async (row: AdminSkill) => {
    try {
      await deleteAdminSkill(row.id);
      message.success(t.skills.deleted);
      await load();
    } catch (err) {
      if (err instanceof ApiError && err.status === 401) {
        onSessionExpired();
        return;
      }
      message.error(err instanceof Error ? err.message : t.skills.saveFailed);
    }
  };

  const upload = async (input: SkillUploadInput) => {
    const response = await createAdminSkill(input);
    message.success(t.skills.created);
    setUploadOpen(false);
    setSkills((current) => [...current, response.skill].sort((a, b) => a.name.localeCompare(b.name)));
  };

  const columns = [
    {
      title: t.skills.colSkill,
      key: 'skill',
      render: (_: unknown, row: AdminSkill) => (
        <div className="skill-cell">
          <div className="skill-name-row">
            <button
              type="button"
              className="skill-link"
              onClick={() => {
                window.location.hash = `#/settings/skills/${row.id}`;
              }}
            >
              {row.name}
            </button>
            <Tag color={row.global ? 'blue' : 'purple'}>
              {row.global ? t.skills.globalTag : t.skills.clusterTag}
            </Tag>
          </div>
          <div className="skill-row-desc">{row.description}</div>
        </div>
      ),
    },
    {
      title: t.skills.colEnabled,
      key: 'enabled',
      render: (_: unknown, row: AdminSkill) => (
        <Space size={8}>
          <Switch
            size="small"
            checked={row.enabled}
            aria-label={t.skills.toggleEnabled(row.name)}
            onChange={(checked) => void toggle(row, 'enabled', checked)}
          />
          <span className="skill-switch-label">
            {row.enabled ? t.common.enabled : t.skills.disabledLabel}
          </span>
        </Space>
      ),
    },
    {
      title: t.skills.colGlobal,
      key: 'global',
      render: (_: unknown, row: AdminSkill) => (
        <Switch
          size="small"
          checked={row.global}
          aria-label={t.skills.toggleGlobal(row.name)}
          onChange={(checked) => void toggle(row, 'global', checked)}
        />
      ),
    },
    {
      title: t.skills.colOverrides,
      key: 'overrides',
      render: (_: unknown, row: AdminSkill) =>
        row.overrides.length === 0 ? (
          <span className="muted">{t.skills.noOverrides}</span>
        ) : (
          <div className="skill-overrides">
            {row.overrides.map((override) => (
              <span key={override.id}>
                {override.included
                  ? t.skills.overrideOn(override.name)
                  : t.skills.overrideOff(override.name)}
              </span>
            ))}
          </div>
        ),
    },
    {
      title: t.skills.colFiles,
      key: 'files',
      render: (_: unknown, row: AdminSkill) => (
        <div className="skill-files">
          <span>{t.skills.filesSummary(row.files.length, formatBytes(row.total_bytes))}</span>
          <span className="muted skill-file-list">
            {row.files.map((file) => file.path).join(', ')}
          </span>
        </div>
      ),
    },
    {
      title: '',
      key: 'actions',
      align: 'right' as const,
      render: (_: unknown, row: AdminSkill) => (
        <Space size={4}>
          <Button
            type="link"
            size="small"
            onClick={() => {
              window.location.hash = `#/settings/skills/${row.id}`;
            }}
          >
            {t.skills.open}
          </Button>
          <Popconfirm
            title={t.skills.deleteTitle(row.name)}
            description={t.skills.deleteDescription}
            okText={t.common.delete}
            cancelText={t.common.cancel}
            okButtonProps={{ danger: true }}
            onConfirm={() => void remove(row)}
          >
            <Button type="link" size="small" danger>
              {t.skills.delete}
            </Button>
          </Popconfirm>
        </Space>
      ),
    },
  ];

  return (
    <>
      <PageHeader
        kicker={t.nav.administration}
        title={t.nav.skills}
        subtitle={t.skills.subtitle}
        extra={
          <Button type="primary" icon={<PlusOutlined />} onClick={() => setUploadOpen(true)}>
            {t.skills.upload}
          </Button>
        }
      />
      {loading ? (
        <div className="centered-loading">
          <Spin />
        </div>
      ) : error ? (
        <Alert type="error" showIcon message={error} />
      ) : (
        <Card>
          <Table<AdminSkill>
            rowKey="id"
            dataSource={skills}
            columns={columns}
            pagination={false}
            locale={{ emptyText: t.skills.empty }}
            rowClassName={(row) => (row.enabled ? '' : 'skill-row-off')}
          />
        </Card>
      )}
      <SkillUploadModal
        open={uploadOpen}
        mode="create"
        onCancel={() => setUploadOpen(false)}
        onSubmit={upload}
      />
    </>
  );
}
