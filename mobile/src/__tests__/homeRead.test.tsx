/* eslint-disable import/first -- the mocks must come before the modules they replace */
// One call for a screen's reads (#154). At home Appareils and Wi-Fi opened
// on five reads of the box, one after the other (12 to 15 s on 2026-11-29),
// through the same pages of it. Now the first display and a pull-to-refresh
// ask the core once, GET /api/home, and each read takes its part of the
// answer; the reads after that keep their own rhythm (#155). A part read
// before a write is not used, and a part that answered is a read that
// reached the box (#143). Fake clock.
import { focusManager, QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, useEffect, type ReactNode } from 'react';
import { createRoot, type Root } from 'test-renderer';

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
jest.mock('../features/relayPolicy', () => ({ syncRelayPolicy: async () => undefined }));
jest.mock('../features/hubBackup', () => ({ hubBackup: { tick: async () => undefined, changed: () => undefined } }));
// A hub, but no account: local mode at once, nothing asked of the relay.
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test', publicKeys: [] } }));

import KerguiCore from '../../modules/kergui-core';
import { ApiError, api, home, HOME_KEEP_MS } from '../core/client';
import { boxLinkOf } from '../features/atHome';
import { EVERY } from '../features/cadence';
import { readBox, useBlockedDevices, useDevicesView, useSSIDsView, useWiFiDenied } from '../features/queries';
import { ScreenVisible } from '../features/visible';
import { useWiFiLock } from '../features/wifiLock';
import { useSession } from '../session/store';

const request = KerguiCore.request as jest.Mock;

const HOME = 'GET /api/home';
const DEVICES = 'GET /api/devices';
const BLOCKED = 'GET /api/blocked';
const DENIED = 'GET /api/wifi/blocked';
const SSIDS = 'GET /api/wifi/ssids';
const LOCK = 'GET /api/wifi/lock';
const PARTS = [DEVICES, BLOCKED, DENIED, SSIDS, LOCK];

const lock = {
  state: 'open',
  aps: [],
  household_aps: [],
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
};

const pc = (blocked: boolean) => ({
  MAC: 'ac:bb:cc:00:00:22',
  IP: '192.168.1.10',
  Hostname: 'PC',
  CustomName: '',
  Vendor: '',
  SSID: 'Maison',
  Connected: true,
  Blocked: blocked,
  NewlySeen: false,
});

let calls: string[] = [];
// The box as the core reads it now; the home route answers from it.
let blocked = false;
// Whether the core has GET /api/home (a core from before #154 answers 404).
let hasHome = true;
// While set, GET /api/home waits for it.
let homeGate: Promise<void> | null = null;

function answers(): Record<string, { status: number; body: unknown }> {
  return {
    '/api/devices': { status: 200, body: [pc(blocked)] },
    '/api/blocked': { status: 200, body: { devices: blocked ? [{ mac: 'ac:bb:cc:00:00:22', name: 'PC', firewall: true, wifi: false }] : [] } },
    '/api/wifi/blocked': { status: 200, body: [] },
    '/api/wifi/lock': { status: 200, body: lock },
    '/api/wifi/ssids': { status: 200, body: [{ id: 'AP1', name: 'Maison', enabled: true }] },
  };
}

function box() {
  request.mockImplementation(async (method: string, path: string) => {
    const call = `${method} ${path}`;
    calls.push(call);
    if (call === HOME) {
      if (!hasHome) return { status: 404, body: '{"error":"not found"}' };
      if (homeGate) await homeGate;
      return { status: 200, body: JSON.stringify({ parts: answers() }) };
    }
    const a = method === 'GET' ? answers()[path] : undefined;
    if (a) return { status: a.status, body: JSON.stringify(a.body) };
    if (method === 'POST' && path.endsWith('/block')) {
      blocked = true;
      return { status: 200, body: '{}' };
    }
    if (method === 'GET' && path === '/api/approvals') return { status: 200, body: '{"macs":[],"unsynced":[]}' };
    return { status: 404, body: '{"error":"not found"}' };
  });
}

const count = (call: string) => calls.filter((c) => c === call).length;

async function tick(ms: number) {
  await act(async () => {
    jest.advanceTimersByTime(ms);
  });
  for (let i = 0; i < 8; i++) await act(async () => void (await Promise.resolve()));
}

let root: Root | null = null;
let qc: QueryClient | null = null;
const shown: { devices?: unknown; refetch?: () => Promise<unknown>[] } = {};

/** Appareils and Wi-Fi: what they read from the box. */
function Screen() {
  const devices = useDevicesView();
  const held = useBlockedDevices();
  const denied = useWiFiDenied();
  const ssids = useSSIDsView();
  const wifiLock = useWiFiLock();
  useEffect(() => {
    shown.devices = devices.data?.devices;
    // The tabs' pull-to-refresh at home (app/(tabs)/devices.tsx, wifi.tsx).
    shown.refetch = () => {
      home.arm();
      return [devices.refetch(), held.refetch(), denied.refetch(), ssids.refetch(), wifiLock.refetch()];
    };
  });
  return null;
}

function tree(children: ReactNode) {
  return (
    <QueryClientProvider client={qc!}>
      <ScreenVisible.Provider value={true}>{children}</ScreenVisible.Provider>
    </QueryClientProvider>
  );
}

async function render(children: ReactNode) {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } } });
  root = createRoot();
  await act(async () => root!.render(tree(children)));
  await tick(1000);
}

let hour = 0;
beforeEach(() => {
  jest.useFakeTimers({ now: Date.parse('2026-11-30T10:00:00Z') + hour++ * 3_600_000, doNotFake: ['nextTick', 'setImmediate', 'queueMicrotask'] });
  calls = [];
  blocked = false;
  hasHome = true;
  homeGate = null;
  request.mockReset();
  box();
  focusManager.setFocused(true);
  useSession.setState({ session: { mode: 'router', routerUrl: 'https://192.168.1.1', pin: '' } });
  // As at the app's start: the first display goes in one call.
  home.arm();
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
  focusManager.setFocused(undefined);
  jest.useRealTimers();
});

test('the first display asks the core once for the five reads, the consumption sample not among them', async () => {
  await render(<Screen />);
  expect(count(HOME)).toBe(1);
  for (const c of PARTS) expect(count(c)).toBe(0);
  expect(count('POST /api/usage/sample')).toBe(0);
  expect(shown.devices).toEqual([expect.objectContaining({ MAC: 'ac:bb:cc:00:00:22', Hostname: 'PC' })]);
});

test('after it, each read keeps its own rhythm, on its own route', async () => {
  await render(<Screen />);
  calls = [];
  await tick(EVERY.devices);
  expect(count(HOME)).toBe(0);
  expect(count(DEVICES)).toBe(1);
  expect(count(BLOCKED)).toBe(1);
});

test('a pull-to-refresh asks the core once again', async () => {
  await render(<Screen />);
  await tick(5000);
  calls = [];
  await act(async () => void (await Promise.allSettled(shown.refetch!())));
  await tick(0);
  expect(count(HOME)).toBe(1);
  for (const c of PARTS) expect(count(c)).toBe(0);
});

test('a part read before a write is not used: the read asks again', async () => {
  let open!: () => void;
  homeGate = new Promise<void>((ok) => (open = ok));
  const list = api.blocked();
  await tick(0);
  // A block goes while the core still reads for /api/home.
  await api.block('ac:bb:cc:00:00:22');
  open();
  const got = await list;
  expect(count(BLOCKED)).toBe(1);
  expect(got).toEqual([expect.objectContaining({ mac: 'ac:bb:cc:00:00:22', firewall: true })]);
});

test('a part not taken in time is not used', async () => {
  await api.devices();
  calls = [];
  jest.advanceTimersByTime(HOME_KEEP_MS + 1);
  await api.ssids();
  expect(calls).toEqual([SSIDS]);
});

test('each part is taken once', async () => {
  await api.devices();
  calls = [];
  await api.devices();
  expect(calls).toEqual([DEVICES]);
});

test('a core without the route: each read asks on its own', async () => {
  hasHome = false;
  await render(<Screen />);
  expect(count(HOME)).toBe(1);
  for (const c of PARTS) expect(count(c)).toBe(1);
});

test('a part that failed fails its read, as the route alone would', async () => {
  request.mockImplementation(async (method: string, path: string) => {
    calls.push(`${method} ${path}`);
    const gone = { status: 502, body: { error: 'router unreachable: dial tcp: i/o timeout' } };
    return { status: 200, body: JSON.stringify({ parts: { ...answers(), '/api/devices': gone } }) };
  });
  const e = await api.devices().catch((x: unknown) => x);
  expect(e).toBeInstanceOf(ApiError);
  expect((e as ApiError).status).toBe(502);
  // The others answered.
  await expect(api.ssids()).resolves.toEqual([expect.objectContaining({ id: 'AP1' })]);
});

test('a part that answered is a read that reached the box (#143): a late probe that misses is excused', async () => {
  qc = new QueryClient();
  await readBox(qc, () => api.devices());
  expect(count(HOME)).toBe(1);
  expect(boxLinkOf(qc).probed(false)).toEqual({ home: true, back: false, excused: true });
});

test('the box found gone by the call before: every read fails at once, none asks again', async () => {
  request.mockImplementation(async (method: string, path: string) => {
    calls.push(`${method} ${path}`);
    return { status: 502, body: '{"error":"router unreachable: the box did not answer the call before this one"}' };
  });
  const got = await Promise.allSettled([api.devices(), api.blocked(), api.ssids()]);
  expect(got.map((g) => g.status)).toEqual(['rejected', 'rejected', 'rejected']);
  expect(calls).toEqual([HOME]);
});
