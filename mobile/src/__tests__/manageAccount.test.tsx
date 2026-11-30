/* eslint-disable import/first -- the mocks must come before the modules they replace */
// « Gérer mon compte » (#164): the website APK opens the customer area of
// kergui.click from Réglages and from the Compte screen. The app Google Play
// installed has no way out to it (RFC-006, decision of 2026-11-21): the row
// shows only with the native self-update flag (absent from the Play bundle)
// and an installer that is not the Play Store; never in the demo. One
// function decides, the same one the self-update asks.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { Linking, View } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn(), canGoBack: () => true },
  Stack: { Screen: () => null },
  useFocusEffect: () => undefined,
}));
jest.mock('expo-constants', () => ({ __esModule: true, default: { expoConfig: { version: '0.2.0' } } }));
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async () => null,
  setItemAsync: async () => undefined,
  deleteItemAsync: async () => undefined,
}));
jest.mock('../alerts/alerts', () => ({
  alertsEnabled: async () => false,
  askBatteryUnrestricted: async () => undefined,
  batteryRestricted: () => false,
  nativeWatchAvailable: () => true,
  disableAlerts: async () => undefined,
  forgetKnown: async () => undefined,
}));
jest.mock('../alerts/push', () => ({ pushToken: { forget: async () => undefined, sync: async () => undefined } }));
jest.mock('../alerts/switchOn', () => ({ switchAlertsOn: async () => true }));
jest.mock('../core/client', () => ({
  api: { discover: async () => ({ Vendor: 'ZTE', Model: 'F6600P', Reachable: true }), wifiLock: async () => null, inspect: jest.fn() },
  core: { version: () => 'v9' },
  ApiError: class {},
}));
// The build's hub; the customer area's address stays the real one.
jest.mock('../licensing/config', () => {
  const actual = jest.requireActual('../licensing/config');
  return { ...actual, config: { ...actual.config, hubUrl: 'https://hub.test', publicKeys: [] } };
});
jest.mock('../licensing/hub', () => ({ hub: { subscriptions: async () => [], transfer: jest.fn() } }));
jest.mock('../licensing/deleteAccount', () => ({ DELETE_WORD: 'SUPPRIMER', deleteAccount: jest.fn() }));
jest.mock('../ui/BoxPasswordSetting', () => ({ BoxPasswordSetting: () => null }));

import KerguiCore from '../../modules/kergui-core';
import Settings from '../app/(tabs)/settings';
import AccountScreen from '../app/account';
import { useAccount } from '../licensing/account';
import { licensingConfig, SITE_ACCOUNT_URL } from '../licensing/config';
import { useEntitlement } from '../licensing/entitlement';
import { manageAccountUrl } from '../licensing/manageAccount';
import { useSession } from '../session/store';
import { siteApk } from '../update/siteApk';
import { selfUpdateTarget } from '../update/update';

const native = KerguiCore as unknown as Record<string, jest.Mock | undefined>;
const SITE_INSTALLER = 'com.google.android.packageinstaller';
const PAYMENT_WORDING = /NabooPay|Wave|Orange Money|FCFA|XOF|prix|abonne|payer|[Pp]aiement|acheter|achat|s’abonner|site web/;

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) out.push(...(typeof c === 'string' ? [c] : texts(c)));
  return out;
}

let root: Root | null = null;
const all = (id: string) => root!.container.queryAll((n) => n.props.testID === id);
const settle = async () => {
  for (let i = 0; i < 10; i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 5))));
};
const press = async (id: string) => {
  let node: TestInstance | null | undefined = all(id)[0];
  while (node && typeof node.props.onPress !== 'function' && typeof node.props.onClick !== 'function') node = node.parent;
  if (!node) throw new Error(`no ${id}`);
  const ev = { nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined };
  await act(async () => void (node.props.onClick ?? node.props.onPress)(ev));
  await settle();
};

async function render(Screen: () => React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={qc}>
        <PaperProvider settings={{ icon: ({ name }) => <View testID={`icon-${name}`} /> }}>
          <Screen />
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  await settle();
}

const websiteApk = () => (native.selfUpdateInfo = jest.fn(() => ({ allowed: true, installer: SITE_INSTALLER, build: 41 })));
const box = () => useSession.setState({ session: { mode: 'router', routerUrl: 'https://192.168.1.1', pin: 'ab:cd', model: 'ZTE F6600P' } });

beforeEach(() => {
  native.selfUpdateInfo = undefined;
  jest.spyOn(Linking, 'openURL').mockResolvedValue(undefined);
  useSession.setState({ session: null });
  useAccount.setState({ ready: true, account: { accountId: 'acc_1', phone: '+221771234567', sessionToken: 'kgs_1', expiresAt: 'x' } });
  useEntitlement.setState({
    boxId: 'ZTEG00000001',
    token: null,
    claims: null,
    lifetime: false,
    error: null,
    refreshing: false,
    lastRefresh: Date.now(),
    refresh: jest.fn(async () => undefined),
  });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
  jest.restoreAllMocks();
});

describe('which app is the website APK', () => {
  test('the customer area’s address comes from the configuration', () => {
    expect(SITE_ACCOUNT_URL).toBe('https://kergui.click/compte');
    expect(licensingConfig({}).accountUrl).toBe('https://kergui.click/compte');
  });

  test('the native flag and an installer other than the Play Store', () => {
    expect(siteApk()).toBe(false);
    websiteApk();
    expect(siteApk()).toBe(true);
    native.selfUpdateInfo = jest.fn(() => ({ allowed: true, installer: 'com.android.vending', build: 41 }));
    expect(siteApk()).toBe(false);
    native.selfUpdateInfo = jest.fn(() => ({ allowed: false, installer: '', build: 41 }));
    expect(siteApk()).toBe(false);
  });

  test('the self-update asks the same function', () => {
    native.selfUpdateInfo = jest.fn(() => ({ allowed: true, installer: 'com.android.vending', build: 41 }));
    expect(selfUpdateTarget()).toBeNull();
    websiteApk();
    expect(selfUpdateTarget()).toEqual({ build: 41 });
  });

  test('« Gérer mon compte » only for the website APK, never in the demo', () => {
    expect(manageAccountUrl({ demo: false })).toBeNull();
    websiteApk();
    expect(manageAccountUrl({ demo: false })).toBe('https://kergui.click/compte');
    expect(manageAccountUrl({ demo: true })).toBeNull();
  });
});

describe('Réglages', () => {
  test('the website APK: « Gérer mon compte » near « Compte », to kergui.click/compte', async () => {
    websiteApk();
    box();
    await render(Settings);
    const row = all('settings-manage-account')[0];
    expect(row).toBeDefined();
    const words = texts(row).join('\n');
    expect(words).toContain('Gérer mon compte');
    expect(words).toContain('kergui.click');
    expect(words).not.toMatch(PAYMENT_WORDING);
    expect(row.queryAll((n) => n.props.testID === 'icon-open-in-new')).not.toHaveLength(0);
    // Right under « Compte ».
    const ids = root!.container
      .queryAll((n) => typeof n.props.testID === 'string' && /^settings-[a-z-]+$/.test(n.props.testID) && !n.props.testID.endsWith('-content'))
      .map((n) => n.props.testID as string)
      .filter((id, i, a) => a.indexOf(id) === i);
    expect(ids.indexOf('settings-manage-account')).toBe(ids.indexOf('settings-account') + 1);
    await press('settings-manage-account');
    expect(Linking.openURL).toHaveBeenCalledWith('https://kergui.click/compte');
  });

  test('installed by Google Play: no row', async () => {
    native.selfUpdateInfo = jest.fn(() => ({ allowed: true, installer: 'com.android.vending', build: 41 }));
    box();
    await render(Settings);
    expect(all('settings-account').length).toBeGreaterThan(0);
    expect(all('settings-manage-account')).toHaveLength(0);
  });

  test('no native flag (the Play bundle): no row', async () => {
    native.selfUpdateInfo = jest.fn(() => ({ allowed: false, installer: '', build: 41 }));
    box();
    await render(Settings);
    expect(all('settings-manage-account')).toHaveLength(0);
    native.selfUpdateInfo = undefined;
    await act(async () => root?.unmount());
    await render(Settings);
    expect(all('settings-manage-account')).toHaveLength(0);
  });

  test('the demo: no row, even in the website APK', async () => {
    websiteApk();
    useSession.setState({ session: { mode: 'demo' } });
    await render(Settings);
    expect(all('settings-account').length).toBeGreaterThan(0);
    expect(all('settings-manage-account')).toHaveLength(0);
  });
});

describe('Compte', () => {
  test('the website APK: the same action under the pass', async () => {
    websiteApk();
    box();
    await render(AccountScreen);
    expect(all('account-manage').length).toBeGreaterThan(0);
    expect(texts(all('account-manage')[0]).join('\n')).toContain('Gérer mon compte');
    await press('account-manage');
    expect(Linking.openURL).toHaveBeenCalledWith('https://kergui.click/compte');
  });

  test('installed by Google Play: nothing', async () => {
    native.selfUpdateInfo = jest.fn(() => ({ allowed: true, installer: 'com.android.vending', build: 41 }));
    box();
    await render(AccountScreen);
    expect(all('account-manage')).toHaveLength(0);
    expect(texts(root!.container).join('\n')).not.toContain('Gérer mon compte');
  });

  test('no native flag: nothing', async () => {
    box();
    await render(AccountScreen);
    expect(all('account-manage')).toHaveLength(0);
  });

  test('the demo: nothing, even in the website APK', async () => {
    websiteApk();
    useSession.setState({ session: { mode: 'demo' } });
    await render(AccountScreen);
    expect(all('account-manage')).toHaveLength(0);
    expect(texts(root!.container).join('\n')).not.toContain('Gérer mon compte');
  });
});
