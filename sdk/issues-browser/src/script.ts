// The script tag: <script src="…/script.js" data-key="gib_…"></script>.
// The page can use the client as window.gregaleIssues.
import { initIssues, type Issues } from './index.js';

declare global {
  interface Window {
    gregaleIssues?: Issues;
  }
}

const data = (document.currentScript as HTMLScriptElement | null)?.dataset;
if (data) {
  window.gregaleIssues = initIssues({
    key: data.key ?? '',
    ...(data.deployment ? { deploymentId: data.deployment } : {}),
    ...(data.user ? { userId: data.user } : {}),
    activity: data.activity !== 'off',
    debug: data.debug !== undefined,
  });
}
