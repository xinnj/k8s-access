const rawBasePath = window.__K8S_ACCESS_BASE_PATH__;
export const BASE_PATH =
  rawBasePath && !rawBasePath.includes('__K8S_ACCESS_BASE_PATH_VALUE__') ? rawBasePath : '/k8s-access';
export const OIDC_ENABLED = window.__K8S_ACCESS_OIDC_ENABLED__ === 'true';

export class ApiError extends Error {
  status: number;

  constructor(status: number, message: string) {
    super(message);
    this.status = status;
  }
}

function csrfToken(): string {
  const match = document.cookie
    .split('; ')
    .find((value) => value.startsWith('k8s_access_csrf='));
  return match ? decodeURIComponent(match.split('=').slice(1).join('=')) : '';
}

export async function api<T>(path: string, init: RequestInit = {}): Promise<T> {
  const headers = new Headers(init.headers);
  if (init.body && !headers.has('Content-Type')) {
    headers.set('Content-Type', 'application/json');
  }
  const method = (init.method || 'GET').toUpperCase();
  if (method !== 'GET' && method !== 'HEAD') {
    const token = csrfToken();
    if (token) {
      headers.set('X-CSRF-Token', token);
    }
  }
  const response = await fetch(`${BASE_PATH}${path}`, {
    ...init,
    headers,
    credentials: 'same-origin',
  });
  if (!response.ok) {
    let message = response.statusText || 'request failed';
    try {
      const body = await response.json();
      if (body?.error) message = body.error;
    } catch {
      // Keep the status text.
    }
    throw new ApiError(response.status, message);
  }
  if (response.status === 204) {
    return undefined as T;
  }
  return (await response.json()) as T;
}

export interface User {
  id: string;
  email: string;
  display_name: string;
  enabled: boolean;
  is_admin: boolean;
  must_change_password: boolean;
  sso_linked: boolean;
}

export interface Me {
  user: User;
  groups: string[];
  auth_method: 'local' | 'oidc';
}

export interface Group {
  id: string;
  name: string;
}

export interface UserProfile {
  user: User;
  groups: string[];
}

export interface Grant {
  group: string;
  profile: string;
  namespaces: string[];
}

export interface KubeconfigMetadata {
  id: string;
  label: string;
  cluster_id: string;
  cluster_name: string;
  created_at: string;
  expires_at?: string;
  last_used_at?: string;
  status: 'Active' | 'Expired';
}

export interface ClusterAccess {
  id: string;
  name: string;
  description?: string;
  access_mode: string;
  validation_state: string;
  disabled: boolean;
  has_access: boolean;
  can_create: boolean;
  grants: Grant[];
  kubeconfigs: KubeconfigMetadata[];
}

export interface AccessResponse {
  clusters: ClusterAccess[];
  orphaned_clusters: ClusterAccess[];
}

export interface KubeconfigResult {
  kubeconfig: KubeconfigMetadata;
  yaml: string;
  token: string;
}

export interface Cluster {
  id: string;
  name: string;
  description?: string;
  access_mode: string;
  disabled: boolean;
  validation_state: string;
  rbac_state: string;
  rbac_message: string;
  rbac_synced_at?: string;
  tunnel_host?: string;
  tunnel_user?: string;
  has_tunnel_prefix: boolean;
  has_tunnel_password: boolean;
  has_tunnel_ca: boolean;
  direct_url?: string;
  tls_server_name?: string;
  has_direct_ca: boolean;
}

export interface Policy {
  id: string;
  group_id: string;
  group_name: string;
  cluster_id: string;
  cluster_name: string;
  profile: string;
  namespaces: string[];
  created_at: string;
  updated_at: string;
}

export interface AuditEvent {
  id: number;
  created_at: string;
  actor_user_id?: string;
  action: string;
  target_type: string;
  target_id: string;
  detail: unknown;
  ip?: string;
}

export async function fetchMe(): Promise<Me> {
  return api<Me>('/api/v1/me');
}

export async function login(email: string, password: string): Promise<Me> {
  const response = await fetch(`${BASE_PATH}/auth/login`, {
    method: 'POST',
    credentials: 'same-origin',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ email, password }),
  });
  if (!response.ok) {
    let message = 'sign in failed';
    try {
      const body = await response.json();
      if (body?.error) message = body.error;
    } catch {
      // Keep the default.
    }
    throw new ApiError(response.status, message);
  }
  return fetchMe();
}

export function logout(): void {
  window.location.href = `${BASE_PATH}/auth/logout`;
}

export function redirectToSSO(): void {
  window.location.href = `${BASE_PATH}/auth/oidc/start`;
}

export async function fetchAccess(): Promise<AccessResponse> {
  return api<AccessResponse>('/api/v1/me/access');
}

export async function createKubeconfig(
  clusterId: string,
  label: string,
  expiresAt?: string,
): Promise<KubeconfigResult> {
  return api<KubeconfigResult>('/api/v1/me/kubeconfigs', {
    method: 'POST',
    body: JSON.stringify({ cluster_id: clusterId, label, expires_at: expiresAt }),
  });
}

export async function downloadKubeconfig(id: string): Promise<KubeconfigResult> {
  return api<KubeconfigResult>(`/api/v1/me/kubeconfigs/${id}/download`);
}

export async function deleteKubeconfig(id: string): Promise<void> {
  await api<void>(`/api/v1/me/kubeconfigs/${id}`, { method: 'DELETE' });
}

export function kubeconfigFilename(cluster: string, label: string): string {
  const base = label ? `${cluster}-${label}` : cluster;
  const safe = base.replace(/[^a-zA-Z0-9._-]+/g, '-').replace(/^-+|-+$/g, '');
  return `${safe || cluster}.yaml`;
}

export function downloadText(filename: string, text: string): void {
  const blob = new Blob([text], { type: 'application/yaml' });
  const url = URL.createObjectURL(blob);
  const anchor = document.createElement('a');
  anchor.href = url;
  anchor.download = filename;
  document.body.appendChild(anchor);
  anchor.click();
  anchor.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 1000);
}

export async function copyText(text: string): Promise<void> {
  await navigator.clipboard.writeText(text);
}
