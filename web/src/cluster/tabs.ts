import type { ClusterTab } from '../routes.ts';

export interface TabInput {
  hasAccess: boolean;
  disabled: boolean;
  validationState: string;
  consoleAvailable: boolean;
  consoleCluster: boolean;
  manageEnabled: boolean;
}

/** The tabs a cluster can show, in their fixed order. */
export function availableClusterTabs(input: TabInput): ClusterTab[] {
  if (!input.hasAccess || input.disabled) return [];
  const ready = input.validationState === 'Ready';
  const tabs: ClusterTab[] = [];
  if (ready && input.manageEnabled) tabs.push('manage');
  if (ready && input.consoleAvailable && input.consoleCluster) tabs.push('console');
  tabs.push('access');
  return tabs;
}

export function defaultAvailableTab(tabs: ClusterTab[]): ClusterTab | null {
  return tabs[0] ?? null;
}
