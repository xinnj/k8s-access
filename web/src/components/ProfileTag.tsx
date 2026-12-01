import { Tag, Tooltip } from 'antd';

const colors: Record<string, string> = {
  read: 'blue',
  write: 'gold',
  execute: 'purple',
  'cluster-admin': 'red',
};

const descriptions: Record<string, string> = {
  read: 'Read: get, list and watch resources. Secrets are denied.',
  write: 'Write: read access plus create, update and delete resources, including Secrets.',
  execute: 'Execute: read access plus exec, attach, port-forward, and Secret listing for helm ls. Cluster-wide grants can read all Secrets.',
  'cluster-admin': 'Cluster admin: full cluster-scoped access. Use with care.',
};

export default function ProfileTag({ profile }: { profile: string }) {
  return (
    <Tooltip title={descriptions[profile] ?? `Profile: ${profile}`}>
      <Tag color={colors[profile] || 'default'}>{profile}</Tag>
    </Tooltip>
  );
}
