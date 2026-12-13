const SIDER_RAIL_KEY = 'k8s-access.sider.rail';

export function readSiderRail(): boolean {
  try {
    return window.localStorage.getItem(SIDER_RAIL_KEY) === 'true';
  } catch {
    return false;
  }
}

export function writeSiderRail(value: boolean): void {
  try {
    window.localStorage.setItem(SIDER_RAIL_KEY, value ? 'true' : 'false');
  } catch {
    // Storage can be blocked; the rail still works for this session.
  }
}
