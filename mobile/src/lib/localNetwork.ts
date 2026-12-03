import { PermissionsAndroid, Platform, type Permission } from 'react-native';

/**
 * Android 17 (API 37) closes the home network to an app until the user
 * grants « Appareils à proximité / réseau local »: without it, every
 * connection to 192.168.1.1 times out, as if the box were not there. The
 * manifest declares it (app.json); this asks for it at run time.
 */
export const LOCAL_NETWORK = 'android.permission.ACCESS_LOCAL_NETWORK' as Permission;
export const LOCAL_NETWORK_API = 37;

/** Whether this phone needs the run-time permission at all. */
export function needsLocalNetwork(): boolean {
  return Platform.OS === 'android' && Number(Platform.Version) >= LOCAL_NETWORK_API;
}

/**
 * True when the app may reach the box: granted now, granted before, or a
 * phone that does not ask. Never throws: a permission call that fails says
 * false, and the connection screen says why.
 */
export async function askLocalNetwork(): Promise<boolean> {
  if (!needsLocalNetwork()) return true;
  try {
    if (await PermissionsAndroid.check(LOCAL_NETWORK)) return true;
    return (await PermissionsAndroid.request(LOCAL_NETWORK)) === PermissionsAndroid.RESULTS.GRANTED;
  } catch {
    return false;
  }
}

/**
 * The permission as it stands, without asking (#175, the error reports):
 * not_needed on a phone that does not ask for it.
 */
export async function localNetworkState(): Promise<'granted' | 'denied' | 'not_needed' | 'unknown'> {
  if (!needsLocalNetwork()) return 'not_needed';
  try {
    return (await PermissionsAndroid.check(LOCAL_NETWORK)) ? 'granted' : 'denied';
  } catch {
    return 'unknown';
  }
}
