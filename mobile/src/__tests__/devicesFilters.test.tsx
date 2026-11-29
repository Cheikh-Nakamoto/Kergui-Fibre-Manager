/* eslint-disable import/first -- the mocks must come before the modules they replace */
// Issue #148, Appareils: the filter tabs were cut at 1080 px (« Appareils … »,
// « Bloqués (1… »): a tab's label now takes two lines when it needs them,
// whole. And the line above them counts the blocked devices as the
// « Bloqués » tab does, not « 0 bloqué » above « Bloqués (12) ».
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { Text } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn() },
  Stack: { Screen: () => null },
  useLocalSearchParams: () => ({}),
}));
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async () => null,
  setItemAsync: async () => undefined,
  deleteItemAsync: async () => undefined,
}));
jest.mock('../alerts/alerts', () => ({ checkNewDevices: async () => 0, enforceAutoReject: async () => 0 }));
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test', publicKeys: [] } }));

import KerguiCore from '../../modules/kergui-core';
import Devices from '../app/(tabs)/devices';
import { useSession } from '../session/store';

const request = KerguiCore.request as jest.Mock;

const device = (mac: string, name: string, extra: object = {}) => ({
  MAC: mac,
  IP: '192.168.1.10',
  Hostname: name,
  CustomName: '',
  Vendor: '',
  SSID: 'MonWiFi-2G',
  Connected: true,
  Blocked: false,
  NewlySeen: false,
  ...extra,
});

const PC = device('ac:bb:cc:00:00:22', 'Laptop-Bureau');
const TV = device('ac:bb:cc:00:00:33', 'TV-Salon');
// Eleven blocked away from the network and one whose Wi-Fi is cut.
const AWAY = Array.from({ length: 11 }, (_, i) => ({
  mac: `de:ad:be:ef:00:${10 + i}`,
  name: `Ancien-${i}`,
  last_seen: '',
  present: false,
  firewall: true,
  wifi: false,
  by_kergui: true,
}));
const CUT = 'ac:bb:cc:00:00:44';

function box() {
  request.mockImplementation(async (method: string, path: string) => {
    if (method === 'GET' && path === '/api/devices') return { status: 200, body: JSON.stringify([PC, TV]) };
    if (method === 'GET' && path === '/api/wifi/blocked') return { status: 200, body: JSON.stringify([CUT]) };
    if (method === 'GET' && path === '/api/blocked') return { status: 200, body: JSON.stringify({ devices: AWAY }) };
    if (method === 'POST' && path === '/api/usage/sample') return { status: 200, body: '{}' };
    return { status: 404, body: '{"error":"not found"}' };
  });
}

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) {
    if (typeof c === 'string') out.push(c);
    else out.push(...texts(c));
  }
  return out;
}

const iconAsText = ({ name }: { name: string }) => <Text>{`icon:${name}`}</Text>;

let root: Root | null = null;
let qc: QueryClient | null = null;

async function settle(until: () => boolean = () => false) {
  for (let i = 0; i < 50 && !until(); i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 10))));
}

const byId = (id: string) => root!.container.queryAll((n) => n.props.testID === id)[0];
const text = () => texts(root!.container).join('\n');

async function render() {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } } });
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={qc!}>
        <PaperProvider settings={{ icon: iconAsText }}>
          <Devices />
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  await settle(() => text().includes('Bloqués (12)'));
}

beforeEach(() => {
  request.mockReset();
  box();
  useSession.setState({ session: { mode: 'router', routerUrl: 'http://192.168.1.1', pin: '' } });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
});

test('the line counts the blocked devices the « Bloqués » tab counts', async () => {
  await render();
  expect(text()).toContain('Bloqués (12)');
  expect(text()).toContain('2 connectés · 12 bloqués · 0 nouveau');
  expect(text()).not.toContain('0 bloqué ·');
});

test('each tab’s label is whole, on two lines when it needs them', async () => {
  await render();
  const label = (id: string) => byId(`${id}-label`);
  for (const [id, words] of [
    ['devices-filter-connected', 'Appareils (2)'],
    ['devices-filter-blocked', 'Bloqués (12)'],
  ] as const) {
    const node = label(id);
    expect(node).toBeDefined();
    expect(texts(node).join('')).toBe(words);
    // Never cut to one line: the words wrap under each other.
    expect(node.props.numberOfLines).toBe(2);
    // The tab says its whole label to a screen reader, and whether it is on.
    expect(byId(id).props.accessibilityLabel).toBe(words);
  }
  expect(byId('devices-filter-connected').props.accessibilityState).toMatchObject({ selected: true });
  expect(byId('devices-filter-blocked').props.accessibilityState).toMatchObject({ selected: false });
});

test('a tab still switches the list', async () => {
  await render();
  const tab = byId('devices-filter-blocked');
  await act(async () => void tab.props.onClick({ nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined }));
  await settle(() => !!byId('devices-absent-section'));
  expect(byId('devices-absent-section')).toBeDefined();
  expect(byId('devices-filter-blocked').props.accessibilityState).toMatchObject({ selected: true });
});
