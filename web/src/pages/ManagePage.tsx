import { useEffect, useRef, useState } from 'react';
import { Alert, Button } from 'antd';
import { BASE_PATH } from '../api';
import { useLanguage, useT } from '../i18n';
import { clusterTabHash } from '../routes';

/** How long a document that never fires `load` may block the pane, in milliseconds. */
const MANAGE_LOAD_TIMEOUT_MS = 10_000;

/** Session-scoped key holding the last Headlamp route for one cluster. */
const MANAGE_PATH_KEY_PREFIX = 'k8s-access.manage.path.';

interface ManagePageProps {
  /** The cluster this pane is scoped to; the iframe never switches clusters. */
  cluster: { id: string; name: string };
}

/** The Headlamp route to restore for a cluster, or `/` when none is stored. */
function savedManagePath(clusterID: string): string {
  try {
    const value = window.sessionStorage.getItem(`${MANAGE_PATH_KEY_PREFIX}${clusterID}`);
    if (value && value.startsWith('/') && !value.startsWith('//')) return value;
  } catch {
    // Session storage can be blocked; start at the Headlamp root.
  }
  return '/';
}

export default function ManagePage({ cluster }: ManagePageProps) {
  const t = useT();
  const { language } = useLanguage();
  const shownLanguage = useRef(language);
  // The iframe is unmounted while the error pane shows, so retrying mounts a fresh
  // document and restarts the load timer.
  const [failed, setFailed] = useState(false);
  const [loaded, setLoaded] = useState(false);
  const frameRef = useRef<HTMLIFrameElement | null>(null);
  const clusterRoot = `${BASE_PATH}/headlamp/c/${encodeURIComponent(cluster.name)}`;
  const [src, setSrc] = useState(() => `${clusterRoot}${savedManagePath(cluster.id)}`);

  // Headlamp navigates with the History API, which fires no event the parent can
  // observe. Poll the same-origin iframe and remember its route in sessionStorage so a
  // browser refresh (or a later visit to Manage) reopens the same page instead of the
  // Headlamp root.
  useEffect(() => {
    const key = `${MANAGE_PATH_KEY_PREFIX}${cluster.id}`;
    let last = '';
    const capture = () => {
      const win = frameRef.current?.contentWindow;
      if (!win) return;
      try {
        const { pathname, search, hash } = win.location;
        if (!pathname.startsWith(clusterRoot)) return;
        const relative = pathname.slice(clusterRoot.length) || '/';
        if (!relative.startsWith('/')) return;
        const value = `${relative}${search}${hash}`;
        if (value === last) return;
        last = value;
        window.sessionStorage.setItem(key, value);
      } catch {
        // The document may be mid-navigation; the next poll retries.
      }
    };
    const timer = window.setInterval(capture, 500);
    return () => window.clearInterval(timer);
  }, [cluster.id, clusterRoot]);

  // The proxy script reads the portal language before Headlamp starts, so a language
  // switch needs a fresh document. Restore the page Headlamp was showing.
  useEffect(() => {
    if (shownLanguage.current === language) return;
    shownLanguage.current = language;
    setFailed(false);
    setLoaded(false);
    setSrc(`${clusterRoot}${savedManagePath(cluster.id)}`);
  }, [language, clusterRoot, cluster.id]);

  useEffect(() => {
    if (loaded || failed) return;
    const timer = window.setTimeout(() => setFailed(true), MANAGE_LOAD_TIMEOUT_MS);
    return () => window.clearTimeout(timer);
  }, [loaded, failed]);

  if (failed) {
    return (
      <div className="manage-unavailable">
        <Alert
          type="warning"
          showIcon
          message={t.manage.unavailableTitle}
          description={t.manage.unavailableDescription}
        />
        <div className="manage-unavailable-actions">
          <Button
            type="primary"
            onClick={() => {
              setFailed(false);
              setLoaded(false);
              setSrc(`${clusterRoot}${savedManagePath(cluster.id)}`);
            }}
          >
            {t.common.retry}
          </Button>
          <a href={clusterTabHash(cluster.id, 'console')}>{t.manage.openConsole}</a>
          <a href={clusterTabHash(cluster.id, 'access')}>{t.manage.openAccess}</a>
        </div>
      </div>
    );
  }

  return (
    <iframe
      key={language}
      ref={frameRef}
      className="manage-frame"
      title={t.manage.frameTitle(cluster.name)}
      src={src}
      onLoad={() => setLoaded(true)}
    />
  );
}
