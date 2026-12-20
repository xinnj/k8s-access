import { Tag, Tooltip } from 'antd';
import { useT } from '../i18n';

const colors: Record<string, string> = {
  read: 'blue',
  write: 'gold',
  execute: 'purple',
  skills: 'cyan',
  mcp: 'geekblue',
  'cluster-admin': 'red',
};

export default function ProfileTag({ profile }: { profile: string }) {
  const t = useT();
  const descriptions: Record<string, string> = {
    read: t.profile.read,
    write: t.profile.write,
    execute: t.profile.execute,
    skills: t.profile.skills,
    mcp: t.profile.mcp,
    'cluster-admin': t.profile['cluster-admin'],
  };
  return (
    <Tooltip title={descriptions[profile] ?? t.profile.other(profile)}>
      <Tag color={colors[profile] || 'default'}>{profile}</Tag>
    </Tooltip>
  );
}
