# k8s-access web UI

React + TypeScript + Vite + Ant Design. The production build is written to
`internal/portal/static/` and embedded in the portal Go binary.

```bash
cd web
npm ci
npm run dev        # http://127.0.0.1:5173, proxies /k8s-access to :8080
npm run build      # writes ../internal/portal/static
npm run test:e2e   # Playwright, uses installed Chrome
```

The portal replaces `__K8S_ACCESS_BASE_PATH_VALUE__` and
`__K8S_ACCESS_OIDC_ENABLED_VALUE__` when it serves `index.html`.

`e2e/live.spec.ts` is the opt-in deployed smoke test. Set `E2E_BASE_URL`,
`E2E_EMAIL` and `E2E_PASSWORD`; it logs in when the deployment uses local auth.
An OIDC redirect is skipped because live IdP login is not automated.

Do not store tokens in `localStorage`, `sessionStorage` or cookies. The
kubeconfig YAML is kept in React state only while its dialog is open; downloads
are created from the authenticated API response.
