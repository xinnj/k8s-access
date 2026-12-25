import { currentMessages } from './i18n/catalog';

const rawBasePath = window.__K8S_ACCESS_BASE_PATH__;
export const BASE_PATH =
  rawBasePath && !rawBasePath.includes('__K8S_ACCESS_BASE_PATH_VALUE__') ? rawBasePath : '/k8s-access';
export const OIDC_ENABLED = window.__K8S_ACCESS_OIDC_ENABLED__ === 'true';
export const MANAGE_ENABLED = window.__K8S_ACCESS_MANAGE_ENABLED__ === 'true';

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

/** The model's likely next user message for a conversation, or '' when it has none. */
export async function fetchPrediction(
  conversationId: string,
  language: string,
  signal?: AbortSignal,
): Promise<string> {
  const response = await api<{ prediction?: string }>(
    `/api/v1/me/assistant/conversations/${conversationId}/predict?language=${encodeURIComponent(language)}`,
    { method: 'POST', signal },
  );
  return (response.prediction ?? '').trim();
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
    let message = response.statusText || currentMessages().common.requestFailed;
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
  ai_access: boolean;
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
    let message = currentMessages().login.signInFailed;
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
  // Keep the current portal route through the IdP round trip. The server stores this
  // in its state cookie and redirects back here after a successful callback.
  const returnTo = `${window.location.pathname}${window.location.search}${window.location.hash}`;
  const query = new URLSearchParams({ redirect: returnTo }).toString();
  window.location.href = `${BASE_PATH}/auth/oidc/start?${query}`;
}

export async function fetchAccess(): Promise<AccessResponse> {
  return api<AccessResponse>('/api/v1/me/access');
}

/** Manage (Headlamp) availability: the runtime flag plus the sidecar health check. */
export interface ManageStatus {
  enabled: boolean;
  available: boolean;
}

export async function fetchManageStatus(): Promise<ManageStatus> {
  return api<ManageStatus>('/api/v1/me/manage/status');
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

// ---- Cluster console --------------------------------------------------------------

export interface ConsoleStatus {
  enabled: boolean;
  configured: boolean;
  console_available: boolean;
  ai_enabled: boolean;
  /** Admins, or a member of a group with AI access. Older payloads omit it (allowed). */
  ai_allowed?: boolean;
  /** Conversations kept per user per cluster; 0 means unlimited. Omitted when unknown. */
  conversation_limit?: number;
}

export interface ConsoleCluster {
  id: string;
  name: string;
  description: string;
  /** Whether AI log search can search this cluster; older payloads omit it (allowed). */
  logs_available?: boolean;
}

export interface ConsoleConversation {
  id: string;
  cluster_id: string;
  cluster_name: string;
  title: string;
  created_at: string;
  last_activity_at: string;
}

// The portal serializes store.ToolRun and store.AssistantMessage directly, and those
// structs carry no json tags, so the wire keys are the Go field names. Do not "fix" these
// to snake_case without changing the Go side.
export interface ToolRunDTO {
  ID: string;
  Command: string;
  Classification: 'read_only' | 'mutation';
  Mode: 'display' | 'analysis' | 'follow';
  Initiator: 'assistant' | 'user';
  Status: string;
  Sensitive: boolean;
  ExitCode?: number | null;
  Output: string;
  OutputBytes: number;
  OutputLines: number;
  /** Why the executor stopped the command: 'idle' after the no-output limit, else ''. */
  FinishReason?: string;
  /** The model's one-sentence description, shown as the card title; typed runs have ''. */
  Purpose?: string;
  /** The model's tool call this run executed; empty for a typed command. */
  ToolCallID?: string;
  /** UI-only: an intermediate step keeps its purpose sentence but shows no card. */
  HideCard?: boolean;
  /** When the run started, used to place its card between the right messages. */
  CreatedAt?: string;
}

export interface ConsoleMessage {
  ID: string;
  Role: string;
  Content: unknown;
  Seq: number;
  CreatedAt: string;
}

// Unlike ToolRunDTO above, the log searches come from a purpose-built response struct
// (logSearchResponse), so their wire keys are snake_case.
export interface LogSearchDTO {
  id: string;
  tool_call_id: string;
  query: Record<string, unknown>;
  summary: string;
  mode: 'sample' | 'count';
  status: 'running' | 'finished' | 'failed' | 'interrupted';
  /** Total matches. May be null, and a failed search stores 0, so show it only when
   * the status is `finished`; a missing event count means 0, never unknown. */
  total_hits?: number | null;
  returned_hits?: number | null;
  truncated: boolean;
  output: string;
  /** UI-only: the step sentence the live event announced. The stored row has no
   * purpose column; after a reload the transcript reads it from the tool-call input. */
  Purpose?: string;
  created_at: string;
  finished_at?: string | null;
}

/** One stored MCP tool call in the conversation transcript. */
export interface MCPCallDTO {
  id: string;
  tool_call_id: string;
  server: string;
  tool: string;
  arguments: unknown;
  auto_run: boolean;
  status: string;
  is_error: boolean;
  output: string;
  output_bytes: number;
  reason: string;
  created_at: string;
  started_at?: string;
  finished_at?: string;
}

/** The POST body of a chat turn. `timezone` is the browser's IANA zone, so the
 * assistant can phrase log times in the user's clock; an older server ignores it. */
export interface ChatMessageBody {
  content: string;
  timezone?: string;
  language?: string;
  /** The skill name pinned for this turn, when any. */
  skill?: string;
  /** Skips the server's relevance check: the user chose to continue in this conversation. */
  force?: boolean;
}

/** Mirrors the server rule: the first whitespace-separated token is kubectl or helm.
 * The implementation lives in console/rules.ts so unit tests can import it in Node. */
export { isTypedCommand } from './console/rules';

export async function fetchConsoleStatus(): Promise<ConsoleStatus> {
  return api<ConsoleStatus>('/api/v1/me/assistant/status');
}

export async function fetchConsoleClusters(): Promise<{ clusters: ConsoleCluster[] }> {
  return api<{ clusters: ConsoleCluster[] }>('/api/v1/me/assistant/clusters');
}

export async function fetchConversations(
  clusterId?: string,
): Promise<{ conversations: ConsoleConversation[] }> {
  const suffix = clusterId ? `?cluster_id=${encodeURIComponent(clusterId)}` : '';
  return api<{ conversations: ConsoleConversation[] }>(
    `/api/v1/me/assistant/conversations${suffix}`,
  );
}

export async function fetchConversation(id: string): Promise<{
  conversation: ConsoleConversation;
  active_run?: boolean;
  messages: ConsoleMessage[];
  tool_runs: ToolRunDTO[];
  log_searches: LogSearchDTO[];
  mcp_calls: MCPCallDTO[];
}> {
  return api(`/api/v1/me/assistant/conversations/${id}`);
}

export async function createConversation(
  clusterId: string,
  title?: string,
): Promise<{ conversation: ConsoleConversation }> {
  return api('/api/v1/me/assistant/conversations', {
    method: 'POST',
    body: JSON.stringify({ cluster_id: clusterId, title: title ?? '' }),
  });
}

export async function patchConversation(
  id: string,
  patch: { title?: string },
): Promise<{ conversation: ConsoleConversation }> {
  return api(`/api/v1/me/assistant/conversations/${id}`, {
    method: 'PATCH',
    body: JSON.stringify(patch),
  });
}

export interface RetentionSettings {
  audit_days: number;
  conversation_limit: number;
  updated_at?: string;
}

export async function fetchRetentionSettings(): Promise<RetentionSettings> {
  return api('/api/v1/admin/retention');
}

export async function updateRetentionSettings(
  auditDays: number,
  conversationLimit: number,
): Promise<RetentionSettings> {
  return api('/api/v1/admin/retention', {
    method: 'PUT',
    body: JSON.stringify({ audit_days: auditDays, conversation_limit: conversationLimit }),
  });
}

// ---- Assistant debug (admin) ------------------------------------------------------

export interface AssistantDebugState {
  enabled: boolean;
  started_at: string | null;
  runs: number;
  calls: number;
}

export interface AssistantDebugConversation {
  id: string;
  title: string;
  user_id: string;
  user_display_name: string;
  user_email: string;
  cluster_id: string;
  cluster: string;
  run_count: number;
  call_count: number;
  last_captured_at: string;
}

export interface AssistantDebugRun {
  id: string;
  conversation_id: string;
  conversation_title: string;
  user_id: string;
  user_display_name: string;
  user_email: string;
  cluster_id: string;
  cluster: string;
  kind: string;
  provider: string;
  model: string;
  created_at: string;
  call_count: number;
  error_count: number;
  duration_ms: number;
}

export interface AssistantDebugCallSummary {
  id: string;
  step: number;
  error: string;
  result: string;
  duration_ms: number;
  created_at: string;
}

export interface AssistantDebugCallDetail extends AssistantDebugCallSummary {
  request: unknown;
  response: unknown;
}

export interface AssistantDebugRunsQuery {
  limit?: number;
  before?: string;
  conversationId?: string;
  userId?: string;
}

export async function fetchAssistantDebugState(): Promise<AssistantDebugState> {
  return api('/api/v1/admin/assistant/debug');
}

export async function setAssistantDebugEnabled(enabled: boolean): Promise<AssistantDebugState> {
  return api('/api/v1/admin/assistant/debug', {
    method: 'PUT',
    body: JSON.stringify({ enabled }),
  });
}

export async function fetchAssistantDebugConversations(
  query: string,
  limit = 50,
): Promise<{ conversations: AssistantDebugConversation[] }> {
  const params = new URLSearchParams();
  if (query.trim()) params.set('query', query.trim());
  params.set('limit', String(limit));
  return api(`/api/v1/admin/assistant/debug/conversations?${params.toString()}`);
}

export async function fetchAssistantDebugRuns(
  query: AssistantDebugRunsQuery = {},
): Promise<{ runs: AssistantDebugRun[]; total: number }> {
  const params = new URLSearchParams();
  if (query.limit) params.set('limit', String(query.limit));
  if (query.before) params.set('before', query.before);
  if (query.conversationId) params.set('conversation_id', query.conversationId);
  if (query.userId) params.set('user_id', query.userId);
  const suffix = params.toString();
  return api(`/api/v1/admin/assistant/debug/runs${suffix ? `?${suffix}` : ''}`);
}

export async function fetchAssistantDebugRun(
  runId: string,
): Promise<{ run: AssistantDebugRun; calls: AssistantDebugCallSummary[] }> {
  return api(`/api/v1/admin/assistant/debug/runs/${encodeURIComponent(runId)}`);
}

export async function fetchAssistantDebugCall(
  callId: string,
): Promise<{ call: AssistantDebugCallDetail }> {
  return api(`/api/v1/admin/assistant/debug/calls/${encodeURIComponent(callId)}`);
}

export async function clearAssistantDebugCalls(): Promise<{ runs: number; calls: number }> {
  return api('/api/v1/admin/assistant/debug/calls', { method: 'DELETE' });
}

export async function deleteConversation(id: string): Promise<void> {
  await api<void>(`/api/v1/me/assistant/conversations/${id}`, { method: 'DELETE' });
}

/** Stops the active run of a conversation (a follow stream or a long chat turn). */
export async function stopConversation(conversationId: string): Promise<void> {
  await api<void>(`/api/v1/me/assistant/conversations/${conversationId}/stop`, {
    method: 'POST',
  });
}

/** Deletes everything after the run that starts with the given user message. */
export async function rewindConversation(conversationId: string, runMessageId: string): Promise<void> {
  await api<void>(`/api/v1/me/assistant/conversations/${conversationId}/rewind`, {
    method: 'POST',
    body: JSON.stringify({ run_message_id: runMessageId }),
  });
}

/** The user's answer to one pending confirmation. */
export type ConfirmationDecision = 'approve' | 'deny' | 'approve_similar';

/** Approves, denies or allows-all-similar for a mutation waiting for the user's click. */
export async function sendToolRunDecision(
  conversationId: string,
  runId: string,
  decision: ConfirmationDecision,
): Promise<void> {
  await api<void>(
    `/api/v1/me/assistant/conversations/${conversationId}/tool-runs/${runId}/decision`,
    {
      method: 'POST',
      body: JSON.stringify({ decision }),
    },
  );
}

/** Approves, denies or allows-all-similar for an MCP tool call waiting for the user.*/
export async function sendMCPCallDecision(
  conversationId: string,
  callId: string,
  decision: ConfirmationDecision,
): Promise<void> {
  await api<void>(
    `/api/v1/me/assistant/conversations/${encodeURIComponent(conversationId)}/mcp-calls/${encodeURIComponent(callId)}/decision`,
    {
      method: 'POST',
      body: JSON.stringify({ decision }),
    },
  );
}

/** Answers the assistant's pending ask_user question. */
export async function sendQuestionAnswer(
  conversationId: string,
  toolCallId: string,
  answer: string,
): Promise<void> {
  await api<void>(
    `/api/v1/me/assistant/conversations/${encodeURIComponent(conversationId)}/questions/${encodeURIComponent(toolCallId)}/answer`,
    {
      method: 'POST',
      body: JSON.stringify({ answer }),
    },
  );
}

// ---- Log sources (admin) ----------------------------------------------------------

/** The admin view of a cluster's log source. The secret is write-only: `has_secret`
 * and a masked `secret_hint` replace it in responses. */
export interface LogSourceDTO {
  /** The cluster the source belongs to; the route names it, so the response omits it. */
  cluster_id: string;
  configured: boolean;
  enabled: boolean;
  kind: string;
  access_mode: string;
  url: string;
  index_pattern: string;
  auth_type: string;
  username: string;
  has_secret: boolean;
  secret_hint?: string;
  ca_pem: string;
  field_map: Record<string, string>;
  updated_at: string;
  log_reader_manifest?: string;
}

/** The admin write body. A blank `secret` keeps the stored one; set `clear_secret`
 * to remove it. */
export interface LogSourceInput {
  kind?: string;
  access_mode: string;
  url: string;
  index_pattern?: string;
  auth_type: string;
  username?: string;
  secret?: string;
  clear_secret?: boolean;
  ca_pem?: string;
  field_map?: Record<string, string>;
  enabled: boolean;
}

/** The connection-test result; `ok: false` carries the reason in `error`. */
export interface LogSourceTestResult {
  ok: boolean;
  product?: string;
  version?: string;
  status?: string;
  indices?: number;
  error?: string;
}

export async function fetchLogSource(clusterId: string): Promise<LogSourceDTO> {
  return api<LogSourceDTO>(`/api/v1/admin/clusters/${clusterId}/log-source`);
}

export async function saveLogSource(
  clusterId: string,
  source: LogSourceInput,
): Promise<LogSourceDTO> {
  return api<LogSourceDTO>(`/api/v1/admin/clusters/${clusterId}/log-source`, {
    method: 'PUT',
    body: JSON.stringify(source),
  });
}

export async function deleteLogSource(clusterId: string): Promise<void> {
  await api<void>(`/api/v1/admin/clusters/${clusterId}/log-source`, { method: 'DELETE' });
}

/** Tests the given configuration, or the stored source when `source` is omitted. */
export async function testLogSource(
  clusterId: string,
  source?: LogSourceInput,
): Promise<LogSourceTestResult> {
  return api<LogSourceTestResult>(`/api/v1/admin/clusters/${clusterId}/log-source/test`, {
    method: 'POST',
    body: source === undefined ? undefined : JSON.stringify(source),
  });
}


// ---- Assistant skills --------------------------------------------------------------

export interface ClusterSkillSummary {
  name: string;
  description: string;
}

export interface ClusterSkillsResponse {
  enabled: boolean;
  skills: ClusterSkillSummary[];
}

export async function fetchClusterSkills(clusterId: string): Promise<ClusterSkillsResponse> {
  return api<ClusterSkillsResponse>(
    `/api/v1/me/assistant/clusters/${encodeURIComponent(clusterId)}/skills`,
  );
}

// ---- Assistant MCP servers (user) --------------------------------------------------

export interface ClusterMCPTool {
  name: string;
  description: string;
}

export interface ClusterMCPServerSummary {
  name: string;
  description: string;
  auto_run: boolean;
  tools: ClusterMCPTool[];
}

export interface ClusterMCPResponse {
  enabled: boolean;
  servers: ClusterMCPServerSummary[];
}

export async function fetchClusterMCP(clusterId: string): Promise<ClusterMCPResponse> {
  return api<ClusterMCPResponse>(
    `/api/v1/me/assistant/clusters/${encodeURIComponent(clusterId)}/mcp-servers`,
  );
}

export interface AdminSkillFile {
  path: string;
  size: number;
  content?: string;
}

export interface AdminSkillOverride {
  id: string;
  name: string;
  included: boolean;
}

export interface AdminSkill {
  id: string;
  name: string;
  description: string;
  enabled: boolean;
  global: boolean;
  overrides: AdminSkillOverride[];
  files: AdminSkillFile[];
  total_bytes: number;
  created_at: string;
  updated_at: string;
}

export interface SkillUploadInput {
  file?: File;
  content?: string;
}

export interface AdminClusterSkill {
  id: string;
  name: string;
  description: string;
  enabled: boolean;
  global: boolean;
  effective: boolean;
  overridden: boolean;
}

/** Multipart requests must not carry Content-Type: the browser adds the boundary. */
async function apiForm<T>(path: string, form: FormData, method: string): Promise<T> {
  const headers = new Headers();
  const token = csrfToken();
  if (token) headers.set('X-CSRF-Token', token);
  const response = await fetch(`${BASE_PATH}${path}`, {
    method,
    headers,
    body: form,
    credentials: 'same-origin',
  });
  if (!response.ok) {
    let message = response.statusText || currentMessages().common.requestFailed;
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

function skillUploadForm(input: SkillUploadInput): FormData {
  const form = new FormData();
  if (input.file) {
    form.append('file', input.file);
  } else if (input.content !== undefined) {
    form.append('content', input.content);
  }
  return form;
}

export async function fetchAdminSkills(): Promise<{ skills: AdminSkill[] }> {
  return api<{ skills: AdminSkill[] }>('/api/v1/admin/skills');
}

export async function fetchAdminSkill(id: string): Promise<{ skill: AdminSkill }> {
  return api<{ skill: AdminSkill }>(`/api/v1/admin/skills/${encodeURIComponent(id)}`);
}

export async function createAdminSkill(input: SkillUploadInput): Promise<{ skill: AdminSkill }> {
  return apiForm<{ skill: AdminSkill }>('/api/v1/admin/skills', skillUploadForm(input), 'POST');
}

export async function replaceAdminSkill(
  id: string,
  input: SkillUploadInput,
): Promise<{ skill: AdminSkill }> {
  return apiForm<{ skill: AdminSkill }>(
    `/api/v1/admin/skills/${encodeURIComponent(id)}`,
    skillUploadForm(input),
    'PUT',
  );
}

export async function updateAdminSkillSettings(
  id: string,
  enabled: boolean,
  global: boolean,
): Promise<{ skill: AdminSkill }> {
  return api<{ skill: AdminSkill }>(`/api/v1/admin/skills/${encodeURIComponent(id)}/settings`, {
    method: 'PUT',
    body: JSON.stringify({ enabled, global }),
  });
}

export async function deleteAdminSkill(id: string): Promise<void> {
  await api<void>(`/api/v1/admin/skills/${encodeURIComponent(id)}`, { method: 'DELETE' });
}

export async function fetchAdminClusterSkills(
  clusterId: string,
): Promise<{ skills: AdminClusterSkill[] }> {
  return api<{ skills: AdminClusterSkill[] }>(
    `/api/v1/admin/clusters/${encodeURIComponent(clusterId)}/skills`,
  );
}

export async function saveAdminClusterSkills(
  clusterId: string,
  choices: { skill_id: string; enabled: boolean }[],
): Promise<{ skills: AdminClusterSkill[] }> {
  return api<{ skills: AdminClusterSkill[] }>(
    `/api/v1/admin/clusters/${encodeURIComponent(clusterId)}/skills`,
    { method: 'PUT', body: JSON.stringify({ skills: choices }) },
  );
}

// ---- Assistant MCP servers (admin) -------------------------------------------------

export interface AdminMCPHeader {
  name: string;
  hint: string;
}

export interface AdminMCPTool {
  name: string;
  provider_name: string;
  description: string;
  read_only: boolean;
}

export interface AdminMCPOverride {
  id: string;
  name: string;
  included: boolean;
}

export interface AdminMCPServer {
  id: string;
  name: string;
  description: string;
  url: string;
  enabled: boolean;
  global: boolean;
  auto_run: boolean;
  headers: AdminMCPHeader[];
  tools: AdminMCPTool[];
  overrides: AdminMCPOverride[];
  created_at: string;
  updated_at: string;
}

/** A header write: an empty value keeps the stored value for an existing name. */
export interface MCPHeaderInput {
  name: string;
  value?: string;
}

export interface MCPServerInput {
  name: string;
  description: string;
  url: string;
  headers: MCPHeaderInput[];
  enabled?: boolean;
  global?: boolean;
  auto_run?: boolean;
}

export async function fetchAdminMCPServers(): Promise<{ servers: AdminMCPServer[] }> {
  return api<{ servers: AdminMCPServer[] }>('/api/v1/admin/mcp-servers');
}

export async function fetchAdminMCPServer(id: string): Promise<{ server: AdminMCPServer }> {
  return api<{ server: AdminMCPServer }>(
    `/api/v1/admin/mcp-servers/${encodeURIComponent(id)}`,
  );
}

export async function createAdminMCPServer(
  input: MCPServerInput,
): Promise<{ server: AdminMCPServer }> {
  return api<{ server: AdminMCPServer }>('/api/v1/admin/mcp-servers', {
    method: 'POST',
    body: JSON.stringify(input),
  });
}

export async function updateAdminMCPServer(
  id: string,
  input: MCPServerInput,
): Promise<{ server: AdminMCPServer }> {
  return api<{ server: AdminMCPServer }>(
    `/api/v1/admin/mcp-servers/${encodeURIComponent(id)}`,
    { method: 'PUT', body: JSON.stringify(input) },
  );
}

export async function updateAdminMCPSettings(
  id: string,
  settings: { enabled: boolean; global: boolean; auto_run: boolean },
): Promise<{ server: AdminMCPServer }> {
  return api<{ server: AdminMCPServer }>(
    `/api/v1/admin/mcp-servers/${encodeURIComponent(id)}/settings`,
    { method: 'PUT', body: JSON.stringify(settings) },
  );
}

export async function refreshAdminMCPServerTools(
  id: string,
): Promise<{ server: AdminMCPServer }> {
  return api<{ server: AdminMCPServer }>(
    `/api/v1/admin/mcp-servers/${encodeURIComponent(id)}/refresh-tools`,
    { method: 'POST' },
  );
}

export async function deleteAdminMCPServer(id: string): Promise<void> {
  await api<void>(`/api/v1/admin/mcp-servers/${encodeURIComponent(id)}`, {
    method: 'DELETE',
  });
}

export async function testAdminMCPServer(input: {
  id?: string;
  url: string;
  headers?: MCPHeaderInput[];
}): Promise<{ tools: AdminMCPTool[] }> {
  return api<{ tools: AdminMCPTool[] }>('/api/v1/admin/mcp-servers/test', {
    method: 'POST',
    body: JSON.stringify(input),
  });
}

export interface AdminClusterMCPServer {
  id: string;
  name: string;
  description: string;
  enabled: boolean;
  global: boolean;
  auto_run: boolean;
  tool_count: number;
  effective: boolean;
  overridden: boolean;
}

export async function fetchAdminClusterMCPServers(
  clusterId: string,
): Promise<{ servers: AdminClusterMCPServer[] }> {
  return api<{ servers: AdminClusterMCPServer[] }>(
    `/api/v1/admin/clusters/${encodeURIComponent(clusterId)}/mcp-servers`,
  );
}

export async function saveAdminClusterMCPServers(
  clusterId: string,
  servers: { id: string; included: boolean }[],
): Promise<{ servers: AdminClusterMCPServer[] }> {
  return api<{ servers: AdminClusterMCPServer[] }>(
    `/api/v1/admin/clusters/${encodeURIComponent(clusterId)}/mcp-servers`,
    { method: 'PUT', body: JSON.stringify({ servers }) },
  );
}
