import type { ClusterTab } from '../routes.ts';

export interface TabInput {
  hasAccess: boolean;
  /** A grant profile that includes the read ClusterRole rules. */
  hasReadAccess: boolean;
  disabled: boolean;
  validationState: string;
  consoleAvailable: boolean;
  consoleCluster: boolean;
  /** The server said the Manage flag is on and its sidecar is healthy. */
  manageAvailable: boolean;
}

/** Profiles whose ClusterRole includes the read rules. `log-search` does not. */
const READ_PROFILES = new Set(['read', 'write', 'execute', 'cluster-admin']);

/** Whether any of the user's grants lets them read the cluster's resources. */
export function hasReadPermission(grants: { profile: string }[]): boolean {
  return grants.some((grant) => READ_PROFILES.has(grant.profile));
}

/** The tabs a cluster can show, in their fixed order. */
export function availableClusterTabs(input: TabInput): ClusterTab[] {
  if (!input.hasAccess || input.disabled) return [];
  const ready = input.validationState === 'Ready';
  const tabs: ClusterTab[] = [];
  if (ready && input.hasReadAccess && input.manageAvailable) tabs.push('manage');
  if (ready && input.consoleAvailable && input.consoleCluster) tabs.push('console');
  // The Access tab manages kubeconfigs for real cluster access. A log-search-only
  // grant has no resources to read, so it gets the Console alone.
  if (input.hasReadAccess) tabs.push('access');
  return tabs;
}

export function defaultAvailableTab(tabs: ClusterTab[]): ClusterTab | null {
  return tabs[0] ?? null;
}
