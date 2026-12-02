/* eslint-disable import/first -- the mocks must come before the modules they replace */
// Walking out of the Wi-Fi and back in (#136, owner's live test of
// 2026-11-28): the Devices tab never goes blank — the last list stays, with
// its time, until the other side answers; a read that fails is tried again
// quietly at 1, 2, 4, 8 s before « Réessayer » shows; one local read that
// finds the box gone is enough, the others are not tried while the probe
// decides; and through the relay the household's names, notes, marks and
// authorisations are the ones of home. Fake clock, the app's own retry
// policy.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { Text, View } from 'react-native';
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
  approveDevices: jest.fn(),
};
jest.mock('../licensing/hub', () => ({
  get hub() {
    return mockHub;
  },
}));

import KerguiCore from '../../modules/kergui-core';
import Devices from '../app/(tabs)/devices';
import { AT_HOME_EVERY_MS, AT_HOME_TIMEOUT_MS, createBoxLink, DIAL_MISS_MS, dialFailed, locate, READ_PROVES_HOME_MS, SKIP_AFTER_GONE_MS } from '../features/atHome';
import { queryRetry, retryable, retryDelay, RETRIES } from '../features/retry';
import { RemoteCommandError } from '../core/remote';
import { ApiError } from '../core/client';
import { HubError } from '../licensing/api';
import { t } from '../i18n';
import { useAccount } from '../licensing/account';
import { useEntitlement } from '../licensing/entitlement';
import { useSession } from '../session/store';
import { TabStatus } from '../ui/StatusPill';

const core = KerguiCore as unknown as Record<string, jest.Mock>;
const PIN = 'ab:cd:ef:01';
const BOX = 'https://192.168.1.1';
const BUNDLE = { payload: 'UA==', sig: 'Uw==', version: 3 };
const PC = 'ac:bb:cc:00:00:22';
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

/** Moves the fake clock by ms, letting every promise it releases run. */
async function tick(ms: number) {
  await act(async () => {
    jest.advanceTimersByTime(ms);
  });
  for (let i = 0; i < 8; i++) await act(async () => void (await Promise.resolve()));
}

/** Moves the clock in small steps until `until`, at most `max` ms; returns the time it took. */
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
  // The app's own policy: retries 1, 2, 4, 8 s… (app/_layout.tsx).
  const client = new QueryClient({ defaultOptions: { queries: { ...queryRetry, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } } });
  qc = client;
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={client}>
        <PaperProvider settings={{ icon: iconAsText }}>
          {/* The tab's pill, as the top bar draws it (#147). */}
          <View testID="header">
            <TabStatus tab="devices" />
          </View>
          <View testID="content">
            <Devices />
          </View>
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  return root;
}

const byId = (r: Root, id: string) => r.container.queryAll((n) => n.props.testID === id)[0];
const text = (r: Root) => texts(r.container).join('\n');
const shows = (r: Root, ...names: string[]) => names.some((n) => text(r).includes(n));
const part = (r: Root, id: string) => texts(r.container.queryAll((n) => n.props.testID === id)[0]).join('\n');
/** The pill says the list comes through the relay (#147). */
const relayPill = (r: Root) => r.container.queryAll((n) => typeof n.props.testID === 'string' && n.props.testID.startsWith('status-pill-relay'))[0];
const press = async (r: Root, id: string) => {
  const node = r.container.queryAll((n) => n.props.testID === id && typeof n.props.onClick === 'function')[0];
  await act(async () => void node.props.onClick({ nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined }));
  await tick(500);
};

// Where the phone is.
let home = true;
// How the box answers a read at home: ok, or busy (the relay holds the session).
let boxBusy = 0;
// What reached the core, path by path.
let calls: string[] = [];

function device(name: string, extra: Record<string, unknown> = {}) {
  return { MAC: PC, IP: '192.168.1.10', Hostname: name, CustomName: '', Vendor: '', SSID: 'MonWiFi-2G', Connected: true, Blocked: false, NewlySeen: false, ...extra };
}

const LOCK = {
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

// The core's answers: the box's routes need the box, the rest is the core's own.
let labels: unknown[] = [];
let approvedOnCore: string[] = [];
let unsyncedOnCore: string[] = [];
let relayList: unknown[] = [];

// Each test an hour after the last: what the app's modules cached for a
// minute (approvals, owner's phones) is not carried over.
let hour = 0;

beforeEach(() => {
  jest.useFakeTimers({ now: Date.parse('2026-11-28T10:00:00Z') + hour++ * 3_600_000, doNotFake: ['nextTick', 'setImmediate', 'queueMicrotask'] });
  home = true;
  boxBusy = 0;
  calls = [];
  labels = [];
  approvedOnCore = [];
  unsyncedOnCore = [];
  relayList = [device(RELAY_PC)];
  for (const m of Object.values(mockHub)) m.mockReset();
  for (const k of ['request', 'certificateFingerprint', 'remoteRelays', 'openDeviceSnapshot', 'signRemoteRequest', 'verifyCommandResult']) core[k].mockReset();
  core.certificateFingerprint.mockImplementation(async (url: string) => {
    if (!home || url !== BOX) throw new Error('dial tcp 192.168.1.1:443: i/o timeout');
    return PIN.toUpperCase();
  });
  core.request.mockImplementation(async (method: string, path: string) => {
    calls.push(`${method} ${path}`);
    const box = ['GET /api/devices', 'GET /api/wifi/blocked', 'GET /api/blocked', 'GET /api/wifi/lock', 'POST /api/usage/sample'].includes(`${method} ${path}`);
    if (box && !home) return { status: 502, body: '{"error":"router unreachable: Client.Timeout exceeded"}' };
    if (box && boxBusy > 0) {
      boxBusy--;
      return { status: 503, body: '{"error":"the box is busy"}' };
    }
    if (method === 'GET' && path === '/api/devices') return { status: 200, body: JSON.stringify([device(LOCAL_PC)]) };
    if (method === 'GET' && path === '/api/wifi/blocked') return { status: 200, body: '[]' };
    if (method === 'GET' && path === '/api/blocked') return { status: 200, body: '{"devices":[]}' };
    if (method === 'GET' && path === '/api/wifi/lock') return { status: 200, body: JSON.stringify(LOCK) };
    if (method === 'GET' && path === '/api/labels') return { status: 200, body: JSON.stringify({ labels }) };
    if (method === 'POST' && path === '/api/labels') return { status: 200, body: '{"changed":[]}' };
    if (method === 'GET' && path === '/api/approvals') return { status: 200, body: JSON.stringify({ macs: approvedOnCore, unsynced: unsyncedOnCore }) };
    if (path === '/api/approvals' || path === '/api/owner-devices') return { status: 200, body: '{}' };
    return { status: 501, body: '{"error":"not implemented"}' };
  });
  useSession.setState({ session: { mode: 'router', routerUrl: BOX, pin: PIN } });
  useAccount.setState({ account: { accountId: 'acc', phone: '+221770000001', sessionToken: 'kgs_x', expiresAt: '' } });
  useEntitlement.setState({ boxId: 'ZTEG00000001' });

  mockHub.trustBundle.mockResolvedValue(BUNDLE);
  mockHub.inventory.mockResolvedValue({ approved: [], owner_devices: [] });
  mockHub.routerDevices.mockImplementation(async () => ({ snapshot: { payload: 'cA==', sig: 'cw==' }, agentId: 'A1', asOf: new Date().toISOString() }));
  mockHub.relayStatus.mockImplementation(async () => ({ state: 'active', agentId: 'A1', lastSeenAt: new Date().toISOString(), ageSeconds: 5 }));
  core.remoteRelays.mockResolvedValue(JSON.stringify({ owner: true, relays: [{ agentId: 'A1', kind: 'phone' }] }));
  core.openDeviceSnapshot.mockImplementation(async () => JSON.stringify({ agentId: 'A1', asOf: new Date().toISOString(), devices: relayList }));
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
  jest.useRealTimers();
});

describe('the retry policy', () => {
  test('1 s, 2 s, 4 s, then every 8 s', () => {
    expect([0, 1, 2, 3, 4, 5].map(retryDelay)).toEqual([1000, 2000, 4000, 8000, 8000, 8000]);
    expect(RETRIES).toBeGreaterThanOrEqual(4);
  });

  test('only what may answer a moment later is tried again', () => {
    expect(retryable(new ApiError(502, 'router unreachable'))).toBe(true);
    expect(retryable(new ApiError(503, 'busy'))).toBe(true);
    expect(retryable(new ApiError(504, 'timeout'))).toBe(true);
    expect(retryable(new ApiError(0, 'core not open'))).toBe(true);
    expect(retryable(new HubError(0, 'NETWORK', 'offline'))).toBe(true);
    expect(retryable(new HubError(502, 'UPSTREAM' as never, 'bad gateway'))).toBe(true);
    expect(retryable(new RemoteCommandError('expired'))).toBe(true);
    // The same answer again: a refused password, a lock, a model that cannot, a changed box.
    expect(retryable(new ApiError(401, 'bad password'))).toBe(false);
    expect(retryable(new ApiError(403, 'not entitled', 'not_entitled'))).toBe(false);
    expect(retryable(new ApiError(501, 'not supported'))).toBe(false);
    expect(retryable(new ApiError(502, 'tls: pinned fingerprint mismatch'))).toBe(false);
    expect(retryable(new HubError(401, 'SESSION_INVALID', 'sign in'))).toBe(false);
    expect(retryable(new RemoteCommandError('relay_paused'))).toBe(false);
    expect(retryable(new Error('?'))).toBe(false);
  });
});

describe('one read that finds the box gone is enough', () => {
  test('the next local reads are not tried for a moment, nor while the probe says away', () => {
    let now = 0;
    const link = createBoxLink(() => now);
    expect(link.skip()).toBe(false);
    link.gone();
    expect(link.skip()).toBe(true);
    now += SKIP_AFTER_GONE_MS + 1;
    expect(link.skip()).toBe(false); // no probe to ask (no relay): tried again
    expect(link.probed(false).home).toBeNull(); // one miss: ask again
    expect(link.probed(false).home).toBe(false); // two in a row: away
    now += 20_000;
    expect(link.skip()).toBe(true); // the probe says away
    expect(link.probed(true)).toEqual({ home: true, back: true, excused: false }); // back home: read again at once
    expect(link.skip()).toBe(false);
    expect(link.probed(true).back).toBe(false);
    expect(link.skipped().status).toBe(502);
  });

  test('leaving: the box is asked once, the probe at once, and the other reads wait for its answer', async () => {
    const r = await render();
    await until(() => shows(r, LOCAL_PC));
    calls = [];
    core.certificateFingerprint.mockClear();
    home = false;
    await act(async () => void qc!.invalidateQueries({ queryKey: ['devices'] }));
    await act(async () => void qc!.invalidateQueries({ queryKey: ['wifi'] }));
    await act(async () => void qc!.invalidateQueries({ queryKey: ['blocked'] }));
    await until(() => shows(r, RELAY_PC), 10_000);
    expect(core.certificateFingerprint).toHaveBeenCalled();
    // One read of the box found it gone; the others it would have waited on
    // were not even tried.
    const boxReads = calls.filter((c) => ['GET /api/devices', 'GET /api/wifi/blocked', 'GET /api/blocked', 'GET /api/wifi/lock'].includes(c));
    expect(boxReads.length).toBeLessThanOrEqual(2);
  });
});

describe('the list never goes blank', () => {
  test('leaving home: the box’s list stays until the relay’s, through a hub that misses its first answer', async () => {
    const r = await render();
    await until(() => shows(r, LOCAL_PC));
    // The phone is changing networks: the hub's first answer is lost.
    mockHub.routerDevices.mockRejectedValueOnce(new HubError(0, 'NETWORK', 'Network request failed'));
    home = false;
    let blank = 0;
    await act(async () => void qc!.invalidateQueries({ queryKey: ['devices'] }));
    const took = await until(() => shows(r, RELAY_PC), 30_000, 100, () => {
      if (!shows(r, LOCAL_PC, RELAY_PC)) blank++;
    });
    expect(blank).toBe(0);
    expect(shows(r, RELAY_PC)).toBe(true);
    expect(took).toBeLessThan(30_000);
    expect(text(r)).not.toContain(t('error.unreachable'));
  });

  test('coming home: the relay’s list stays until the box answers, even when the box is busy at first', async () => {
    home = false;
    const r = await render();
    await until(() => shows(r, RELAY_PC));
    home = true;
    boxBusy = 2; // the relay still holds the box's session
    let blank = 0;
    const took = await until(() => shows(r, LOCAL_PC), 60_000, 100, () => {
      if (!shows(r, LOCAL_PC, RELAY_PC)) blank++;
    });
    expect(blank).toBe(0);
    expect(shows(r, LOCAL_PC)).toBe(true);
    // The probe runs every 20 s: the box's list well within 30 s.
    expect(took).toBeLessThan(30_000);
    expect(relayPill(r)).toBeUndefined();
  });

  test('a refresh that fails is tried again at 1, 2, 4, 8 s, unseen while the list is shown; « Réessayer » after', async () => {
    home = false;
    const r = await render();
    await until(() => shows(r, RELAY_PC));
    const at: number[] = [];
    mockHub.routerDevices.mockImplementation(async () => {
      at.push(Date.now());
      throw new HubError(0, 'NETWORK', 'Network request failed');
    });
    await act(async () => void qc!.invalidateQueries({ queryKey: ['devices'] }));
    // While it tries again: the list, no banner, no spinner.
    await until(() => at.length >= 4, 20_000, 100, () => {
      expect(shows(r, RELAY_PC)).toBe(true);
      expect(text(r)).not.toContain(t('remote.error.hub'));
    });
    const gaps = at.slice(1).map((x, i) => x - at[i]);
    expect(gaps.slice(0, 3)).toEqual([1000, 2000, 4000]);
    // After its last try, the pill says it (#147), not a banner over the
    // list: « Hors ligne », the time of the list still shown; touched, the
    // error and « Réessayer ».
    await until(() => at.length >= RETRIES + 1, 60_000);
    await tick(100);
    expect(gaps.every((g) => g <= 8000)).toBe(true);
    expect(byId(r, 'status-pill-offline')).toBeDefined();
    expect(part(r, 'header')).toMatch(/Hors ligne · lu (à l’instant|il y a \d+ min)/);
    expect(part(r, 'content')).not.toContain(t('remote.error.hub'));
    expect(shows(r, RELAY_PC)).toBe(true);
    await press(r, 'status-pill');
    expect(text(r)).toContain(t('remote.error.hub'));
    expect(byId(r, 'status-panel-retry')).toBeDefined();
    const before = at.length;
    await press(r, 'status-panel-retry');
    await until(() => at.length > before, 5000);
    expect(at.length).toBeGreaterThan(before);
  });
});

describe('the household’s data through the relay is the data of home', () => {
  test('names, notes, « Ce téléphone », the owner’s phones and the authorisations', async () => {
    const NAME = 'Bureau de Papa';
    const OWNER_PHONE = 'fa:00:00:00:00:87';
    const THIS_PHONE = 'fa:00:00:00:00:86';
    // This phone's core keeps the household's name and note for the PC, and
    // its authorisation, from the box at home.
    labels = [{ mac: PC, name: NAME, notes: 'le PC du salon', at: '2026-11-27T09:00:00.000Z' }];
    approvedOnCore = [PC];
    mockHub.inventory.mockResolvedValue({ approved: [{ mac: PC }], owner_devices: [{ mac: OWNER_PHONE }] });
    // The relay's list as the core verified it: the relay's own core gave
    // no name; this core marked the owner's phone and this phone.
    relayList = [
      device('PC-7F3A'),
      { ...device('Tel-Papa'), MAC: OWNER_PHONE, Mark: 'Owner', Approved: true },
      { ...device('Tel'), MAC: THIS_PHONE, Mark: 'Self', Approved: true },
    ];
    // At home first: the box says it can reserve its Wi-Fi.
    const r = await render();
    await until(() => shows(r, LOCAL_PC));
    // Away, with a hub that does not answer the approvals.
    mockHub.inventory.mockRejectedValue(new HubError(0, 'NETWORK', 'offline'));
    home = false;
    await act(async () => void qc!.invalidateQueries({ queryKey: ['devices'] }));
    await until(() => shows(r, NAME), 30_000);
    expect(text(r)).toContain(NAME);
    expect(text(r)).not.toContain('PC-7F3A');
    // « Autorisé », as at home, not « À vérifier ».
    expect(text(r)).toContain(t('trust.authorised'));
    expect(text(r)).not.toContain(t('trust.check'));
    // This phone and the owner's phone are left out, and said so.
    expect(text(r)).not.toContain('Tel-Papa');
    expect(byId(r, 'devices-hidden')).toBeDefined();
    expect(text(r)).toContain(t('devices.hiddenSelfAndOwners', { count: 1 }));
    expect(calls).toContain('GET /api/labels');
  });
});

describe('the authorisations made at home reach the hub (#141)', () => {
  test('away, the owner’s phone sends what its core authorised at home and never sent, and marks it authorised', async () => {
    // Authorised at home by the owner rule (or the Android watch, a rename)
    // while the app was closed: on the core, not yet on the hub.
    approvedOnCore = [PC];
    unsyncedOnCore = [PC];
    const onHub: string[] = [];
    mockHub.inventory.mockImplementation(async () => ({ approved: onHub.map((mac) => ({ mac })), owner_devices: [] }));
    mockHub.approveDevices.mockImplementation(async (_tok: string, _id: string, macs: string[]) => {
      onHub.push(...macs);
      // The core's list replaced by the hub's: everything sent.
      unsyncedOnCore = [];
    });
    home = false;
    const r = await render();
    await until(() => shows(r, RELAY_PC), 30_000);
    expect(mockHub.approveDevices).toHaveBeenCalledWith('tok', 'T1', [PC]);
    expect(onHub).toEqual([PC]);
    // The list through the relay marks it as at home.
    const shown = qc!
      .getQueriesData<{ devices: { MAC: string; Approved?: boolean }[] }>({ queryKey: ['devices'] })
      .flatMap(([, v]) => v?.devices ?? []);
    expect(shown.find((d) => d.MAC === PC)?.Approved).toBe(true);
  });
});

// At home, the app went through the relay by mistake about every 30 s
// (#143, audit of 2026-11-29): the probe waited behind the box reads on
// Expo's single native queue, missed its 2.5 s, and the app concluded
// « away ». A late probe while the box reads succeed is not believed, and
// one miss alone never switches: two in a row do, and leaving stays quick.
describe('a late probe at home is not believed (#143)', () => {
  test('one miss asks again; a read of the box under 20 s old outweighs a miss; two misses in a row are away', () => {
    let now = 0;
    const link = createBoxLink(() => now);
    // One miss alone: not yet away, the next probe decides.
    expect(link.probed(false)).toEqual({ home: null, back: false, excused: false });
    expect(link.probed(true)).toEqual({ home: true, back: false, excused: false });
    expect(link.probed(false).home).toBeNull(); // the found box reset the count
    // A read of the box just succeeded: the late probe's miss does not count.
    link.reached();
    now += READ_PROVES_HOME_MS - 1;
    expect(link.probed(false)).toEqual({ home: true, back: false, excused: true });
    expect(link.probed(false)).toEqual({ home: true, back: false, excused: true });
    expect(link.skip()).toBe(false);
    // Once that read is old, the misses count again.
    now += 2;
    expect(link.probed(false).home).toBeNull();
    expect(link.probed(false).home).toBe(false);
    expect(link.skip()).toBe(true);
    // A read that reaches the box while away: home, ask the probe again.
    expect(link.reached()).toBe(true);
    expect(link.probed(false)).toEqual({ home: true, back: true, excused: true });
    expect(link.skip()).toBe(false);
  });

  test('a read that found the box gone takes its weight from the read before it', () => {
    let now = 0;
    const link = createBoxLink(() => now);
    link.reached();
    now += 1000;
    link.gone();
    expect(link.probed(false).home).toBeNull();
    expect(link.probed(false).home).toBe(false);
  });

  test('locate asks a second time, a second after the first ask began, before saying away', async () => {
    let now = 0;
    const link = createBoxLink(() => now);
    const asked: number[] = [];
    const probe = async () => {
      asked.push(now);
      return false;
    };
    const sleep = async (ms: number) => {
      now += ms;
    };
    await expect(locate(link, { probe, now: () => now, sleep })).resolves.toEqual({ home: false, back: false, excused: false });
    expect(asked).toEqual([0, 1000]);
    // A probe that took its whole wait is asked again at once.
    const link2 = createBoxLink(() => now);
    asked.length = 0;
    const slow = async () => {
      asked.push(now);
      now += AT_HOME_TIMEOUT_MS;
      return false;
    };
    await locate(link2, { probe: slow, now: () => now, sleep });
    expect(asked[1] - asked[0]).toBe(AT_HOME_TIMEOUT_MS);
  });

  test('a probe answering after it was cancelled is not counted', async () => {
    const link = createBoxLink(() => 0);
    const ac = new AbortController();
    const p = locate(link, {
      probe: async () => {
        ac.abort();
        return false;
      },
      signal: ac.signal,
    });
    await expect(p).rejects.toBeDefined();
    // Had it counted, this one miss would be the second: away.
    expect(link.probed(false).home).toBeNull();
  });

  test('a probe stuck behind the box reads (> 2.5 s) while they succeed never switches to the relay', async () => {
    const r = await render();
    await until(() => shows(r, LOCAL_PC));
    // Expo's single native queue, as on Android before #143: each call
    // waits for the one in front; a read of the box takes 3 s.
    const request = core.request.getMockImplementation()!;
    const fingerprint = core.certificateFingerprint.getMockImplementation()!;
    let queue: Promise<unknown> = Promise.resolve();
    function serial<T>(run: () => Promise<T>): Promise<T> {
      const p = queue.then(run);
      queue = p.catch(() => undefined);
      return p;
    }
    const BOX_READS = ['GET /api/devices', 'GET /api/wifi/blocked', 'GET /api/blocked', 'GET /api/wifi/lock', 'POST /api/usage/sample'];
    core.request.mockImplementation((method: string, path: string, body: string) =>
      serial(async () => {
        if (BOX_READS.includes(`${method} ${path}`)) await new Promise((ok) => setTimeout(ok, 3000));
        return request(method, path, body);
      }),
    );
    let late = 0;
    core.certificateFingerprint.mockImplementation((url: string) => {
      const asked = Date.now();
      return serial(async () => {
        if (Date.now() - asked > AT_HOME_TIMEOUT_MS) late++;
        return fingerprint(url);
      });
    });
    // Every query that goes through the relay, by its key.
    const remote: string[] = [];
    const unsubscribe = qc!.getQueryCache().subscribe((e) => {
      const key = JSON.stringify(e.query.queryKey);
      if (e.type === 'added' && key.includes('remote:')) remote.push(key);
    });
    // Two minutes of use: a tab change every 7 s reads its part of the box.
    const parts = [['devices'], ['wifi'], ['blocked'], ['usage']];
    let relayShown = 0;
    for (let s = 0; s < 120; s += 7) {
      await act(async () => void qc!.invalidateQueries({ queryKey: parts[(s / 7) % parts.length] }));
      await until(() => false, 7000, 100, () => {
        if (shows(r, RELAY_PC) || relayPill(r)) relayShown++;
      });
    }
    unsubscribe();
    // The probe did miss its wait, behind the reads…
    expect(late).toBeGreaterThan(0);
    // …and the app stayed on the box.
    expect(relayShown).toBe(0);
    expect(remote).toEqual([]);
    expect(core.signRemoteRequest).not.toHaveBeenCalled();
    expect(shows(r, LOCAL_PC)).toBe(true);
  });

  test('one probe that misses alone does not switch', async () => {
    const r = await render();
    await until(() => shows(r, LOCAL_PC));
    core.certificateFingerprint.mockClear();
    core.certificateFingerprint.mockRejectedValueOnce(new Error('dial tcp 192.168.1.1:443: i/o timeout'));
    // Long after the last read: nothing but the probes to go by.
    await tick(READ_PROVES_HOME_MS);
    await act(async () => void qc!.invalidateQueries({ queryKey: ['remote', 'atHome'] }));
    let relayShown = 0;
    await until(() => false, 10_000, 100, () => {
      if (shows(r, RELAY_PC) || relayPill(r)) relayShown++;
    });
    expect(core.certificateFingerprint.mock.calls.length).toBeGreaterThanOrEqual(2);
    expect(relayShown).toBe(0);
  });

  test('two misses in a row switch to the relay, and leaving stays under 15 s', async () => {
    const r = await render();
    await until(() => shows(r, LOCAL_PC));
    // Out of the Wi-Fi, on mobile data: the box's address answers nothing,
    // a read waits 8 s for it, the probe its 2.5 s.
    home = false;
    const request = core.request.getMockImplementation()!;
    core.request.mockImplementation(async (method: string, path: string, body: string) => {
      const res = await request(method, path, body);
      if (res.status === 502) await new Promise((ok) => setTimeout(ok, 8000));
      return res;
    });
    let probes = 0;
    core.certificateFingerprint.mockImplementation(() => {
      probes++;
      return new Promise(() => undefined);
    });
    let probesBefore = 0;
    await act(async () => void qc!.invalidateQueries({ queryKey: ['devices'] }));
    const took = await until(() => shows(r, RELAY_PC), 30_000, 100, () => {
      if (!shows(r, RELAY_PC)) probesBefore = probes;
    });
    expect(shows(r, RELAY_PC)).toBe(true);
    expect(took).toBeLessThan(15_000);
    expect(probesBefore).toBeGreaterThanOrEqual(2);
  });
});

// Leaving home took 4 to 21 s on 0.3.2 (2026-12-01, #143 exit, #150 wants
// ≤ 8 s): the reads of the box each waited their 3 s dial timeout one after
// the other, and each that failed restarted the probe that was deciding.
// Here the native core is modelled as it runs: one call at a time reaches
// the box; a read that waited behind one that found the box gone answers at
// once (mobilecore Request, #136); away, a dial waits 3 s for nothing.
describe('leaving home is quick (#143, #150)', () => {
  const BOX_READS = ['GET /api/devices', 'GET /api/wifi/blocked', 'GET /api/blocked', 'GET /api/wifi/lock', 'POST /api/usage/sample'];
  const DIAL = 'dial tcp 192.168.1.1:443: i/o timeout';
  const wait = (ms: number) => new Promise((ok) => setTimeout(ok, ms));
  let dials = 0;

  function nativeCore() {
    const request = core.request.getMockImplementation()!;
    let queue: Promise<unknown> = Promise.resolve();
    let goneAt = -1;
    dials = 0;
    core.request.mockImplementation((method: string, path: string, body: string) => {
      const asked = Date.now();
      const p = queue.then(async () => {
        const read = BOX_READS.includes(`${method} ${path}`);
        if (read && goneAt > asked) return { status: 502, body: '{"error":"router unreachable: the box did not answer the call before this one"}' };
        if (read && !home) {
          dials++;
          await wait(3000);
          goneAt = Date.now();
          return { status: 502, body: JSON.stringify({ error: `router unreachable: Get "https://192.168.1.1/": ${DIAL}` }) };
        }
        return request(method, path, body);
      });
      queue = p.catch(() => undefined);
      return p;
    });
    // The probe has threads of its own (#143); away, its dial waits 3 s.
    core.certificateFingerprint.mockImplementation(async (url: string) => {
      if (!home || url !== BOX) {
        await wait(3000);
        throw new Error(DIAL);
      }
      return PIN.toUpperCase();
    });
  }

  test('a read that could not connect and one probe that misses, in either order, are away; other failures are not', () => {
    let now = 0;
    const link = createBoxLink(() => now);
    // The read first: the next probe's miss is the second.
    link.gone(true);
    now += 3000;
    expect(link.probed(false).home).toBe(false);
    expect(link.probed(true).back).toBe(true);
    // The probe's miss first, excused by a read under 20 s old: the read
    // that then cannot connect decides, the next locate asks no probe.
    link.reached();
    now += 1000;
    expect(link.probed(false)).toEqual({ home: true, back: false, excused: true });
    now += 3000;
    link.gone(true);
    expect(link.skip()).toBe(true);
    expect(link.settled()).toBe(true);
    expect(link.settled()).toBe(false); // once
    expect(link.probed(true).back).toBe(true);
    // Too far apart: each alone again.
    link.gone(true);
    now += DIAL_MISS_MS;
    expect(link.probed(false).home).toBeNull();
    expect(link.probed(true).home).toBe(true);
    // A read that connected and failed after, or a failure the core repeats: one probe miss is not enough.
    link.gone(false);
    expect(link.probed(false).home).toBeNull();
    expect(link.probed(true).home).toBe(true);
    // A probe that found the box clears its miss.
    expect(link.probed(false).home).toBeNull();
    expect(link.probed(true).home).toBe(true);
    link.gone(true);
    expect(link.settled()).toBe(false);
  });

  test('locate says away without a probe when a read already decided', async () => {
    let now = 0;
    const link = createBoxLink(() => now);
    expect(link.probed(false).home).toBeNull();
    link.gone(true);
    const probe = jest.fn(async () => true);
    await expect(locate(link, { probe, now: () => now })).resolves.toEqual({ home: false, back: false, excused: false });
    expect(probe).not.toHaveBeenCalled();
    // The next one probes again: coming home is found by the probe.
    await expect(locate(link, { probe, now: () => now })).resolves.toMatchObject({ home: true, back: true });
  });

  test('only a failed connection counts as a dial failure', () => {
    expect(dialFailed(new ApiError(502, 'router unreachable: Get "https://192.168.1.1/": dial tcp 192.168.1.1:443: i/o timeout'))).toBe(true);
    expect(dialFailed(new ApiError(502, 'router unreachable: dial tcp 192.168.1.1:443: connect: network is unreachable'))).toBe(true);
    expect(dialFailed(new ApiError(502, 'router unreachable: Client.Timeout exceeded while awaiting headers'))).toBe(false);
    expect(dialFailed(new ApiError(502, 'router unreachable: the box did not answer the call before this one'))).toBe(false);
    expect(dialFailed(new ApiError(502, 'tls: pinned fingerprint mismatch (dial tcp)'))).toBe(false);
    expect(dialFailed(new ApiError(503, 'dial tcp: busy'))).toBe(false);
  });

  test('a read that finds the box gone, then one probe: the relay’s list within 8 s', async () => {
    const r = await render();
    await until(() => shows(r, LOCAL_PC));
    nativeCore();
    // Out of the Wi-Fi, as the screens refresh what they show.
    home = false;
    await act(async () => {
      void qc!.invalidateQueries({ queryKey: ['devices'] });
      void qc!.invalidateQueries({ queryKey: ['wifi'] });
      void qc!.invalidateQueries({ queryKey: ['blocked'] });
    });
    const took = await until(() => shows(r, RELAY_PC), 30_000);
    expect(shows(r, RELAY_PC)).toBe(true);
    expect(took).toBeLessThanOrEqual(8000);
    // One dial to the box, not one per screen nor one per retry.
    expect(dials).toBe(1);
  });

  test('with nothing read meanwhile, the probes alone: the relay’s list within 12 s', async () => {
    const r = await render();
    await until(() => shows(r, LOCAL_PC));
    nativeCore();
    // A moment after the last probe: the worst wait for the next.
    await tick(1000);
    home = false;
    const took = await until(() => shows(r, RELAY_PC), 40_000);
    expect(shows(r, RELAY_PC)).toBe(true);
    expect(took).toBeLessThanOrEqual(AT_HOME_EVERY_MS + 2 * AT_HOME_TIMEOUT_MS + 1500);
  });

  test('at home, one read whose dial fails while the probe finds the box does not switch', async () => {
    const r = await render();
    await until(() => shows(r, LOCAL_PC));
    const request = core.request.getMockImplementation()!;
    let failed = false;
    core.request.mockImplementation(async (method: string, path: string, body: string) => {
      if (!failed && method === 'GET' && path === '/api/devices') {
        failed = true;
        await wait(3000);
        return { status: 502, body: JSON.stringify({ error: `router unreachable: ${DIAL}` }) };
      }
      return request(method, path, body);
    });
    await act(async () => void qc!.invalidateQueries({ queryKey: ['devices'] }));
    let relayShown = 0;
    await until(() => false, 20_000, 100, () => {
      if (shows(r, RELAY_PC) || relayPill(r)) relayShown++;
    });
    expect(failed).toBe(true);
    expect(relayShown).toBe(0);
    expect(shows(r, LOCAL_PC)).toBe(true);
  });
});
