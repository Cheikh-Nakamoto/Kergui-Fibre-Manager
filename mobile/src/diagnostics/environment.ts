import Constants from 'expo-constants';
import { getLocales } from 'expo-localization';
import { Platform } from 'react-native';

import KerguiCore from '../../modules/kergui-core';
import { localNetworkState } from '../lib/localNetwork';
import { siteApk } from '../update/siteApk';
import type { ReportApp, ReportDevice } from './reports';

// What an error report (#175) says of the app and the phone: the build the
// release workflow numbered, where it came from (Play or the website's APK),
// and the phone as Platform.constants describes it. No new native module:
// the network's kind comes from the app's own core module.

const cut = (v: unknown) => (typeof v === 'string' || typeof v === 'number' ? String(v).slice(0, 64) : undefined);

/** The app's version, build number and channel. */
export function appInfo(): ReportApp {
  const cfg = Constants.expoConfig;
  const raw = String(cfg?.version ?? '');
  const version = /^[0-9A-Za-z._+-]{1,32}$/.test(raw) ? raw : '0';
  const n = Platform.OS === 'ios' ? Number(cfg?.ios?.buildNumber) : Number(cfg?.android?.versionCode);
  const build = Number.isFinite(n) && n >= 1 ? Math.trunc(n) : 1;
  let channel: ReportApp['channel'] = 'dev';
  if (!__DEV__) channel = siteApk() ? 'website' : Platform.OS === 'android' ? 'play' : 'dev';
  return { version, build, channel };
}

/** The phone: its system, maker, model and language. */
export function deviceInfo(): ReportDevice {
  const c = (Platform.constants ?? {}) as Record<string, unknown>;
  let locale: string | undefined;
  try {
    locale = cut(getLocales()[0]?.languageTag);
  } catch {
    locale = undefined;
  }
  if (Platform.OS === 'ios') {
    return { platform: 'ios', os: cut(c.osVersion), manufacturer: 'Apple', model: cut(c.interfaceIdiom), locale };
  }
  return {
    platform: 'android',
    os: cut(c.Release ?? Platform.Version),
    manufacturer: cut(c.Manufacturer),
    model: cut(c.Model),
    locale,
  };
}

/** wifi, cellular, ethernet, other, none, or unknown. */
export function networkKind(): string {
  try {
    const kind = KerguiCore.networkKind?.();
    if (kind) return kind;
    return KerguiCore.onUnmeteredNetwork?.() ? 'wifi' : 'unknown';
  } catch {
    return 'unknown';
  }
}

/** The permissions that decide whether the box can be reached. */
export async function permissions(): Promise<Record<string, unknown>> {
  return { localNetwork: await localNetworkState() };
}
