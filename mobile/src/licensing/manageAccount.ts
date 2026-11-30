import { siteApk } from '../update/siteApk';
import { config } from './config';

// « Gérer mon compte » (#164): the website APK opens the customer area on
// kergui.click. The app Google Play installed has no way out to it (RFC-006,
// decision of 2026-11-21), the demo has no account, and a build without a
// hub has no account features: null, and nothing is shown.

/** The customer area's address, or null when this app shows no way to it. */
export function manageAccountUrl({ demo }: { demo: boolean }): string | null {
  if (demo || !config.hubUrl || !config.accountUrl || !siteApk()) return null;
  return config.accountUrl;
}
