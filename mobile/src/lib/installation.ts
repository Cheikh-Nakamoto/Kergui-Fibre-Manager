import * as Crypto from 'expo-crypto';
import * as SecureStore from 'expo-secure-store';

// This installation's random id: the hub counts the phones a release reaches
// with it (#65, /releases/v1/check) and groups the error reports (#175,
// /diagnostics/v1/reports). Made once, kept in SecureStore; never tied to
// the household, the account or the box.

export const INSTALLATION_ID_KEY = 'kergui.installationId';

/** The id, made on first use: 8 to 64 of A-Z a-z 0-9 - _ (a UUID). */
export async function installationId(): Promise<string> {
  const stored = await SecureStore.getItemAsync(INSTALLATION_ID_KEY).catch(() => null);
  if (stored && /^[A-Za-z0-9_-]{8,64}$/.test(stored)) return stored;
  const id = Crypto.randomUUID();
  await SecureStore.setItemAsync(INSTALLATION_ID_KEY, id).catch(() => undefined);
  return id;
}
