export type ClusterTab = 'manage' | 'console' | 'access';

export type AppRoute =
  | { name: 'home' }
  | { name: 'myKubeconfigs' }
  | { name: 'cluster'; clusterID: string; tab: ClusterTab | null; conversation: string }
  | { name: 'legacyConsole'; clusterID: string; conversation: string }
  | { name: 'consoleHome' }
  | { name: 'admin'; path: string }
  | {
      name: 'assistantDebug';
      runID: string;
      filter: AssistantDebugFilter;
    }
  | { name: 'settings'; path: string };

/** The runs list filters carried in the URL so opening a run and coming back keeps them. */
export interface AssistantDebugFilter {
  conversation: string;
  user: string;
}

export const ASSISTANT_DEBUG_PATH = '/admin/assistant-debug';

interface HashParts {
  path: string;
  params: URLSearchParams;
}

function splitHash(hash: string): HashParts {
  const raw = hash.startsWith('#') ? hash.slice(1) : hash;
  const queryAt = raw.indexOf('?');
  const path = queryAt === -1 ? raw : raw.slice(0, queryAt);
  const query = queryAt === -1 ? '' : raw.slice(queryAt + 1);
  return { path, params: new URLSearchParams(query) };
}

function clusterIDFromPath(value: string): string {
  try {
    return decodeURIComponent(value);
  } catch {
    return '';
  }
}

/** Parse a location hash into the workspace route model. */
export function parseHash(hash: string): AppRoute {
  const { path, params } = splitHash(hash);
  const conversation = params.get('conversation') ?? '';

  if (path === '' || path === '/') return { name: 'home' };
  if (path === '/access') return { name: 'myKubeconfigs' };

  if (path === '/console') {
    const clusterID = params.get('cluster') ?? '';
    return clusterID
      ? { name: 'legacyConsole', clusterID, conversation }
      : { name: 'consoleHome' };
  }

  if (path === ASSISTANT_DEBUG_PATH || path.startsWith(`${ASSISTANT_DEBUG_PATH}/`)) {
    const runID = path.startsWith(`${ASSISTANT_DEBUG_PATH}/run/`)
      ? clusterIDFromPath(path.slice(`${ASSISTANT_DEBUG_PATH}/run/`.length))
      : '';
    return {
      name: 'assistantDebug',
      runID,
      filter: {
        conversation: params.get('conversation_id') ?? '',
        user: params.get('user_id') ?? '',
      },
    };
  }

  if (path === '/admin' || path.startsWith('/admin/')) {
    return { name: 'admin', path };
  }
  if (path === '/settings' || path.startsWith('/settings/')) {
    return { name: 'settings', path };
  }

  const parts = path.split('/').filter(Boolean);
  if (parts[0] === 'cluster' && parts[1]) {
    const clusterID = clusterIDFromPath(parts[1]);
    if (!clusterID) return { name: 'home' };
    const tab = parts[2];
    return {
      name: 'cluster',
      clusterID,
      tab: tab === 'manage' || tab === 'console' || tab === 'access' ? tab : null,
      conversation,
    };
  }

  return { name: 'home' };
}

/** Build a cluster tab hash, preserving the conversation when present. */
export function clusterTabHash(clusterID: string, tab: ClusterTab, conversation = ''): string {
  const params = new URLSearchParams();
  if (conversation) params.set('conversation', conversation);
  const query = params.toString();
  return `#/cluster/${encodeURIComponent(clusterID)}/${tab}${query ? `?${query}` : ''}`;
}

/** Inverse of parseHash for every route family. */
export function routeHash(route: AppRoute): string {
  switch (route.name) {
    case 'home':
      return '#/';
    case 'myKubeconfigs':
      return '#/access';
    case 'consoleHome':
      return '#/console';
    case 'cluster':
      if (route.tab) return clusterTabHash(route.clusterID, route.tab, route.conversation);
      return `#/cluster/${encodeURIComponent(route.clusterID)}${
        route.conversation
          ? `?${new URLSearchParams({ conversation: route.conversation }).toString()}`
          : ''
      }`;
    case 'legacyConsole': {
      const params = new URLSearchParams({ cluster: route.clusterID });
      if (route.conversation) params.set('conversation', route.conversation);
      return `#/console?${params.toString()}`;
    }
    case 'assistantDebug': {
      const params = new URLSearchParams();
      if (route.filter.conversation) params.set('conversation_id', route.filter.conversation);
      if (route.filter.user) params.set('user_id', route.filter.user);
      const query = params.toString();
      const base = route.runID
        ? `${ASSISTANT_DEBUG_PATH}/run/${encodeURIComponent(route.runID)}`
        : ASSISTANT_DEBUG_PATH;
      return `#${base}${query ? `?${query}` : ''}`;
    }
    case 'admin':
    case 'settings':
      return `#${route.path}`;
  }
}
