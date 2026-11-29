/* eslint-disable import/first -- the mocks must come before the modules they replace */
// Réglages say what the box is (#124, audit L3): « Box : ZTE F6600P », the
// model discovery found. Its address, its certificate's fingerprint and the
// app's version wait, closed, under « Détails techniques ». The backups have
// their own screen, « Paramètres de sauvegarde », opened from a row like
// « Compte » (#134, #138), and the visitors' networks left for the Wi-Fi tab.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { View } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

const mockStackTitle = jest.fn();
jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn(), canGoBack: () => true },
  Stack: { Screen: ({ options }: { options?: { title?: string } }) => (mockStackTitle(options?.title), null) },
  useFocusEffect: (cb: () => void) => jest.requireActual('react').useEffect(cb, [cb]),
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
const mockDiscover = jest.fn();
const mockLock = jest.fn();
jest.mock('../core/client', () => ({
  api: { discover: () => mockDiscover(), wifiLock: () => mockLock() },
  core: { version: () => 'v9' },
  ApiError: class {},
}));
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test', publicKeys: [] } }));
// Stand-ins that say where they are drawn (their own tests drive them).
jest.mock('../ui/ImportBackup', () => ({
  ImportBackup: () => jest.requireActual('react').createElement(jest.requireActual('react-native').View, { testID: 'settings-export-backup' }),
}));
jest.mock('../ui/HubBackup', () => ({
  HubBackup: () => jest.requireActual('react').createElement(jest.requireActual('react-native').View, { testID: 'settings-hub-backup' }),
}));
jest.mock('../ui/BoxPasswordSetting', () => ({ BoxPasswordSetting: () => null }));
jest.mock('../licensing/useGate', () => ({ useGate: () => ({ tier: 'basic', demo: false, can: () => true, guard: jest.fn() }) }));

import { router } from 'expo-router';

import Settings from '../app/(tabs)/settings';
import BackupScreen from '../app/backup';
import { formatFingerprint } from '../lib/format';
import { useSession } from '../session/store';
import { fontStyles } from '../ui/theme';

const PIN = 'ab:cd:ef:01:23:45:67:89';
const BOX = 'https://192.168.1.1';

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) out.push(...(typeof c === 'string' ? [c] : texts(c)));
  return out;
}

let root: Root | null = null;
const settle = async () => {
  for (let i = 0; i < 10; i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 5))));
};
const all = (id: string) => root!.container.queryAll((n) => n.props.testID === id);
const text = () => texts(root!.container).join('\n');
const press = async (id: string) => {
  let node: TestInstance | null | undefined = all(id).find((n) => typeof n.props.onClick === 'function' || typeof n.props.onPress === 'function') ?? all(id)[0];
  while (node && typeof node.props.onPress !== 'function' && typeof node.props.onClick !== 'function') node = node.parent;
  if (!node) throw new Error(`no ${id}`);
  const ev = { nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined };
  await act(async () => void (node.props.onClick ?? node.props.onPress)(ev));
  await settle();
};

async function render() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={qc}>
        <PaperProvider settings={{ icon: ({ name }) => <View testID={`icon-${name}`} /> }}>
          <Settings />
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  await settle();
}

beforeEach(() => {
  mockDiscover.mockReset().mockResolvedValue({ Vendor: 'ZTE', Model: 'F6600P', Reachable: true });
  // A box that can reserve its Wi-Fi (#108): its visitors' networks are
  // offered, in the Wi-Fi tab only (#134).
  mockLock.mockReset().mockResolvedValue({
    state: 'open',
    aps: [{ id: 'DEV.WIFI.AP1', band: '2.4GHz', name: 'MonWiFi-2G', mode: 'Disabled', visitors: false }],
    household_aps: ['DEV.WIFI.AP1'],
    visitor_aps: [],
    visitors_closed: false,
    window: { until: '', minutes_left: 0, can_extend: false },
    allowed: 0,
    places: 32,
    places_known: true,
    found_open: false,
    intended: false,
    since: '',
    cut: [],
  });
});

/** The nodes between one and the screen's root. */

afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
});

test('the box by its model; the address, the fingerprint and the version folded away', async () => {
  useSession.setState({ session: { mode: 'router', routerUrl: BOX, pin: PIN, model: 'ZTE F6600P' } });
  await render();
  expect(text()).toContain('Box : ZTE F6600P');
  // Closed: none of the technical is on screen.
  expect(all('settings-technical').length).toBeGreaterThan(0);
  expect(text()).toContain('Détails techniques');
  expect(text()).not.toContain(BOX);
  expect(text()).not.toContain(formatFingerprint(PIN));
  expect(text()).not.toMatch(/moteur/);
  // The model came from the session: discovery is not asked again.
  expect(mockDiscover).not.toHaveBeenCalled();

  await press('settings-technical');
  expect(text()).toContain(BOX);
  expect(text()).toContain(formatFingerprint(PIN));
  expect(text()).toContain('Version 0.2.0 · moteur v9');
  // The fingerprint in the site's monospace (#128).
  const fp = root!.container.queryAll((n) => texts(n).join('') === formatFingerprint(PIN));
  expect(fp.some((n) => JSON.stringify(n.props.style ?? null).includes(String(fontStyles.mono.fontFamily)))).toBe(true);
});

test('a session from before the model was kept: discovery names the box', async () => {
  useSession.setState({ session: { mode: 'router', routerUrl: BOX, pin: PIN } });
  await render();
  expect(mockDiscover).toHaveBeenCalled();
  expect(text()).toContain('Box : ZTE F6600P');
});

test('the box does not answer and the model is unknown: « Box », nothing made up', async () => {
  mockDiscover.mockRejectedValue(new Error('router unreachable'));
  useSession.setState({ session: { mode: 'router', routerUrl: BOX, pin: PIN } });
  await render();
  expect(text()).not.toContain('Box :');
  expect(texts(all('settings-box-model')[0]).join('')).toBe('Box');
});

test('the demo folds its version away too', async () => {
  useSession.setState({ session: { mode: 'demo' } });
  await render();
  expect(text()).toContain('Mode démo');
  expect(text()).not.toMatch(/moteur/);
  await press('settings-technical');
  expect(text()).toContain('Version 0.2.0 · moteur v9');
  expect(mockDiscover).not.toHaveBeenCalled();
});

// « Paramètres de sauvegarde » is a row like « Compte » (#138): same look,
// a chevron, and its own screen with every backup item.
// The icons are drawn as views named after them, so a row's look can be read.
const iconsIn = (id: string) => {
  const row = all(id)[0];
  if (!row) throw new Error(`no row ${id}`);
  return row.queryAll((n) => typeof n.props.testID === 'string' && n.props.testID.startsWith('icon-')).map((n) => n.props.testID as string);
};

test('« Paramètres de sauvegarde »: a row like « Compte », to its own screen (#138)', async () => {
  useSession.setState({ session: { mode: 'router', routerUrl: BOX, pin: PIN, model: 'ZTE F6600P' } });
  await render();
  // Like « Compte »: an icon on the left, the chevron on the right, a title
  // and a line under it.
  const backup = iconsIn('settings-backup');
  const account = iconsIn('settings-account');
  expect(account).toEqual(['icon-account-circle-outline', 'icon-chevron-right']);
  expect(backup).toEqual(['icon-backup-restore', 'icon-chevron-right']);
  expect(texts(all('settings-backup')[0])).toEqual(['Paramètres de sauvegarde', 'Sauvegarde sur Kergui, copie à télécharger, export et import.']);
  // The items wait on that screen, not in Réglages.
  expect(all('settings-hub-backup')).toHaveLength(0);
  expect(all('settings-export-backup')).toHaveLength(0);
  expect(text().match(/Paramètres de sauvegarde/g)).toHaveLength(1);
  await press('settings-backup');
  expect(router.push).toHaveBeenCalledWith('/backup');
});

async function renderBackup() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={qc}>
        <PaperProvider settings={{ icon: () => null }}>
          <BackupScreen />
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  await settle();
}

test('the « Paramètres de sauvegarde » screen: the hub backup, then export and import', async () => {
  useSession.setState({ session: { mode: 'router', routerUrl: BOX, pin: PIN, model: 'ZTE F6600P' } });
  await renderBackup();
  expect(all('backup-screen').length).toBeGreaterThan(0);
  expect(all('settings-hub-backup').length).toBeGreaterThan(0);
  expect(all('settings-export-backup').length).toBeGreaterThan(0);
  expect(mockStackTitle).toHaveBeenCalledWith('Paramètres de sauvegarde');
});

test('the demo: the hub backup on that screen, no import of a .zip', async () => {
  useSession.setState({ session: { mode: 'demo' } });
  await renderBackup();
  expect(all('settings-hub-backup').length).toBeGreaterThan(0);
  expect(all('settings-export-backup')).toHaveLength(0);
});

test('« Réseaux des visiteurs » left Réglages for the Wi-Fi tab (#134)', async () => {
  useSession.setState({ session: { mode: 'router', routerUrl: BOX, pin: PIN, model: 'ZTE F6600P' } });
  await render();
  await settle();
  expect(all('settings-visitors')).toHaveLength(0);
  expect(text()).not.toContain('Réseaux des visiteurs');
});
