import { LockOutlined, StopOutlined, SwapOutlined } from '@ant-design/icons';
import { statusChips, type StatusChip } from './status';

interface ClusterStatusProps {
  validationState: string;
  accessMode: string;
  disabled: boolean;
}

const LABELS: Record<StatusChip, string> = {
  connected: 'Connected',
  pending: 'Pending',
  degraded: 'Degraded',
  direct: 'direct',
  tunnel: 'tunnel',
  tls: 'TLS verified',
  disabled: 'Disabled',
};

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
  const chips = statusChips({ validationState, accessMode, disabled });
  return (
    <div className="cluster-status">
      <span className="cluster-status-label">Cluster status</span>
      <div className="cluster-status-chips">
        {chips.map((chip) => (
          <span key={chip} className={`cluster-status-chip ${TONES[chip]}`}>
            <ChipIcon chip={chip} />
            {LABELS[chip]}
          </span>
        ))}
      </div>
    </div>
  );
}
