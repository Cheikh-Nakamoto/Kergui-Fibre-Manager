import KerguiCore from '../../modules/kergui-core';

// The website APK (#74, #164), told apart from the app Google Play installed.
// Only that build carries the native self-update flag (plugins/withSelfUpdate.js,
// absent from the Play bundle), and an app the Play Store installed is never
// treated as it, whatever its flag. The self-update and « Gérer mon compte »
// both ask here.

export const PLAY_STORE = 'com.android.vending';

/** True for the website APK: the native flag, and an installer other than the Play Store. */
export function siteApk(): boolean {
  const info = KerguiCore.selfUpdateInfo?.();
  return !!info?.allowed && info.installer !== PLAY_STORE;
}
