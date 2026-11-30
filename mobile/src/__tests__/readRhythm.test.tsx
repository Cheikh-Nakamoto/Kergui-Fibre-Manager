/* eslint-disable import/first -- the mocks must come before the modules they replace */
// One rhythm per read (#155). At home every read used to go again at the
// same pace, and the consumption sample left with each device list:
// `POST /api/usage/sample` 7 times in one minute on 2026-11-29. Now:
//   - the device list and the blocked lists every 30 s, the networks every
//     5 min, the reserved Wi-Fi every 60 s (10 s while an add window runs);
//   - a screen that is not visible (a tab behind another) reads nothing, and
//     catches up when it shows again;
//   - the consumption is sampled by one timer for the open app, every 60 s,
//     never with a refresh; not at all while the Android watch samples, nor
//     when the relay sampled less than a minute ago;
//   - a pull-to-refresh reads at once (Conso samples first).
// Fake clock.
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
import { EVERY } from '../features/cadence';
import {
  noteRelaySampled,
  useBlockedDevices,
  useDevicesView,
  useSSIDsView,
  useUpdateSSID,
  useUsage,
  useWiFiDenied,
} from '../features/queries';
import { useUsageSampling } from '../features/usageSampling';
import { ScreenVisible } from '../features/visible';
import { useWiFiLock } from '../features/wifiLock';
import { useSession } from '../session/store';

const core = KerguiCore as unknown as Record<string, jest.Mock | undefined>;
const request = KerguiCore.request as jest.Mock;

const DEVICES = 'GET /api/devices';
const BLOCKED = 'GET /api/blocked';
const DENIED = 'GET /api/wifi/blocked';
const SSIDS = 'GET /api/wifi/ssids';
const LOCK = 'GET /api/wifi/lock';
const USAGE = 'GET /api/usage';
const SAMPLE = 'POST /api/usage/sample';
/** What a screen reads periodically: the box's routes, and the core's month. */
const READS = [DEVICES, BLOCKED, DENIED, SSIDS, LOCK, USAGE, SAMPLE];

const lockStatus = (state: string) => ({
  state,
  aps: [],
  household_aps: [],
  visitor_aps: [],
  visitors_closed: false,
  window: state === 'window' ? { until: '2026-11-30T10:30:00Z', minutes_left: 30, can_extend: true } : { until: '', minutes_left: 0, can_extend: false },
  allowed: 0,
  places: 32,
  places_known: true,
  found_open: false,
  intended: state !== 'open',
  since: '',
  cut: [],
});

let calls: string[] = [];
let lockState = 'closed';

function box() {
  request.mockImplementation(async (method: string, path: string) => {
    const call = `${method} ${path}`;
    calls.push(call);
    if (call === DEVICES) {
      return { status: 200, body: JSON.stringify([{ MAC: 'ac:bb:cc:00:00:22', IP: '192.168.1.10', Hostname: 'PC', CustomName: '', Vendor: '', SSID: 'Maison', Connected: true, Blocked: false, NewlySeen: false }]) };
    }
    if (call === BLOCKED) return { status: 200, body: '{"devices":[]}' };
    if (call === DENIED) return { status: 200, body: '[]' };
    if (call === SSIDS) return { status: 200, body: JSON.stringify([{ id: 'AP1', name: 'Maison', enabled: true }]) };
    if (method === 'PATCH' && path.startsWith('/api/wifi/ssids/')) return { status: 200, body: JSON.stringify({ id: 'AP1', name: 'Maison 2', enabled: true }) };
    if (call === LOCK) return { status: 200, body: JSON.stringify(lockStatus(lockState)) };
    if (call === USAGE) return { status: 200, body: '[]' };
    if (call === SAMPLE) return { status: 200, body: '{"devices":1,"bytes":0,"baseline":false}' };
    return { status: 404, body: '{"error":"not found"}' };
  });
}

const count = (call: string) => calls.filter((c) => c === call).length;
const reads = () => calls.filter((c) => READS.includes(c));

/** Moves the fake clock by ms, letting every promise it releases run. */
async function tick(ms: number) {
  await act(async () => {
    jest.advanceTimersByTime(ms);
  });
  for (let i = 0; i < 8; i++) await act(async () => void (await Promise.resolve()));
}

/** Moves the clock ms forward, a second at a time. */
async function spend(ms: number) {
  for (let t = 0; t < ms; t += 1000) await tick(1000);
}

let root: Root | null = null;
let qc: QueryClient | null = null;

function Screen() {
  useDevicesView();
  useBlockedDevices();
  useWiFiDenied();
  useSSIDsView();
  useWiFiLock();
  useUsage();
  return null;
}

/** What the probes hand the tests: Conso's pull-to-refresh, the SSID change. */
const handles: {
  refetchUsage?: () => Promise<unknown>;
  updateSSID?: (v: { id: string; change: { name: string } }) => Promise<unknown>;
} = {};

function Conso() {
  const { refetch } = useUsage();
  useEffect(() => {
    handles.refetchUsage = refetch;
  });
  return null;
}

function Networks() {
  useSSIDsView();
  const { mutateAsync } = useUpdateSSID();
  useEffect(() => {
    handles.updateSSID = mutateAsync;
  });
  return null;
}

function Sampler() {
  useUsageSampling();
  return null;
}

function tree(children: ReactNode, visible: boolean) {
  return (
    <QueryClientProvider client={qc!}>
      <ScreenVisible.Provider value={visible}>{children}</ScreenVisible.Provider>
    </QueryClientProvider>
  );
}

async function render(children: ReactNode, visible = true) {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } } });
  root = createRoot();
  await act(async () => root!.render(tree(children, visible)));
  await tick(1000);
}

async function show(children: ReactNode, visible: boolean) {
  await act(async () => root!.render(tree(children, visible)));
  await tick(0);
}

let hour = 0;
beforeEach(() => {
  // Each test an hour after the last: what the modules cached (the
  // sampler's last sample, approvals) is not carried over.
  jest.useFakeTimers({ now: Date.parse('2026-11-30T10:00:00Z') + hour++ * 3_600_000, doNotFake: ['nextTick', 'setImmediate', 'queueMicrotask'] });
  calls = [];
  lockState = 'closed';
  request.mockReset();
  box();
  core.watchEnabled = undefined;
  focusManager.setFocused(true);
  useSession.setState({ session: { mode: 'router', routerUrl: 'https://192.168.1.1', pin: '' } });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
  focusManager.setFocused(undefined);
  jest.useRealTimers();
});

test('the rhythms: each read at home on its own pace', () => {
  expect(EVERY.devices).toBeGreaterThanOrEqual(15_000);
  expect(EVERY.devices).toBeLessThanOrEqual(30_000);
  expect(EVERY.blocked).toBeGreaterThanOrEqual(15_000);
  expect(EVERY.blocked).toBeLessThanOrEqual(30_000);
  expect(EVERY.ssids).toBe(5 * 60_000);
  expect(EVERY.lock).toBe(60_000);
  expect(EVERY.lockWindow).toBe(10_000);
  expect(EVERY.usageSample).toBe(60_000);
});

test('a visible screen reads each thing at its rhythm, and the device list no longer samples the consumption', async () => {
  await render(<Screen />);
  // Opening reads everything once, and samples nothing.
  for (const c of [DEVICES, BLOCKED, DENIED, SSIDS, LOCK, USAGE]) expect(count(c)).toBe(1);
  expect(count(SAMPLE)).toBe(0);
  calls = [];
  await spend(10 * 60_000);
  expect(count(DEVICES)).toBe((10 * 60_000) / EVERY.devices);
  expect(count(BLOCKED)).toBe((10 * 60_000) / EVERY.blocked);
  expect(count(DENIED)).toBe((10 * 60_000) / EVERY.blocked);
  expect(count(SSIDS)).toBe(2);
  expect(count(LOCK)).toBe(10);
  expect(count(USAGE)).toBe((10 * 60_000) / EVERY.usageRead);
  expect(count(SAMPLE)).toBe(0);
});

test('the reserved Wi-Fi is read every 10 s only while an add window runs', async () => {
  lockState = 'window';
  await render(<Screen />);
  calls = [];
  await spend(60_000);
  expect(count(LOCK)).toBe(6);
  // The window closes: back to once a minute.
  lockState = 'closed';
  await spend(10_000);
  calls = [];
  await spend(5 * 60_000);
  expect(count(LOCK)).toBe(5);
});

test('a hidden screen reads nothing, not even on the return to the app; it catches up when it shows again', async () => {
  await render(<Screen />);
  await show(<Screen />, false);
  calls = [];
  await spend(10 * 60_000);
  // The app goes to the background and comes back: still nothing.
  await act(async () => focusManager.setFocused(false));
  await act(async () => focusManager.setFocused(true));
  await tick(1000);
  expect(reads()).toEqual([]);
  // Shown again: what is older than its rhythm is read at once.
  await show(<Screen />, true);
  await tick(1000);
  for (const c of [DEVICES, BLOCKED, DENIED, SSIDS, LOCK, USAGE]) expect(count(c)).toBe(1);
  expect(count(SAMPLE)).toBe(0);
});

test('a screen shown again soon after is not read again before its rhythm', async () => {
  await render(<Screen />);
  await show(<Screen />, false);
  await spend(10_000);
  calls = [];
  await show(<Screen />, true);
  await tick(1000);
  expect(reads()).toEqual([]);
});

test('the open app samples the consumption once a minute, on one timer', async () => {
  await render(
    <>
      <Sampler />
      <Screen />
    </>,
  );
  // One at once, then one a minute: never with the device list's reads.
  expect(count(SAMPLE)).toBe(1);
  calls = [];
  await spend(10 * 60_000);
  expect(count(SAMPLE)).toBe(10);
  expect(count(DEVICES)).toBe((10 * 60_000) / EVERY.devices);
});

test('the sample refreshes the month shown', async () => {
  await render(
    <>
      <Sampler />
      <Conso />
    </>,
  );
  calls = [];
  await spend(EVERY.usageSample);
  const at = calls.indexOf(SAMPLE);
  expect(at).toBeGreaterThanOrEqual(0);
  expect(calls.indexOf(USAGE, at)).toBeGreaterThan(at);
});

test('no sample from the open app while the Android watch samples', async () => {
  core.watchEnabled = jest.fn(() => true);
  await render(<Sampler />);
  // At most the one that tells whether the box has counters at all.
  expect(count(SAMPLE)).toBeLessThanOrEqual(1);
  calls = [];
  await spend(5 * 60_000);
  expect(count(SAMPLE)).toBe(0);
});

test('no sample while the app is in the background', async () => {
  await render(<Sampler />);
  await act(async () => focusManager.setFocused(false));
  calls = [];
  await spend(5 * 60_000);
  expect(count(SAMPLE)).toBe(0);
});

test('no sample when the relay sampled less than a minute ago (#139)', async () => {
  noteRelaySampled(new Date(Date.now() - 20_000).toISOString());
  await render(<Sampler />);
  expect(count(SAMPLE)).toBe(0);
  // A minute later its sample is old: the phone samples again.
  await spend(EVERY.usageSample);
  expect(count(SAMPLE)).toBe(1);
});

test('a pull-to-refresh on Conso samples, then reads the month, at once', async () => {
  await render(<Conso />);
  expect(count(SAMPLE)).toBe(0);
  calls = [];
  await act(async () => void (await handles.refetchUsage!()));
  await tick(0);
  expect(calls.filter((c) => c === SAMPLE || c === USAGE)).toEqual([SAMPLE, USAGE]);
});

test('the networks are read again after a change of SSID', async () => {
  await render(<Networks />);
  calls = [];
  await act(async () => void (await handles.updateSSID!({ id: 'AP1', change: { name: 'Maison 2' } })));
  await tick(1000);
  expect(count(SSIDS)).toBe(1);
});
