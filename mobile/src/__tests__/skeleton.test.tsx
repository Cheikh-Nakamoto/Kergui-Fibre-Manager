/* eslint-disable import/first -- the mocks must come before the modules they replace */
// Loading (#135): on a first load, with nothing to show yet, the screen
// draws the grey shape of what is coming instead of an empty screen or a
// spinner. One label read « Chargement… », the blocks hidden from the screen
// reader, a light pulse unless the phone asks for less motion. Never over
// data already there: a refresh keeps the list on screen.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { readFileSync } from 'fs';
import { join } from 'path';
import { act, type ReactNode } from 'react';
import { AccessibilityInfo, Animated, Text } from 'react-native';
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
import UsageTab from '../app/(tabs)/usage';
import WiFi from '../app/(tabs)/wifi';
import Journal from '../app/journal';
import { useSession } from '../session/store';
import { DevicesSkeleton, Skeleton } from '../ui/Skeleton';

const request = KerguiCore.request as jest.Mock;
const journal = KerguiCore.journal as jest.Mock;
const reduceMotion = AccessibilityInfo.isReduceMotionEnabled as jest.Mock;
const motionListener = AccessibilityInfo.addEventListener as jest.Mock;
const LOADING = 'Chargement…';

const PC = {
  ID: 'ac:bb:cc:00:00:22', MAC: 'ac:bb:cc:00:00:22', IP: '192.168.1.10', Hostname: 'Laptop-Bureau', CustomName: '', Vendor: '',
  SSID: 'MonWiFi-2G', FirstSeen: '', LastSeen: '', Connected: true, Blocked: false, NewlySeen: false,
};
const SSID = { id: 'DEV.WIFI.AP1', alias: 'SSID1', band: '2.4GHz', name: 'MonWiFi-2G', enabled: true, hidden: false, security: 'WPA2-PSK-AES' };
const USAGE = [{ mac: PC.MAC, period: '2026-11', bytes: 2_500_000_000, sent: 500_000_000, received: 2_000_000_000 }];

/** A box that answers only once let through: the first load, then a refresh, held as long as needed. */
function slowBox() {
  let open: () => void = () => undefined;
  let gate = new Promise<void>((ok) => (open = ok));
  const answers: Record<string, unknown> = {
    'GET /api/devices': [PC],
    'GET /api/wifi/blocked': [],
    'GET /api/wifi/ssids': [SSID],
    'GET /api/usage': USAGE,
    'POST /api/usage/sample': { devices: 1, bytes: 0, baseline: false },
  };
  request.mockImplementation(async (method: string, path: string) => {
    const body = answers[`${method} ${path}`];
    if (body === undefined) return { status: 404, body: '{"error":"not found"}' };
    await gate;
    return { status: 200, body: JSON.stringify(body) };
  });
  journal.mockImplementation(async () => {
    await gate;
    return JSON.stringify([{ seq: 1, time: '2026-11-28T10:00:00Z', level: 'INFO', msg: 'GET /api/devices 200' }]);
  });
  return {
    open: () => open(),
    /** The next answers wait again. */
    hold: () => {
      gate = new Promise<void>((ok) => (open = ok));
    },
  };
}

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) out.push(...(typeof c === 'string' ? [c] : texts(c)));
  return out;
}
const iconAsText = ({ name }: { name: string }) => <Text>{`icon:${name}`}</Text>;

let root: Root | null = null;
let qc: QueryClient | null = null;

async function settle(until: () => boolean = () => false) {
  for (let i = 0; i < 50 && !until(); i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 10))));
}

async function render(screen: ReactNode) {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={qc!}>
        <PaperProvider settings={{ icon: iconAsText }}>{screen}</PaperProvider>
      </QueryClientProvider>,
    );
  });
  return root;
}

const all = (id: string) => root!.container.queryAll((n) => n.props.testID === id);
const text = () => texts(root!.container).join('\n');

beforeEach(() => {
  request.mockReset();
  journal.mockReset();
  reduceMotion.mockReset().mockResolvedValue(false);
  motionListener.mockClear();
  useSession.setState({ session: { mode: 'router', routerUrl: 'http://192.168.1.1', pin: '' } });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
  jest.restoreAllMocks();
});

describe('the skeleton', () => {
  test('is read once, « Chargement… », as a progress bar; its blocks are hidden from the screen reader', async () => {
    await render(<DevicesSkeleton />);
    const shown = all('skeleton-devices');
    expect(shown.length).toBeGreaterThan(0);
    expect(shown.some((n) => n.props.accessibilityRole === 'progressbar' && n.props.accessibilityLabel === LOADING)).toBe(true);
    // One label: every node that says it is the skeleton itself.
    const said = root!.container.queryAll((n) => typeof n.props.accessibilityLabel === 'string');
    expect(said.every((n) => n.props.testID === 'skeleton-devices')).toBe(true);
    // The blocks: hidden on Android and on iOS, and no text in them.
    const hidden = root!.container.queryAll((n) => n.props.importantForAccessibility === 'no-hide-descendants');
    expect(hidden.length).toBeGreaterThan(0);
    expect(hidden.some((n) => n.props.accessibilityElementsHidden === true)).toBe(true);
    expect(text()).toBe('');
  });

  test('pulses lightly', async () => {
    const loop = jest.spyOn(Animated, 'loop');
    await render(<Skeleton testID="skeleton-test" />);
    await settle(() => loop.mock.calls.length > 0);
    expect(loop).toHaveBeenCalled();
  });

  test('with « Réduire les animations » on: still blocks, no animation', async () => {
    reduceMotion.mockResolvedValue(true);
    const loop = jest.spyOn(Animated, 'loop');
    await render(<Skeleton testID="skeleton-test" />);
    await settle(() => reduceMotion.mock.calls.length > 0);
    await settle();
    expect(reduceMotion).toHaveBeenCalled();
    expect(loop).not.toHaveBeenCalled();
    expect(all('skeleton-test').length).toBeGreaterThan(0);
  });

  test('turning « Réduire les animations » on while it shows stops the pulse', async () => {
    const stop = jest.fn();
    jest.spyOn(Animated, 'loop').mockImplementation(() => ({ start: jest.fn(), stop, reset: jest.fn() }));
    await render(<Skeleton testID="skeleton-test" />);
    await settle(() => motionListener.mock.calls.some(([name]) => name === 'reduceMotionChanged'));
    await settle();
    const changed = motionListener.mock.calls.find(([name]) => name === 'reduceMotionChanged')![1] as (on: boolean) => void;
    await act(async () => changed(true));
    expect(stop).toHaveBeenCalled();
  });
});

describe('the app start', () => {
  // The root layout is not rendered under Jest (fonts, session, providers):
  // its source is checked, as layoutProviders.test.ts does.
  const src = readFileSync(join(__dirname, '../app/_layout.tsx'), 'utf8');

  test('shows the device list’s skeleton, not a spinner', () => {
    expect(src).not.toMatch(/ActivityIndicator/);
    expect(src).toMatch(/<DevicesSkeleton/);
  });

  test('draws it inside Paper, in the theme’s colours', () => {
    const at = src.indexOf('<DevicesSkeleton');
    expect(at).toBeGreaterThan(src.indexOf('<PaperProvider'));
    expect(at).toBeLessThan(src.indexOf('</PaperProvider>'));
  });
});

// Each screen: the skeleton on a first load, the data once there, and a
// refresh over data keeps the data.
const screens: [string, () => ReactNode, string][] = [
  ['devices', () => <Devices />, 'Laptop-Bureau'],
  ['usage', () => <UsageTab />, '2,5 Go'],
  ['wifi', () => <WiFi />, 'MonWiFi-2G'],
  ['journal', () => <Journal />, 'GET /api/devices 200'],
];

describe.each(screens)('%s', (name, screen, loaded) => {
  const id = `skeleton-${name}`;

  test('first load: the skeleton, read « Chargement… »', async () => {
    const box = slowBox();
    await render(screen());
    await settle(() => all(id).length > 0);
    const shown = all(id);
    expect(shown.length).toBeGreaterThan(0);
    expect(shown.some((n) => n.props.accessibilityRole === 'progressbar' && n.props.accessibilityLabel === LOADING)).toBe(true);
    expect(text()).not.toContain(loaded);
    box.open();
  });

  test('the data arrives: no more skeleton', async () => {
    const box = slowBox();
    await render(screen());
    await settle(() => all(id).length > 0);
    box.open();
    await settle(() => text().includes(loaded));
    expect(text()).toContain(loaded);
    expect(all(id)).toHaveLength(0);
  });

  test('a refresh over data keeps the data, no skeleton', async () => {
    const box = slowBox();
    await render(screen());
    box.open();
    await settle(() => text().includes(loaded));
    box.hold();
    await act(async () => void qc!.refetchQueries());
    await settle(() => all(id).length > 0);
    expect(all(id)).toHaveLength(0);
    expect(text()).toContain(loaded);
    box.open();
  });
});
