/* eslint-disable import/first -- the mocks must come before the modules they replace */
// The reserved Wi-Fi's card is always there (#145): the owner's flagship
// feature, which the Wi-Fi tab used to hide away from home. At home the box's
// state and what can be done; through the relay the state it read, with its
// time, and « Se règle à la maison » (no write: the relay refuses them until
// wifi_lock_write is verified); on a box that cannot do it, one short line;
// before the first read, a skeleton. Its title says what it is, « Wi-Fi
// réservé à la maison », and the panel belongs to the screen: a switch
// between home and the relay never opens it again by itself. Fake clock.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { Text } from 'react-native';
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

import { router } from 'expo-router';

import KerguiCore from '../../modules/kergui-core';
import WiFi from '../app/(tabs)/wifi';
import { queryRetry } from '../features/retry';
import { useLockPanel, useLockPrefs } from '../features/wifiLock';
import { useAccount } from '../licensing/account';
import { useEntitlement } from '../licensing/entitlement';
import { useSession } from '../session/store';

const core = KerguiCore as unknown as Record<string, jest.Mock>;
const PIN = 'ab:cd:ef:01';
const BOX = 'https://192.168.1.1';
const BUNDLE = { payload: 'UA==', sig: 'Uw==', version: 3 };
const PC = 'ac:bb:cc:00:00:22';
const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString();

const TITLE = 'Wi-Fi réservé à la maison';
const AT_HOME_ONLY = 'Se règle à la maison, sur le Wi-Fi de la box.';
const UNABLE = 'Wi-Fi réservé à la maison : pas encore disponible sur cette box';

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
          <WiFi />
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  return root;
}

const byId = (r: Root, id: string) => r.container.queryAll((n) => n.props.testID === id)[0];
const text = (r: Root) => texts(r.container).join('\n');
const press = async (node: TestInstance) =>
  act(async () => void node.props.onClick({ nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined }));

const lock = (over: Record<string, unknown> = {}) => ({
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
  ...over,
});

const SSIDS = [{ id: 'DEV.WIFI.AP1', alias: 'SSID1', band: '2.4GHz', name: 'MonWiFi-2G', enabled: true, hidden: false, security: 'WPA2-PSK-AES' }];
const device = () => ({ MAC: PC, IP: '192.168.1.10', Hostname: 'Laptop-Bureau', CustomName: '', Vendor: '', SSID: 'MonWiFi-2G', Connected: true, Blocked: false, NewlySeen: false });

// Where the phone is, and what the box answers at home for its reserved Wi-Fi.
let home = true;
let boxLock: [number, unknown] = [200, lock()];
let boxLockHangs = false;
// What the relay answers, per "METHOD path": [status, body, asOf of its last read].
let relay: Record<string, [number, unknown, string?]> = {};

beforeEach(() => {
  jest.useFakeTimers({ now: Date.parse('2026-11-29T10:00:00Z'), doNotFake: ['nextTick', 'setImmediate', 'queueMicrotask'] });
  home = true;
  boxLock = [200, lock()];
  boxLockHangs = false;
  relay = {
    'GET /api/wifi/ssids': [200, SSIDS],
    'GET /api/wifi/lock': [200, lock({ state: 'closed', intended: true }), minutesAgo(5)],
  };
  for (const m of Object.values(mockHub)) m.mockReset();
  for (const k of ['request', 'certificateFingerprint', 'remoteRelays', 'openDeviceSnapshot', 'signRemoteRequest', 'verifyCommandResult']) core[k].mockReset();
  core.certificateFingerprint.mockImplementation(async (url: string) => {
    if (!home || url !== BOX) throw new Error('dial tcp 192.168.1.1:443: i/o timeout');
    return PIN.toUpperCase();
  });
  core.request.mockImplementation(async (method: string, path: string) => {
    const call = `${method} ${path}`;
    const box = ['GET /api/devices', 'GET /api/wifi/blocked', 'GET /api/blocked', 'GET /api/wifi/lock', 'GET /api/wifi/ssids', 'POST /api/usage/sample'].includes(call);
    if (box && !home) return { status: 502, body: '{"error":"router unreachable: Client.Timeout exceeded"}' };
    if (call === 'GET /api/wifi/lock') {
      if (boxLockHangs) return new Promise(() => undefined);
      return { status: boxLock[0], body: JSON.stringify(boxLock[1]) };
    }
    if (call === 'GET /api/devices') return { status: 200, body: JSON.stringify([device()]) };
    if (call === 'GET /api/wifi/ssids') return { status: 200, body: JSON.stringify(SSIDS) };
    if (call === 'GET /api/wifi/blocked') return { status: 200, body: '[]' };
    if (call === 'GET /api/blocked') return { status: 200, body: '{"devices":[]}' };
    if (call === 'GET /api/labels') return { status: 200, body: '{"labels":[]}' };
    if (call === 'POST /api/labels') return { status: 200, body: '{"changed":[]}' };
    if (call === 'GET /api/approvals') return { status: 200, body: '{"macs":[],"unsynced":[]}' };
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
  // The core signs: the command id names the request, so the relay's answer
  // can be looked up by it. A read the relay served from its last read of
  // the box says so, with when (#144).
  core.signRemoteRequest.mockImplementation(async (_t: string, _b: string, method: string, path: string, body: string) =>
    JSON.stringify({ payload: 'UA==', sig: 'Uw==', body: body ? 'Yg==' : '', cmdId: `${method} ${path}`, method, path, expiresAt: new Date(Date.now() + 60_000).toISOString() }),
  );
  mockHub.routerCommand.mockImplementation(async () => ({ commandId: 'x', status: 'done', result: { payload: 'cg==', sig: 'cw==' } }));
  core.verifyCommandResult.mockImplementation(async (_t: string, cmdId: string) => {
    const [status, body, asOf] = relay[cmdId] ?? [200, {}];
    return JSON.stringify({ agentId: 'A1', status, body, executedAt: new Date().toISOString(), ...(asOf ? { servedFrom: 'snapshot', asOf } : {}) });
  });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
  jest.useRealTimers();
});

/** The relay's card, read-only: the state it read, its time, and « Se règle à la maison ». */
const relayCard = (r: Root) => !!byId(r, 'lock-card') && !!byId(r, 'lock-remote');
const homeCard = (r: Root) => !!byId(r, 'lock-card') && !byId(r, 'lock-remote') && !!byId(r, 'lock-manage');

describe('at home: the card says what it is, then the state, and the action it offers', () => {
  test('open: « Wi-Fi réservé à la maison », « Ouvert avec mot de passe », « Réserver mon Wi-Fi »', async () => {
    const r = await render();
    await until(() => homeCard(r));
    expect(texts(byId(r, 'lock-title'))).toEqual([TITLE]);
    expect(texts(byId(r, 'lock-state'))).toEqual(['Ouvert avec mot de passe']);
    expect(texts(byId(r, 'lock-manage'))).toContain('Réserver mon Wi-Fi');
    expect(byId(r, 'lock-remote')).toBeUndefined();
    // The old title, which did not say what the feature does, is gone.
    expect(text(r)).not.toContain('Wi-Fi de la maison\n');
  });

  test('reserved: « Réservé à la maison » under the title, and « Gérer »', async () => {
    boxLock = [200, lock({ state: 'closed', intended: true })];
    const r = await render();
    await until(() => homeCard(r));
    expect(texts(byId(r, 'lock-title'))).toEqual([TITLE]);
    expect(texts(byId(r, 'lock-state'))).toEqual(['Réservé à la maison']);
    expect(texts(byId(r, 'lock-manage'))).toContain('Gérer');
  });

  test('without Max, reserving is not possible: the button says « Gérer »', async () => {
    useEntitlement.setState({ boxId: 'ZTEG00000001', token: null, claims: null });
    const r = await render();
    await until(() => homeCard(r));
    expect(texts(byId(r, 'lock-manage'))).toContain('Gérer');
    expect(texts(byId(r, 'lock-manage'))).not.toContain('Réserver mon Wi-Fi');
  });

  test('not read yet: a skeleton in its place, never nothing', async () => {
    boxLockHangs = true;
    const r = await render();
    await until(() => !!byId(r, 'wifi-ssid-DEV.WIFI.AP1'));
    expect(byId(r, 'lock-card-skeleton')).toBeDefined();
    expect(byId(r, 'lock-card')).toBeUndefined();
  });

  test('a box that cannot reserve its Wi-Fi (D11): one short card, no button', async () => {
    boxLock = [501, { error: 'not implemented: adapter cannot close the Wi-Fi' }];
    const r = await render();
    await until(() => !!byId(r, 'lock-card-unable'));
    expect(texts(byId(r, 'lock-card-unable')).join('')).toBe(UNABLE);
    expect(byId(r, 'lock-card')).toBeUndefined();
    expect(byId(r, 'lock-manage')).toBeUndefined();
    expect(byId(r, 'lock-card-skeleton')).toBeUndefined();
  });
});

describe('through the relay: the state it read, with its time, read-only', () => {
  test('away from the start: the relay’s last read of the box, « lu il y a 5 min », and no write', async () => {
    home = false;
    const r = await render();
    await until(() => relayCard(r));
    expect(texts(byId(r, 'lock-title'))).toEqual([TITLE]);
    expect(texts(byId(r, 'lock-state'))).toEqual(['Réservé à la maison']);
    expect(texts(byId(r, 'lock-remote')).join('')).toBe('Lu il y a 5 min');
    expect(texts(byId(r, 'lock-at-home')).join('')).toBe(AT_HOME_ONLY);
    // No button that writes, nor one that leads to a write.
    expect(byId(r, 'lock-manage')).toBeUndefined();
    expect(byId(r, 'lock-review')).toBeUndefined();
    expect(byId(r, 'lock-reclose')).toBeUndefined();
    expect(core.signRemoteRequest.mock.calls.map(([, , m, p]) => `${m} ${p}`)).toContain('GET /api/wifi/lock');
    expect(core.signRemoteRequest.mock.calls.filter(([, , m]) => m !== 'GET')).toEqual([]);
  });

  test('a box found open outside Kergui says so, without « Le refermer »', async () => {
    home = false;
    relay['GET /api/wifi/lock'] = [200, lock({ state: 'open', intended: true, found_open: true }), minutesAgo(2)];
    const r = await render();
    await until(() => relayCard(r));
    expect(texts(byId(r, 'lock-state'))).toEqual(['Ouvert avec mot de passe']);
    expect(text(r)).toContain('Le Wi-Fi a été ouvert en dehors de Kergui.');
    expect(byId(r, 'lock-reclose')).toBeUndefined();
  });

  test('the relay cannot read it now: the last state read at home, with its time', async () => {
    const r = await render();
    await until(() => homeCard(r));
    relay['GET /api/wifi/lock'] = [503, { error: 'busy' }];
    home = false;
    await act(async () => void qc!.invalidateQueries({ queryKey: ['wifi'] }));
    await until(() => relayCard(r), 60_000);
    expect(texts(byId(r, 'lock-state'))).toEqual(['Ouvert avec mot de passe']);
    await tick(5 * 60_000);
    expect(byId(r, 'lock-card')).toBeDefined();
    expect(texts(byId(r, 'lock-remote')).join('')).toMatch(/^Lu il y a (5|6) min$/);
    expect(byId(r, 'lock-manage')).toBeUndefined();
  });

  test('a box that cannot reserve its Wi-Fi, through the relay: the same short card', async () => {
    home = false;
    relay['GET /api/wifi/lock'] = [501, { error: 'not implemented' }];
    const r = await render();
    await until(() => !!byId(r, 'lock-card-unable'));
    expect(texts(byId(r, 'lock-card-unable')).join('')).toBe(UNABLE);
  });

  test('the card is never absent while the phone leaves home and comes back', async () => {
    const r = await render();
    await until(() => homeCard(r));
    let absent = 0;
    const present = () => {
      if (!byId(r, 'lock-card')) absent++;
    };
    home = false;
    await act(async () => void qc!.invalidateQueries({ queryKey: ['wifi'] }));
    await until(() => relayCard(r), 60_000, 100, present);
    home = true;
    await until(() => homeCard(r), 60_000, 100, present);
    expect(absent).toBe(0);
  });
});

describe('the panel belongs to the screen (#145)', () => {
  test('open at home, then away and back: it stays read-only, and once closed never opens again by itself', async () => {
    const r = await render();
    await until(() => homeCard(r));
    await press(byId(r, 'lock-manage'));
    await until(() => !!byId(r, 'lock-panel'));
    expect(byId(r, 'lock-reserve')).toBeDefined();
    expect(byId(r, 'lock-panel-house').props.accessibilityState?.disabled).toBe(false);
    (router.push as jest.Mock).mockClear();

    // Away: the panel stays, with what the relay read, and nothing to write.
    home = false;
    await act(async () => void qc!.invalidateQueries({ queryKey: ['wifi'] }));
    await until(() => relayCard(r), 60_000);
    await until(() => texts(byId(r, 'lock-panel-state') ?? r.container).includes('Réservé à la maison'), 10_000);
    expect(byId(r, 'lock-panel')).toBeDefined();
    expect(byId(r, 'lock-reserve')).toBeUndefined();
    expect(byId(r, 'lock-reopen')).toBeUndefined();
    expect(byId(r, 'lock-add')).toBeUndefined();
    expect(texts(byId(r, 'lock-panel-at-home')).join('')).toBe(AT_HOME_ONLY);
    // « Appareils de la maison » and « Réseaux des visiteurs » stay in it
    // (#146), off: they are changed at home, never through the relay.
    for (const id of ['lock-panel-house', 'lock-panel-visitors']) {
      expect(byId(r, id)).toBeDefined();
      expect(byId(r, id).props.accessibilityState?.disabled).toBe(true);
      await act(async () => void byId(r, id).props.onClick?.({ nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined }));
    }
    expect(router.push).not.toHaveBeenCalled();
    expect(byId(r, 'lock-panel')).toBeDefined();
    expect(core.signRemoteRequest.mock.calls.filter(([, , m]) => m !== 'GET')).toEqual([]);
    await press(byId(r, 'lock-panel-cancel'));
    expect(byId(r, 'lock-panel')).toBeUndefined();

    // Back home: the card offers its action again; the panel stays closed.
    home = true;
    await until(() => homeCard(r), 60_000);
    await tick(30_000);
    expect(byId(r, 'lock-panel')).toBeUndefined();
  });

  test('another screen asks once (« Voici les appareils »): it opens; a way out closes it, and nothing is left to open it again', async () => {
    const r = await render();
    await until(() => homeCard(r));
    await act(async () => useLockPanel.getState().show());
    await until(() => !!byId(r, 'lock-panel'), 5_000);
    // The request is taken: the store does not hold it.
    expect(useLockPanel.getState().open).toBe(false);
    await act(async () => useLockPanel.getState().hide());
    expect(byId(r, 'lock-panel')).toBeUndefined();
    home = false;
    await act(async () => void qc!.invalidateQueries({ queryKey: ['wifi'] }));
    await until(() => relayCard(r), 60_000);
    home = true;
    await until(() => homeCard(r), 60_000);
    await tick(30_000);
    expect(byId(r, 'lock-panel')).toBeUndefined();
  });

  test('asked while away: dropped, not served later at home', async () => {
    home = false;
    const r = await render();
    await until(() => relayCard(r));
    await act(async () => useLockPanel.getState().show());
    await tick(1_000);
    expect(byId(r, 'lock-panel')).toBeUndefined();
    home = true;
    await until(() => homeCard(r), 60_000);
    await tick(30_000);
    expect(byId(r, 'lock-panel')).toBeUndefined();
  });

  test('closed at home, away and back: it does not open by itself', async () => {
    const r = await render();
    await until(() => homeCard(r));
    await press(byId(r, 'lock-manage'));
    await until(() => !!byId(r, 'lock-panel'));
    await press(byId(r, 'lock-panel-cancel'));
    expect(byId(r, 'lock-panel')).toBeUndefined();
    home = false;
    await act(async () => void qc!.invalidateQueries({ queryKey: ['wifi'] }));
    await until(() => relayCard(r), 60_000);
    expect(byId(r, 'lock-panel')).toBeUndefined();
    home = true;
    await until(() => homeCard(r), 60_000);
    await tick(30_000);
    expect(byId(r, 'lock-panel')).toBeUndefined();
  });
});
