/* eslint-disable import/first -- the mocks must come before the modules they replace */
// #151: through the relay, every tab opens on the snapshot the relay signed
// and the hub keeps (Conso, Wi-Fi and its reserved-Wi-Fi card, the Wi-Fi
// deny list), checked by the core, dated by it: no command is waited for. A
// command only refreshes what is older than its kind's freshness, in the
// background, or on a pull-to-refresh. A hub without the snapshot (older
// than #151) leaves the command to answer, as before (remoteHouse.test.tsx).
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { Alert, Text, View } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn() },
  Stack: { Screen: () => null },
  useLocalSearchParams: () => ({ mac: 'ac:bb:cc:00:00:22' }),
}));
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async () => null,
  setItemAsync: async () => undefined,
  deleteItemAsync: async () => undefined,
}));
jest.mock('../alerts/alerts', () => ({ checkNewDevices: async () => 0, enforceAutoReject: async () => 0 }));
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test', publicKeys: [] } }));
jest.mock('../licensing/household', () => ({
  withHousehold: (run: (tok: string, id: string) => Promise<unknown>) => run('tok', 'T1'),
}));
const mockHub = {
  trustBundle: jest.fn(),
  routerDevices: jest.fn(),
  routerSnapshot: jest.fn(),
  relayStatus: jest.fn(),
  deviceCommand: jest.fn(),
  routerCommand: jest.fn(),
  command: jest.fn(),
};
jest.mock('../licensing/hub', () => ({
  get hub() {
    return mockHub;
  },
}));

import KerguiCore from '../../modules/kergui-core';
import UsageTab from '../app/(tabs)/usage';
import WiFi from '../app/(tabs)/wifi';
import DeviceScreen from '../app/device/[mac]';
import { useAccount } from '../licensing/account';
import { useEntitlement } from '../licensing/entitlement';
import { useSession } from '../session/store';
import { TabStatus } from '../ui/StatusPill';

const core = KerguiCore as unknown as Record<string, jest.Mock>;
const PC = 'ac:bb:cc:00:00:22';
const BUNDLE = { payload: 'UA==', sig: 'Uw==', version: 3 };
const minutesAgo = (m: number) => new Date(Date.now() - m * 60_000).toISOString();

// What the relay answers, per "METHOD path": [status, body].
let answers: Record<string, [number, unknown]> = {};
let readAt = minutesAgo(3);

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
  for (let i = 0; i < 80 && !until(); i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 10))));
}

async function render(ui: React.ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } } });
  qc = client;
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={client}>
        <PaperProvider settings={{ icon: iconAsText }}>{ui}</PaperProvider>
      </QueryClientProvider>,
    );
  });
  await settle();
  return root;
}

const all = (r: Root, id: string) => r.container.queryAll((n) => n.props.testID === id);
const byId = (r: Root, id: string) => all(r, id)[0];
const text = (r: Root) => texts(r.container).join('\n');

/** A tab as the app draws it: its pill in the top bar, the screen under it (#147). */
const inTab = (tab: 'usage' | 'wifi', ui: React.ReactElement) => (
  <>
    <View testID="header">
      <TabStatus tab={tab} />
    </View>
    <View testID="content">{ui}</View>
  </>
);
const part = (r: Root, id: string) => texts(byId(r, id)).join('\n');
const press = async (node: TestInstance) =>
  act(async () => void node.props.onClick({ nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined }));
const signed = () => core.signRemoteRequest.mock.calls.map(([, , m, p, b]) => `${m} ${p}${b ? ' ' + b : ''}`);
// What the core keeps itself (the names, the approvals, auto-reject's setting, the consumption) is not the box.
const boxCalls = () =>
  core.request.mock.calls
    .map(([m, p]) => `${m} ${p}`)
    .filter(
      (c) =>
        c !== 'GET /api/autoreject' &&
        c !== 'GET /api/approvals' &&
        !c.endsWith(' /api/labels') &&
        // The consumption the core keeps and merges (#149).
        c !== 'GET /api/usage' &&
        c !== 'POST /api/usage/others',
    );

let alert: jest.SpyInstance;

beforeEach(() => {
  readAt = minutesAgo(3);
  answers = {
    'GET /api/usage': [200, [{ mac: PC, period: '2026-11', bytes: 3_000_000_000, sent: 1_000_000_000, received: 2_000_000_000 }]],
    // Two networks on: the last one is never turned off (#113).
    'GET /api/wifi/ssids': [
      200,
      [
        { id: 'DEV.WIFI.AP1', alias: 'SSID1', band: '2.4GHz', name: 'MonWiFi-2G', enabled: true, hidden: false, security: 'WPA2' },
        { id: 'DEV.WIFI.AP5', alias: 'SSID5', band: '5GHz', name: 'MonWiFi-5G', enabled: true, hidden: false, security: 'WPA2' },
      ],
    ],
    'GET /api/wifi/blocked': [200, []],
  };
  for (const m of Object.values(mockHub)) m.mockReset();
  for (const k of ['request', 'remoteRelays', 'openDeviceSnapshot', 'openSnapshot', 'signRemoteRequest', 'verifyCommandResult']) core[k].mockReset();
  core.request.mockResolvedValue({ status: 500, body: '{"error":"the box must not be asked"}' });
  alert = jest.spyOn(Alert, 'alert');
  alert.mockImplementation((_t, _m, buttons?: { onPress?: () => void }[]) => buttons?.[1]?.onPress?.());
  useSession.setState({ session: { mode: 'router', routerUrl: 'http://192.168.1.1', pin: '' } });
  useAccount.setState({ account: { accountId: 'acc', phone: '+221770000001', sessionToken: 'kgs_x', expiresAt: '' } });
  const now = Math.floor(Date.now() / 1000);
  useEntitlement.setState({
    boxId: 'ZTEG00000001',
    token: 'x.y',
    claims: { account: 'acc', boxId: 'ZTEG00000001', tier: 'max', expiresAt: now + 86400, issuedAt: now, keyId: 'k' },
  });
  mockHub.trustBundle.mockResolvedValue(BUNDLE);
  mockHub.relayStatus.mockResolvedValue({ state: 'active', agentId: 'A1', lastSeenAt: new Date().toISOString(), ageSeconds: 5 });
  mockHub.routerDevices.mockResolvedValue({ snapshot: { payload: 'cA==', sig: 'cw==' }, agentId: 'A1', asOf: minutesAgo(1) });
  core.remoteRelays.mockResolvedValue(JSON.stringify({ owner: true, relays: [{ agentId: 'A1', kind: 'phone' }] }));
  core.openDeviceSnapshot.mockResolvedValue(
    JSON.stringify({
      agentId: 'A1',
      asOf: minutesAgo(1),
      devices: [{ MAC: PC, IP: '192.168.1.10', Hostname: 'Laptop-Bureau', CustomName: '', Vendor: '', SSID: 'DEV.WIFI.AP5', Connected: true, Blocked: false, NewlySeen: false }],
    }),
  );
  // The core signs: the command id names the request, so the relay's
  // answer can be looked up by it.
  core.signRemoteRequest.mockImplementation(async (_t: string, _b: string, method: string, path: string, body: string) =>
    JSON.stringify({ payload: 'UA==', sig: 'Uw==', body: body ? 'Yg==' : '', cmdId: `${method} ${path}`, method, path, expiresAt: new Date(Date.now() + 60_000).toISOString() }),
  );
  mockHub.routerCommand.mockImplementation(async () => ({ commandId: 'x', status: 'done', result: { payload: 'cg==', sig: 'cw==' } }));
  core.verifyCommandResult.mockImplementation(async (_t: string, cmdId: string) => {
    const [status, body] = answers[cmdId] ?? [200, {}];
    return JSON.stringify({ agentId: 'A1', status, body, executedAt: readAt });
  });
  // The hub serves the relay's snapshots, the core opens them.
  snaps = {
    usage: { asOf: minutesAgo(1), body: [{ mac: PC, period: '2026-11', bytes: 5_000_000_000, sent: 1_000_000_000, received: 4_000_000_000 }] },
    ssids: {
      asOf: minutesAgo(1),
      body: {
        relay_mac: '02:00:00:00:00:99',
        ssids: [
          { id: 'DEV.WIFI.AP1', alias: 'SSID1', band: '2.4GHz', name: 'Maison-2G', enabled: true, hidden: false, security: 'WPA2' },
          { id: 'DEV.WIFI.AP5', alias: 'SSID5', band: '5GHz', name: 'Maison-5G', enabled: true, hidden: false, security: 'WPA2' },
        ],
      },
    },
    wifi_lock: { asOf: minutesAgo(1), body: lockState('closed') },
    wifi_blocked: { asOf: minutesAgo(1), body: [PC.toUpperCase()] },
  };
  mockHub.routerSnapshot.mockImplementation(async (_tok: string, _t: string, kind: string) =>
    snaps[kind] ? { snapshot: { payload: kind, sig: 'cw==' }, agentId: 'A1', asOf: snaps[kind].asOf } : null,
  );
  core.openSnapshot.mockImplementation(async (_t: string, _b: string, kind: string, raw: string) => {
    const s = snaps[kind];
    if (!s || JSON.parse(raw).payload !== kind) throw new Error('trust: not this snapshot');
    return JSON.stringify({ agentId: 'A1', kind, asOf: s.asOf, body: s.body });
  });
});

/** The relay's snapshots by kind: when it read the box, what it read. */
let snaps: Record<string, { asOf: string; body: unknown }> = {};

/** The reserved Wi-Fi as GET /api/wifi/lock answers it. */
function lockState(state: string) {
  return {
    state,
    aps: [{ id: 'DEV.WIFI.AP1', band: '2.4GHz', name: 'Maison-2G', mode: state === 'closed' ? 'Allow' : 'Disabled', visitors: false }],
    household_aps: ['DEV.WIFI.AP1'],
    visitor_aps: [],
    visitors_closed: false,
    window: { until: '', minutes_left: 0, can_extend: false },
    allowed: 2,
    places: 32,
    places_known: true,
    found_open: false,
    intended: state === 'closed',
    since: minutesAgo(60),
    cut: [],
  };
}

/** The reads the core signed for the relay: the commands that went through the hub. */
const reads = () => signed().filter((s) => s.startsWith('GET '));

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
  alert.mockRestore();
});


// A read through the relay that never comes back: nothing may wait for it.
const relayNeverAnswers = () => mockHub.routerCommand.mockImplementation(() => new Promise(() => undefined));

test('Conso opens on the relay’s snapshot of the month, merged by this phone, with no command', async () => {
  relayNeverAnswers();
  const handed: unknown[] = [];
  core.request.mockImplementation(async (method: string, path: string, body: string) => {
    if (method === 'POST' && path === '/api/usage/others') {
      handed.push(JSON.parse(body));
      return { status: 200, body: '{"months":1,"days":0}' };
    }
    if (method === 'GET' && path === '/api/usage') return { status: 200, body: JSON.stringify(snaps.usage.body) };
    return { status: 500, body: '{"error":"the box must not be asked"}' };
  });
  const r = await render(inTab('usage', <UsageTab />));
  await settle(() => text(r).includes('5 Go'));
  expect(text(r)).toContain('Ce mois-ci : 5 Go pour toute la maison');
  // Dated by the relay's read, which the core checked.
  expect(part(r, 'header')).toContain('Via le relais · il y a 1 min');
  expect(core.openSnapshot).toHaveBeenCalledWith('T1', JSON.stringify(BUNDLE), 'usage', JSON.stringify({ payload: 'usage', sig: 'cw==' }));
  // The same path as the command's answer (#149): handed to the core, merged.
  expect(handed).toEqual([{ usage: snaps.usage.body }]);
  expect(reads()).toEqual([]);
  expect(boxCalls()).toEqual([]);
});

test('Wi-Fi opens on the relay’s snapshots: the networks and the reserved Wi-Fi, with no command', async () => {
  relayNeverAnswers();
  const r = await render(inTab('wifi', <WiFi />));
  await settle(() => !!byId(r, 'wifi-ssid-DEV.WIFI.AP5') && !!byId(r, 'lock-state'));
  expect(text(r)).toContain('Maison-5G');
  expect(part(r, 'header')).toContain('Via le relais · il y a 1 min');
  expect(texts(byId(r, 'lock-state'))).toEqual(['Réservé à la maison']);
  expect(texts(byId(r, 'lock-remote')).join('')).toBe('Lu il y a 1 min');
  expect(reads()).toEqual([]);
  expect(boxCalls()).toEqual([]);
});

test('the device sheet opens on the relay’s snapshot of the Wi-Fi deny list, with no command', async () => {
  relayNeverAnswers();
  const r = await render(<DeviceScreen />);
  await settle(() => !!byId(r, 'device-trust-more'));
  await press(byId(r, 'device-trust-more'));
  await settle(() => !!byId(r, 'device-trust-cut-row'));
  expect(mockHub.routerSnapshot).toHaveBeenCalledWith('tok', 'T1', 'wifi_blocked');
  expect(reads()).toEqual([]);
  expect(boxCalls()).toEqual([]);
});

test('a box that cannot reserve its Wi-Fi says so from its snapshot, with no command', async () => {
  relayNeverAnswers();
  snaps.wifi_lock = { asOf: minutesAgo(1), body: null };
  const r = await render(inTab('wifi', <WiFi />));
  await settle(() => !!byId(r, 'lock-card-unable'));
  expect(byId(r, 'lock-card-unable')).toBeDefined();
  expect(reads()).toEqual([]);
});

test('an old snapshot is shown at once, and a command refreshes it in the background', async () => {
  snaps.ssids.asOf = minutesAgo(10);
  const later = [{ id: 'DEV.WIFI.AP5', alias: 'SSID5', band: '5GHz', name: 'Maison-Neuf', enabled: true, hidden: false, security: 'WPA2' }];
  answers['GET /api/wifi/ssids'] = [200, later];
  readAt = minutesAgo(0);
  // The relay answers once the test lets it.
  let answer: () => void = () => undefined;
  mockHub.routerCommand.mockImplementation(
    () => new Promise((ok) => (answer = () => ok({ commandId: 'x', status: 'done', result: { payload: 'cg==', sig: 'cw==' } }))),
  );
  const r = await render(inTab('wifi', <WiFi />));
  await settle(() => text(r).includes('Maison-5G'));
  expect(part(r, 'header')).toContain('Via le relais · il y a 10 min');
  // The refresh is on its way, the snapshot on screen meanwhile.
  await settle(() => reads().includes('GET /api/wifi/ssids'));
  expect(text(r)).toContain('Maison-5G');
  await act(async () => answer());
  await settle(() => text(r).includes('Maison-Neuf'));
  expect(text(r)).not.toContain('Maison-5G');
  expect(part(r, 'header')).toContain('Via le relais · à l’instant');
  // One refresh, not one per round.
  expect(reads().filter((s) => s === 'GET /api/wifi/ssids')).toHaveLength(1);
});

test('a pull-to-refresh asks the relay even when the snapshot is fresh', async () => {
  const r = await render(inTab('wifi', <WiFi />));
  await settle(() => text(r).includes('Maison-5G'));
  expect(reads()).toEqual([]);
  const scroll = r.container.queryAll((n) => typeof n.props.refreshControl === 'object' && !!n.props.refreshControl)[0];
  await act(async () => void scroll.props.refreshControl.props.onRefresh());
  await settle(() => reads().includes('GET /api/wifi/ssids') && reads().includes('GET /api/wifi/lock'));
  expect(reads()).toContain('GET /api/wifi/ssids');
  expect(reads()).toContain('GET /api/wifi/lock');
});

test('a snapshot the core does not believe is not shown: the command answers', async () => {
  core.openSnapshot.mockRejectedValue(new Error('trust: signing key is not in the trust bundle'));
  const r = await render(inTab('wifi', <WiFi />));
  await settle(() => text(r).includes('MonWiFi-5G'));
  expect(text(r)).not.toContain('Maison-5G');
  expect(reads()).toContain('GET /api/wifi/ssids');
});
