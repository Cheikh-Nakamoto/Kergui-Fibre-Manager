/* eslint-disable import/first -- the mocks must come before the modules they replace */
// Away from home, through the relay (#150, owner's live test of 2026-11-29:
// Wi-Fi off, mobile data, 3 min, Wi-Fi tab open):
//   - the Wi-Fi networks were read once through the relay and never again
//     (« lu il y a 2 min », then 3): they are read again like the rest;
//   - the box was tried directly every 33 s (`GET /api/devices -> 502` after
//     3 s): the Android watch (WatchService, 30 s between two reads plus the
//     3 s of the failed one). Away, only the probe asks for the box: the app
//     tells the watch the phone is away, and the screens read nothing of it;
//   - at the switch, « Ça n'a pas marché · Réessayer » for about 10 s: no
//     banner and no error while the networks stay on screen.
// Fake clock, the app's own retry policy; Devices and Wi-Fi mounted side by
// side, as the tabs are.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { Text, View } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn(), navigate: jest.fn() },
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
  approveDevices: jest.fn(),
};
jest.mock('../licensing/hub', () => ({
  get hub() {
    return mockHub;
  },
}));

import KerguiCore from '../../modules/kergui-core';
import Devices from '../app/(tabs)/devices';
import WiFi from '../app/(tabs)/wifi';
import { WATCH_AWAY_MS } from '../features/atHome';
import { queryRetry } from '../features/retry';
import { useLockPanel, useLockPrefs } from '../features/wifiLock';
import { t } from '../i18n';
import { HubError } from '../licensing/api';
import { useAccount } from '../licensing/account';
import { useEntitlement } from '../licensing/entitlement';
import { useSession } from '../session/store';
import { TabStatus } from '../ui/StatusPill';

const core = KerguiCore as unknown as Record<string, jest.Mock>;
const PIN = 'ab:cd:ef:01';
const BOX = 'https://192.168.1.1';
const BUNDLE = { payload: 'UA==', sig: 'Uw==', version: 3 };
const PC = 'ac:bb:cc:00:00:22';
const LOCAL_NET = 'MonWiFi-Maison';
const RELAY_NET = 'MonWiFi-Relais';

/** The core's routes that reach the box itself (mobilecore/core.go, boxReads). */
const BOX_READS = [
  'GET /api/discover',
  'GET /api/inspect',
  'GET /api/devices',
  'GET /api/wifi/blocked',
  'GET /api/blocked',
  'GET /api/wifi/ssids',
  'GET /api/wifi/lock',
  'GET /api/filter',
  'POST /api/usage/sample',
  'POST /api/autoreject/run',
];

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

/** Moves the fake clock by ms, letting every promise it releases run. */
async function tick(ms: number) {
  await act(async () => {
    jest.advanceTimersByTime(ms);
  });
  for (let i = 0; i < 8; i++) await act(async () => void (await Promise.resolve()));
}

/** Moves the clock in small steps until `ok`, at most `max` ms; returns the time it took. */
async function until(ok: () => boolean, max = 60_000, step = 100, each?: () => void): Promise<number> {
  let spent = 0;
  while (!ok() && spent < max) {
    await tick(step);
    spent += step;
    each?.();
  }
  return spent;
}

async function render() {
  const client = new QueryClient({ defaultOptions: { queries: { ...queryRetry, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } } });
  qc = client;
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={client}>
        <PaperProvider settings={{ icon: iconAsText }}>
          {/* The Wi-Fi tab's pill, as the top bar draws it (#147). */}
          <View testID="header">
            <TabStatus tab="wifi" />
          </View>
          <View testID="wifi">
            <WiFi />
          </View>
          <View testID="devices">
            <Devices />
          </View>
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  return root;
}

const text = (r: Root) => texts(r.container).join('\n');
const part = (r: Root, id: string) => texts(r.container.queryAll((n) => n.props.testID === id)[0]).join('\n');
const byId = (r: Root, id: string) => r.container.queryAll((n) => n.props.testID === id)[0];
const relayPill = (r: Root) => r.container.queryAll((n) => typeof n.props.testID === 'string' && n.props.testID.startsWith('status-pill-relay'))[0];

const lock = () => ({
  state: 'open',
  aps: [{ id: 'DEV.WIFI.AP1', band: '2.4GHz', name: 'MonWiFi-2G', mode: 'Disabled', visitors: false }],
  household_aps: ['DEV.WIFI.AP1'],
  visitor_aps: [],
  visitors_closed: false,
  window: { until: '', minutes_left: 0, can_extend: false },
  allowed: 2,
  places: 32,
  places_known: true,
  found_open: false,
  intended: false,
  since: '',
  cut: [],
});
const ssids = (name: string) => [{ id: 'DEV.WIFI.AP1', alias: 'SSID1', band: '2.4GHz', name, enabled: true, hidden: false, security: 'WPA2-PSK-AES' }];
const device = () => ({ MAC: PC, IP: '192.168.1.10', Hostname: 'Laptop-Bureau', CustomName: '', Vendor: '', SSID: 'MonWiFi-2G', Connected: true, Blocked: false, NewlySeen: false });

// Where the phone is.
let home = true;
// What reached the core, path by path, and when.
let calls: { call: string; at: number }[] = [];
// The relay's reads, path by path, and when.
let relayReads: { path: string; at: number }[] = [];
// The household's kept names and authorised devices, as the core holds them (#161).
let keptLabels: { mac: string; name: string; notes: string; at: string }[] = [];
let approvedAway: string[] = [];

beforeEach(() => {
  jest.useFakeTimers({ now: Date.parse('2026-11-29T15:59:00Z'), doNotFake: ['nextTick', 'setImmediate', 'queueMicrotask'] });
  home = true;
  calls = [];
  relayReads = [];
  keptLabels = [];
  approvedAway = [];
  for (const m of Object.values(mockHub)) m.mockReset();
  for (const k of ['request', 'certificateFingerprint', 'remoteRelays', 'openDeviceSnapshot', 'signRemoteRequest', 'verifyCommandResult', 'watchAway']) core[k].mockReset();
  core.certificateFingerprint.mockImplementation(async (url: string) => {
    if (!home || url !== BOX) throw new Error('dial tcp 192.168.1.1:443: i/o timeout');
    return PIN.toUpperCase();
  });
  core.request.mockImplementation(async (method: string, path: string) => {
    const call = `${method} ${path}`;
    calls.push({ call, at: Date.now() });
    if (BOX_READS.includes(call) && !home) {
      // Away: the box's address does not answer, the connection gives up after 3 s.
      await new Promise((ok) => setTimeout(ok, 3000));
      return { status: 502, body: '{"error":"router unreachable: dial tcp 192.168.1.1:443: i/o timeout"}' };
    }
    if (call === 'GET /api/wifi/lock') return { status: 200, body: JSON.stringify(lock()) };
    if (call === 'GET /api/devices') return { status: 200, body: JSON.stringify([device()]) };
    if (call === 'GET /api/wifi/ssids') return { status: 200, body: JSON.stringify(ssids(LOCAL_NET)) };
    if (call === 'GET /api/wifi/blocked') return { status: 200, body: '[]' };
    if (call === 'GET /api/blocked') return { status: 200, body: '{"devices":[]}' };
    if (call === 'GET /api/labels') return { status: 200, body: JSON.stringify({ labels: keptLabels }) };
    if (call === 'POST /api/labels') return { status: 200, body: '{"changed":[]}' };
    if (call === 'GET /api/approvals') return { status: 200, body: JSON.stringify({ macs: approvedAway, unsynced: [] }) };
    if (call === 'GET /api/relay-devices') return { status: 200, body: '{"macs":[]}' };
    if (path === '/api/approvals' || path === '/api/owner-devices') return { status: 200, body: '{}' };
    return { status: 501, body: '{"error":"not implemented"}' };
  });
  useSession.setState({ session: { mode: 'router', routerUrl: BOX, pin: PIN } });
  useAccount.setState({ account: { accountId: 'acc', phone: '+221770000001', sessionToken: 'kgs_x', expiresAt: '' } });
  const now = Math.floor(Date.now() / 1000);
  useEntitlement.setState({
    boxId: 'ZTEG00000001',
    token: 'x.y',
    claims: { account: 'acc', boxId: 'ZTEG00000001', tier: 'max', expiresAt: now + 86400, issuedAt: now, keyId: 'k' },
  });
  useLockPrefs.setState({ loaded: true, byBox: { [BOX]: { reviewed: true } } });
  useLockPanel.setState({ open: false });

  mockHub.trustBundle.mockResolvedValue(BUNDLE);
  mockHub.inventory.mockResolvedValue({ approved: [], owner_devices: [] });
  mockHub.routerDevices.mockImplementation(async () => ({ snapshot: { payload: 'cA==', sig: 'cw==' }, agentId: 'A1', asOf: new Date().toISOString() }));
  mockHub.relayStatus.mockImplementation(async () => ({ state: 'active', agentId: 'A1', lastSeenAt: new Date().toISOString(), ageSeconds: 5 }));
  core.remoteRelays.mockResolvedValue(JSON.stringify({ owner: true, relays: [{ agentId: 'A1', kind: 'phone' }] }));
  core.openDeviceSnapshot.mockImplementation(async () => JSON.stringify({ agentId: 'A1', asOf: new Date().toISOString(), devices: [device()] }));
  core.signRemoteRequest.mockImplementation(async (_t: string, _b: string, method: string, path: string, body: string) =>
    JSON.stringify({ payload: 'UA==', sig: 'Uw==', body: body ? 'Yg==' : '', cmdId: `${method} ${path}`, method, path, expiresAt: new Date(Date.now() + 60_000).toISOString() }),
  );
  mockHub.routerCommand.mockImplementation(async () => ({ commandId: 'x', status: 'done', result: { payload: 'cg==', sig: 'cw==' } }));
  // A command whose POST lost its answer is on the hub, answered (#157).
  mockHub.command.mockImplementation(async (_tok: string, _t: string, cmdId: string) => ({
    commandId: cmdId,
    status: 'done',
    result: { payload: 'cg==', sig: 'cw==' },
    waited: true,
  }));
  // The relay reads the box when asked: its answer is of this moment.
  core.verifyCommandResult.mockImplementation(async (_t: string, cmdId: string) => {
    const path = cmdId.replace(/^GET /, '');
    relayReads.push({ path, at: Date.now() });
    const body = path === '/api/wifi/ssids' ? ssids(RELAY_NET) : path === '/api/wifi/lock' ? lock() : path === '/api/wifi/blocked' ? [] : [];
    return JSON.stringify({ agentId: 'A1', status: 200, body, executedAt: new Date().toISOString() });
  });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
  jest.useRealTimers();
});

/** At home with the networks read from the box, then out of the Wi-Fi until the relay's networks show. */
async function leaveHome(r: Root, each?: () => void) {
  await until(() => text(r).includes(LOCAL_NET));
  home = false;
  // The next refresh finds the box gone.
  await act(async () => void qc!.invalidateQueries({ queryKey: ['devices'] }));
  return until(() => text(r).includes(RELAY_NET) && !!relayPill(r), 60_000, 100, each);
}

describe('away, the box is asked by the probe alone', () => {
  test('three minutes through the relay: no read of the box, the probe every 20 s', async () => {
    const r = await render();
    await leaveHome(r);
    calls = [];
    core.certificateFingerprint.mockClear();
    await until(() => false, 3 * 60_000, 500);
    const direct = calls.filter((c) => BOX_READS.includes(c.call));
    expect(direct).toEqual([]);
    // The probe alone looks for the box: every 20 s, a second ask after a miss.
    expect(core.certificateFingerprint.mock.calls.length).toBeGreaterThanOrEqual(8);
    expect(text(r)).toContain(RELAY_NET);
  });

  test('the Android watch is told the phone is away, and leaves the box to the probe; back home it is told at once', async () => {
    const r = await render();
    // At home: the watch reads the box.
    await until(() => core.watchAway.mock.calls.length > 0);
    expect(core.watchAway).toHaveBeenLastCalledWith(0);
    await leaveHome(r);
    // Away: told so, for longer than the probe takes to ask again.
    const [until1] = core.watchAway.mock.calls.at(-1)!;
    expect(until1).toBeGreaterThan(Date.now());
    expect(until1 - Date.now()).toBeGreaterThan(20_000);
    expect(WATCH_AWAY_MS).toBeGreaterThan(20_000);
    // Every probe renews it while the phone stays away: never a gap.
    for (let s = 0; s < 180; s += 10) {
      await tick(10_000);
      expect(core.watchAway.mock.calls.at(-1)![0]).toBeGreaterThan(Date.now());
    }
    // Back home: the probe finds the box, the watch reads it again.
    home = true;
    const took = await until(() => core.watchAway.mock.calls.at(-1)![0] === 0, 30_000);
    expect(took).toBeLessThanOrEqual(20_000);
    await until(() => text(r).includes(LOCAL_NET), 30_000);
    expect(text(r)).toContain(LOCAL_NET);
  });
});

describe('the Wi-Fi networks through the relay are read again', () => {
  test('like the rest: never more than a minute old', async () => {
    const r = await render();
    await leaveHome(r);
    const first = relayReads.filter((x) => x.path === '/api/wifi/ssids').length;
    let oldest = 0;
    await until(() => false, 3 * 60_000, 1000, () => {
      // « Relais actif · à l'instant », never « il y a 1 min » or more.
      if (/il y a \d+ min/.test(part(r, 'header'))) oldest++;
    });
    const reads = relayReads.filter((x) => x.path === '/api/wifi/ssids').map((x) => x.at);
    expect(reads.length - first).toBeGreaterThanOrEqual(5);
    const gaps = reads.slice(1).map((x, i) => x - reads[i]);
    expect(Math.max(...gaps)).toBeLessThan(60_000);
    expect(oldest).toBe(0);
  });
});

describe('no error while the networks stay on screen', () => {
  test('leaving home, the hub losing its first answers: the networks all along, no banner, no « Hors ligne »', async () => {
    const r = await render();
    await until(() => text(r).includes(LOCAL_NET));
    // The phone is changing networks: the hub's first answers are lost.
    mockHub.routerCommand.mockRejectedValueOnce(new HubError(0, 'NETWORK', 'Network request failed'));
    mockHub.routerCommand.mockRejectedValueOnce(new HubError(0, 'NETWORK', 'Network request failed'));
    mockHub.relayStatus.mockRejectedValueOnce(new HubError(0, 'NETWORK', 'Network request failed'));
    let blank = 0;
    let errors = 0;
    const took = await leaveHome(r, () => {
      if (!text(r).includes(LOCAL_NET) && !text(r).includes(RELAY_NET)) blank++;
      const content = part(r, 'wifi');
      if (content.includes(t('error.generic')) || content.includes(t('error.unreachable')) || content.includes(t('remote.error.hub')) || content.includes(t('common.retry'))) errors++;
      if (byId(r, 'status-pill-offline')) errors++;
    });
    expect(took).toBeLessThan(30_000);
    expect(blank).toBe(0);
    expect(errors).toBe(0);
  });
});

// Issue #161: an authorised device the box no longer lists keeps its name.
describe('an authorised device that is away keeps its name (#161)', () => {
  const GONE = 'ac:bb:cc:00:00:55';
  const NEVER = 'ac:bb:cc:00:00:66';
  const open = async (r: Root) => {
    await until(() => !!byId(r, 'devices-filter-allowed'));
    await act(async () => void byId(r, 'devices-filter-allowed').props.onClick({ nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined }));
    await until(() => !!byId(r, `device-${GONE}`), 20_000);
  };

  test('at home, and through the relay: its name in « Autorisés », « Appareil sans nom » for one never named', async () => {
    approvedAway = [GONE, NEVER];
    keptLabels = [{ mac: GONE, name: 'Télé de Mami', notes: '', at: '2026-11-30T10:00:00Z' }];
    const r = await render();
    await open(r);
    expect(part(r, `device-${GONE}`)).toContain('Télé de Mami');
    expect(part(r, `device-${GONE}`)).not.toContain(t('device.unnamed'));
    expect(part(r, `device-${NEVER}`)).toContain(t('device.unnamed'));
    // The same list through the relay, the box out of reach.
    await leaveHome(r);
    await until(() => !!byId(r, `device-${GONE}`), 20_000);
    expect(part(r, `device-${GONE}`)).toContain('Télé de Mami');
    expect(part(r, `device-${NEVER}`)).toContain(t('device.unnamed'));
  });
});
