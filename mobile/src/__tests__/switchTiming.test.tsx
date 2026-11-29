/* eslint-disable import/first -- the mocks must come before the modules they replace */
// A SIMULATED measure of #136 (no phone, no box): how long the Devices tab
// takes to show the relay's list after the phone leaves the Wi-Fi, and the
// box's list after it comes back, and how long it shows no list at all.
//
// The model, from the owner's live test of 2026-11-28 and the code:
//   - every call of the app into the core waits for the one before it: on
//     Android, Expo runs the module's functions on one thread, and the Go
//     core lets one call at a time reach the box;
//   - away, a read of the box fails after the router client's timeout
//     (before: 10 s, the whole request; after: 3 s, the connection), and the
//     certificate probe after its own (before: 8 s; after: 3 s);
//   - after: the reads that waited behind one that found the box gone fail
//     at once (the Go core's breaker);
//   - the hub answers in 300 ms; the core's own data in 5 ms; the box at
//     home in 300 ms.
// KERGUI_SIM=before runs the « before » timings (run it on the code before
// #136 for the « before » column); KERGUI_SIM_REPORT=1 prints the figures.
// The real measure stays to be made on the phone.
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
jest.mock('../features/relayPolicy', () => ({ syncRelayPolicy: async () => undefined }));
jest.mock('../features/hubBackup', () => ({ hubBackup: { tick: async () => undefined, changed: () => undefined } }));
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test', publicKeys: [] } }));
jest.mock('../licensing/household', () => ({
  withHousehold: (run: (tok: string, id: string) => Promise<unknown>) => run('tok', 'T1'),
}));
const mockHub = {
  trustBundle: jest.fn(),
  routerDevices: jest.fn(),
  // A hub older than #151 by default: no screen snapshot, the command answers.
  routerSnapshot: jest.fn(),
  relayStatus: jest.fn(),
  routerCommand: jest.fn(),
  command: jest.fn(),
  inventory: jest.fn(),
  declareOwnerDevice: jest.fn(),
};
jest.mock('../licensing/hub', () => ({
  get hub() {
    return mockHub;
  },
}));

import KerguiCore from '../../modules/kergui-core';
import Devices from '../app/(tabs)/devices';
import { ApiError } from '../core/client';
import { HubError } from '../licensing/api';
import { useAccount } from '../licensing/account';
import { useEntitlement } from '../licensing/entitlement';
import { useSession } from '../session/store';

const BEFORE = process.env.KERGUI_SIM === 'before';
const SIM = BEFORE ? { boxFailMs: 10_000, probeAwayMs: 8_000, breaker: false } : { boxFailMs: 3_000, probeAwayMs: 3_000, breaker: true };

/** The app's query defaults: the retry policy of #136, or the one before it. */
function appQueryDefaults(): object {
  try {
    // eslint-disable-next-line @typescript-eslint/no-require-imports -- absent before #136
    return require('../features/retry').queryRetry;
  } catch {
    return { retry: (n: number, e: unknown) => n < 1 && e instanceof ApiError && [0, 502, 503].includes(e.status) };
  }
}

const core = KerguiCore as unknown as Record<string, jest.Mock>;
const PIN = 'ab:cd:ef:01';
const BOX = 'https://192.168.1.1';
const BUNDLE = { payload: 'UA==', sig: 'Uw==', version: 3 };
const LOCAL_PC = 'Laptop-Local';
const RELAY_PC = 'Laptop-Relais';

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
let home = true;
// Hub answers lost while the phone changes networks; box reads answered busy.
let hubLost = 0;
let boxBusy = 0;

const sleep = (ms: number) => new Promise<void>((ok) => setTimeout(ok, ms));

// One call into the core at a time.
let tail: Promise<unknown> = Promise.resolve();
let boxGoneAt = -Infinity;
function serial<T>(fn: (queuedAt: number) => Promise<T>): Promise<T> {
  const queuedAt = Date.now();
  const run = tail.then(() => fn(queuedAt));
  tail = run.catch(() => undefined);
  return run;
}

const BOX_CALLS = new Set([
  'GET /api/devices',
  'GET /api/wifi/blocked',
  'GET /api/blocked',
  'GET /api/wifi/lock',
  'GET /api/wifi/ssids',
  'POST /api/usage/sample',
]);

function device(name: string) {
  return { MAC: 'ac:bb:cc:00:00:22', IP: '192.168.1.10', Hostname: name, CustomName: '', Vendor: '', SSID: 'MonWiFi-2G', Connected: true, Blocked: false, NewlySeen: false };
}

async function coreRequest(method: string, path: string) {
  return serial(async (queuedAt) => {
    const call = `${method} ${path}`;
    if (BOX_CALLS.has(call)) {
      if (!home) {
        if (SIM.breaker && boxGoneAt > queuedAt) return { status: 502, body: '{"error":"router unreachable: the box did not answer the call before this one"}' };
        await sleep(SIM.boxFailMs);
        boxGoneAt = Date.now();
        return { status: 502, body: '{"error":"router unreachable: Client.Timeout exceeded"}' };
      }
      await sleep(300);
      if (boxBusy > 0) {
        boxBusy--;
        return { status: 503, body: '{"error":"the box is busy"}' };
      }
      if (call === 'GET /api/devices') return { status: 200, body: JSON.stringify([device(LOCAL_PC)]) };
      if (call === 'GET /api/blocked') return { status: 200, body: '{"devices":[]}' };
      if (call === 'GET /api/wifi/lock') return { status: 501, body: '{"error":"not supported"}' };
      return { status: 200, body: call === 'POST /api/usage/sample' ? '{}' : '[]' };
    }
    await sleep(5);
    if (call === 'GET /api/labels') return { status: 200, body: '{"labels":[]}' };
    if (call === 'GET /api/approvals') return { status: 200, body: '{"macs":[],"unsynced":[]}' };
    if (call === 'GET /api/autoreject') return { status: 501, body: '{"error":"not supported"}' };
    return { status: 200, body: '{}' };
  });
}

async function hubAnswer<T>(v: T): Promise<T> {
  await sleep(300);
  if (hubLost > 0) {
    hubLost--;
    throw new HubError(0, 'NETWORK', 'Network request failed');
  }
  return v;
}

/** Moves the fake clock, the promises it releases running between timers. */
async function tick(ms: number) {
  await act(async () => {
    await jest.advanceTimersByTimeAsync(ms);
  });
}

async function render() {
  const client = new QueryClient({ defaultOptions: { queries: { ...appQueryDefaults(), gcTime: 0 }, mutations: { retry: false, gcTime: 0 } } });
  qc = client;
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={client}>
        <PaperProvider settings={{ icon: iconAsText }}>
          <Devices />
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  return root;
}

const text = (r: Root) => texts(r.container).join('\n');

/** From now: how long until `want` shows, and how long nothing was shown meanwhile. */
async function measure(r: Root, want: string, max = 300_000, step = 250) {
  let spent = 0;
  let blank = 0;
  while (!text(r).includes(want) && spent < max) {
    await tick(step);
    spent += step;
    if (!text(r).includes(LOCAL_PC) && !text(r).includes(RELAY_PC)) blank += step;
  }
  return { firstMs: spent, blankMs: blank };
}

const report: string[] = [];

beforeEach(() => {
  jest.useFakeTimers({ now: Date.parse('2026-11-28T10:00:00Z'), doNotFake: ['nextTick', 'setImmediate', 'queueMicrotask'] });
  home = true;
  hubLost = 0;
  boxBusy = 0;
  tail = Promise.resolve();
  boxGoneAt = -Infinity;
  for (const m of Object.values(mockHub)) m.mockReset();
  for (const k of ['request', 'certificateFingerprint', 'remoteRelays', 'openDeviceSnapshot', 'signRemoteRequest', 'verifyCommandResult']) core[k].mockReset();
  core.request.mockImplementation(coreRequest);
  core.certificateFingerprint.mockImplementation((url: string) =>
    serial(async () => {
      if (!home || url !== BOX) {
        await sleep(SIM.probeAwayMs);
        throw new Error('dial tcp 192.168.1.1:443: i/o timeout');
      }
      await sleep(100);
      return PIN.toUpperCase();
    }),
  );
  core.remoteRelays.mockImplementation(() => serial(async () => (await sleep(5), JSON.stringify({ owner: true, relays: [{ agentId: 'A1', kind: 'phone' }] }))));
  core.openDeviceSnapshot.mockImplementation(() =>
    serial(async () => (await sleep(5), JSON.stringify({ agentId: 'A1', asOf: new Date().toISOString(), devices: [device(RELAY_PC)] }))),
  );
  useSession.setState({ session: { mode: 'router', routerUrl: BOX, pin: PIN } });
  useAccount.setState({ account: { accountId: 'acc', phone: '+221770000001', sessionToken: 'kgs_x', expiresAt: '' } });
  useEntitlement.setState({ boxId: 'ZTEG00000001' });
  mockHub.trustBundle.mockImplementation(() => hubAnswer(BUNDLE));
  mockHub.inventory.mockImplementation(() => hubAnswer({ approved: [], owner_devices: [] }));
  mockHub.routerDevices.mockImplementation(() => hubAnswer({ snapshot: { payload: 'cA==', sig: 'cw==' }, agentId: 'A1', asOf: new Date().toISOString() }));
  mockHub.relayStatus.mockImplementation(() => hubAnswer({ state: 'active', agentId: 'A1', lastSeenAt: new Date().toISOString(), ageSeconds: 5 }));
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
  jest.useRealTimers();
});

afterAll(() => {
  if (process.env.KERGUI_SIM_REPORT) console.log(`#136 simulated (${BEFORE ? 'before timings' : 'after timings'}):\n${report.join('\n')}`);
});

test('leaving home: the relay’s list in under 30 s, never a blank list', async () => {
  const r = await render();
  await measure(r, LOCAL_PC, 60_000);
  await tick(25_000); // a while at home: the refreshes run on their own clock
  home = false;
  hubLost = 2;
  const m = await measure(r, RELAY_PC);
  report.push(`  leaving home: relay's list after ${m.firstMs / 1000} s, no list for ${m.blankMs / 1000} s`);
  if (!BEFORE) {
    expect(m.firstMs).toBeLessThan(30_000);
    expect(m.blankMs).toBe(0);
  }
}, 180_000);

test('coming home: the box’s list in under 30 s, never a blank list', async () => {
  home = false;
  const r = await render();
  await measure(r, RELAY_PC, 60_000);
  await tick(25_000);
  home = true;
  boxBusy = 2;
  const m = await measure(r, LOCAL_PC);
  report.push(`  coming home: box's list after ${m.firstMs / 1000} s, no list for ${m.blankMs / 1000} s`);
  if (!BEFORE) {
    expect(m.firstMs).toBeLessThan(30_000);
    expect(m.blankMs).toBe(0);
  }
}, 180_000);
