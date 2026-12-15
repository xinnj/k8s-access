import { LockOutlined, StopOutlined, SwapOutlined } from '@ant-design/icons';
import { useT } from '../i18n';
import { statusChips, type StatusChip } from './status';

interface ClusterStatusProps {
  validationState: string;
  accessMode: string;
  disabled: boolean;
}

const TONES: Record<StatusChip, string> = {
  connected: 'green',
  pending: 'gold',
  degraded: 'orange',
  direct: 'blue',
  tunnel: 'blue',
  tls: 'gray',
  disabled: 'red',
};

function ChipIcon({ chip }: { chip: StatusChip }) {
  if (chip === 'direct' || chip === 'tunnel') return <SwapOutlined />;
  if (chip === 'tls') return <LockOutlined />;
  if (chip === 'disabled') return <StopOutlined />;
  return <span className={`cluster-status-dot ${chip}`} aria-hidden="true" />;
}

export default function ClusterStatus({
  validationState,
  accessMode,
  disabled,
}: ClusterStatusProps) {
  const t = useT();
  const chips = statusChips({ validationState, accessMode, disabled });
  return (
    <div className="cluster-status">
      <span className="cluster-status-label">{t.clusterStatus.label}</span>
      <div className="cluster-status-chips">
        {chips.map((chip) => (
          <span key={chip} className={`cluster-status-chip ${TONES[chip]}`}>
            <ChipIcon chip={chip} />
            {t.clusterStatus.chips[chip]}
          </span>
        ))}
      </div>
    </div>
  );
}
