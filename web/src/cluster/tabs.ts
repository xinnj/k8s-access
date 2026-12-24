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

/** localStorage key holding the last active tab for one cluster. */
const TAB_MEMORY_KEY_PREFIX = 'k8s-access.cluster-tab.';

const VALID_TABS: ReadonlySet<string> = new Set<ClusterTab>(['manage', 'console', 'access']);

/** The last active tab stored for a cluster, or null when none is stored or values are blocked. */
export function readRememberedTab(clusterID: string): ClusterTab | null {
  try {
    const value = globalThis.localStorage?.getItem(`${TAB_MEMORY_KEY_PREFIX}${clusterID}`);
    return value && VALID_TABS.has(value) ? (value as ClusterTab) : null;
  } catch {
    return null;
  }
}

export function writeRememberedTab(clusterID: string, tab: ClusterTab): void {
  try {
    globalThis.localStorage?.setItem(`${TAB_MEMORY_KEY_PREFIX}${clusterID}`, tab);
  } catch {
    // Storage can be blocked; the tab still works for this session.
  }
}

/** Pick the active tab: the requested one, then the remembered one, then the default.
 * A requested tab the cluster cannot show falls back to the default, not to memory, so
 * the "tab not available" message names the tab the user actually lands on. */
export function resolveClusterTab(
  requested: ClusterTab | null,
  remembered: ClusterTab | null,
  available: ClusterTab[],
): ClusterTab | null {
  if (requested) return available.includes(requested) ? requested : defaultAvailableTab(available);
  if (remembered && available.includes(remembered)) return remembered;
  return defaultAvailableTab(available);
}
