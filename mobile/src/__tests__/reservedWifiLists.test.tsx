/* eslint-disable import/first -- the mocks must come before the modules they replace */
// The reserved Wi-Fi network by network (#160): before reserving, a list per
// network of the house, the devices seen on it checked, the protected ones
// checked for good, a live counter of the box's shared places and
// « Réserver » off beyond them; « Autoriser » while reserved asks on which
// network(s), by default the one the device connects to. And the networks
// themselves (#167): a box per network of the house, only this phone's
// ticked by default, « Réserver » off with none, and a network left out
// never sent.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { Alert, Text } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn() },
  Stack: { Screen: () => null },
  useLocalSearchParams: () => ({}),
  useNavigation: () => ({ addListener: () => () => undefined }),
}));
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async () => null,
  setItemAsync: async () => undefined,
  deleteItemAsync: async () => undefined,
}));
jest.mock('../alerts/alerts', () => ({ checkNewDevices: async () => 0, enforceAutoReject: async () => 0 }));
jest.mock('../licensing/config', () => ({ config: { hubUrl: '', publicKeys: [] } }));
jest.mock('../features/relayPolicy', () => ({
  syncRelayPolicy: async () => 'skipped',
  refreshEnforcer: async () => 'phone',
  forgetRelayPolicy: () => undefined,
}));

import KerguiCore from '../../modules/kergui-core';
import Devices from '../app/(tabs)/devices';
import WiFi from '../app/(tabs)/wifi';
import type { Device, WiFiLockStatus } from '../core/types';
import { networkStates, reserveConfirmBody } from '../lib/trust';
import { useLockPanel, useLockPrefs, useTrustState } from '../features/wifiLock';
import { useEntitlement } from '../licensing/entitlement';
import { useSession } from '../session/store';

const AP1 = 'DEV.WIFI.AP1';
const AP5 = 'DEV.WIFI.AP5';
const SELF = 'fa:4b:47:00:00:86';
const RELAY = 'ac:bb:cc:00:00:11';
const PC = 'ac:bb:cc:00:00:22';
const TV = 'ac:bb:cc:00:00:44';
const TABLET = 'ac:bb:cc:00:00:66';
const ENC = encodeURIComponent;
const request = KerguiCore.request as jest.Mock;

const dev = (mac: string, over: Partial<Device> = {}): Device => ({
  ID: mac,
  MAC: mac,
  IP: '192.168.1.10',
  Hostname: '',
  CustomName: '',
  Vendor: '',
  SSID: 'MonWiFi-2G',
  FirstSeen: new Date(Date.now() - 3_600_000).toISOString(),
  LastSeen: new Date().toISOString(),
  Connected: true,
  Blocked: false,
  NewlySeen: false,
  ...over,
});

const APS: WiFiLockStatus['aps'] = [
  { id: AP1, band: '2.4GHz', name: 'MonWiFi-2G', mode: 'Disabled', visitors: false },
  { id: AP5, band: '5GHz', name: 'MonWiFi-5G', mode: 'Disabled', visitors: false },
];

const lockStatus = (over: Partial<WiFiLockStatus> = {}): WiFiLockStatus => ({
  state: 'open',
  aps: APS,
  household_aps: [AP1, AP5],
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
  ...over,
});

let lock: WiFiLockStatus;
let slots: number;
const approved = new Set([PC, TV, TABLET]);

/** The phone's core: a preview network by network (#160). selfSSID: the network this phone is on. */
function core(o: { lock?: WiFiLockStatus; slots?: number; selfSSID?: string } = {}) {
  lock = o.lock ?? lockStatus();
  slots = o.slots ?? 34;
  const selfSSID = o.selfSSID ?? 'MonWiFi-2G';
  request.mockImplementation(async (method: string, path: string, raw: string) => {
    const ok = (v: unknown = {}) => ({ status: 200, body: JSON.stringify(v) });
    const body = raw ? JSON.parse(raw) : {};
    if (method === 'GET' && path === '/api/devices')
      return ok(
        [
          dev(SELF, { Mark: 'Self', Hostname: 'Mon-Telephone', SSID: selfSSID }),
          dev(RELAY, { Hostname: 'Relais' }),
          dev(PC, { Hostname: 'Laptop-Bureau', SSID: 'MonWiFi-5G' }),
          dev(TV, { CustomName: 'TV salon' }),
          dev(TABLET, { CustomName: 'Tablette', SSID: 'MonWiFi-5G' }),
        ].map((d) => ({ ...d, Approved: approved.has(d.MAC) || d.Mark === 'Self' })),
      );
    if (method === 'GET' && (path === '/api/wifi/blocked' || path === '/api/blocked')) return ok([]);
    if (method === 'GET' && path === '/api/wifi/ssids') return ok([]);
    if (method === 'GET' && path === '/api/wifi/lock') return ok(lock);
    if (method === 'POST' && path === '/api/wifi/lock/close') {
      const always = [SELF, RELAY];
      const p = {
        household_aps: [AP1, AP5],
        visitor_aps: [],
        closed_aps: [AP1, AP5],
        networks: body.networks ?? [AP1, AP5],
        visitors_closed: false,
        devices: [...always, PC, TV, TABLET],
        always,
        relays: [RELAY],
        self: SELF,
        self_private: false,
        places: 17,
        places_known: true,
        full: null,
        closed: !body.preview,
        lists: { [AP1]: [...always, PC, TV, TABLET], [AP5]: [...always, PC, TV, TABLET] },
        per_network: false,
        candidates: [...always, PC, TV, TABLET],
        seen: { [AP1]: [TV], [AP5]: [PC, TABLET] },
        suggested: { [AP1]: [...always, TV], [AP5]: [...always, PC, TABLET] },
        slots,
        slots_known: true,
        rules: 10,
      };
      if (!body.preview) lock = { ...lock, state: 'closed', intended: true };
      return ok(p);
    }
    if (method === 'GET' && path === '/api/approvals') return ok({ macs: [...approved], unsynced: [] });
    if (method === 'GET' && path === '/api/relay-devices') return ok({ macs: [RELAY] });
    const ap = /^\/api\/approvals\/(.+)$/.exec(path);
    if (ap && method === 'PUT') return approved.add(decodeURIComponent(ap[1])), ok();
    if (ap && method === 'DELETE') return approved.delete(decodeURIComponent(ap[1])), ok();
    if (/^\/api\/devices\/[^/]+\/accept$/.test(path)) return ok();
    if (method === 'GET' && path === '/api/autoreject') return ok({ enabled: false, since: '', delay_minutes: 15, devices: [] });
    if (method === 'POST' && path === '/api/usage/sample') return ok({ devices: 0, bytes: 0, baseline: true });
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

async function settle(until: () => boolean = () => false) {
  for (let i = 0; i < 60 && !until(); i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 10))));
}

async function render(ui: React.ReactElement) {
  const client = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false, gcTime: 0 } } });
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

const byId = (r: Root, id: string) => r.container.queryAll((n) => n.props.testID === id)[0];
const text = (r: Root) => texts(r.container).join('\n');
const press = async (node: TestInstance) =>
  act(async () => void node.props.onClick({ nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined }));
const calls = (method: string, path: string) => request.mock.calls.filter(([m, p]) => m === method && p === path);
const checked = (r: Root, id: string) => !!byId(r, id).props.accessibilityState?.checked;
const disabled = (r: Root, id: string) => !!byId(r, id).props.accessibilityState?.disabled;

let alert: jest.SpyInstance;

beforeEach(() => {
  request.mockReset();
  approved.clear();
  for (const m of [PC, TV, TABLET]) approved.add(m);
  alert = jest.spyOn(Alert, 'alert');
  // « Oui » on the one confirmation (the system alert: no ConfirmHost here).
  alert.mockImplementation((_t, _m, buttons?: { onPress?: () => void }[]) => buttons?.[1]?.onPress?.());
  useSession.setState({ session: { mode: 'router', routerUrl: 'http://192.168.1.1', pin: '' } });
  // Reviewed once, and the 5 GHz network answered: it is the house's (D2).
  useLockPrefs.setState({ loaded: true, byBox: { 'http://192.168.1.1': { reviewed: true, visitors: { 'MonWiFi-5G': 'no' } } } });
  useLockPanel.setState({ open: false });
  useTrustState.setState({ pending: {}, last: null });
  const now = Math.floor(Date.now() / 1000);
  useEntitlement.setState({
    boxId: 'ZTEG00000001',
    token: 'x.y',
    claims: { account: 'acc_1', boxId: 'ZTEG00000001', tier: 'max', expiresAt: now + 86400, issuedAt: now, keyId: 'k' },
  });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
  alert.mockRestore();
});

async function openPanel() {
  const r = await render(<WiFi />);
  await settle(() => !!byId(r, 'lock-manage'));
  await press(byId(r, 'lock-manage'));
  await settle(() => !!byId(r, 'lock-lists'));
  return r;
}

/** Ticks (or unticks) the network ap. */
const tickNetwork = async (r: Root, ap: string) => {
  await press(byId(r, `lock-net-${ap}`));
  await settle();
};

describe('choosing the networks to reserve (#167)', () => {
  it('a box per network of the house; this phone\'s network alone ticked, the other one\'s devices hidden', async () => {
    core();
    const r = await openPanel();
    expect(texts(byId(r, `lock-net-${AP1}`)).join('')).toContain('MonWiFi-2G (2,4 GHz)');
    expect(texts(byId(r, `lock-net-${AP5}`)).join('')).toContain('MonWiFi-5G (5 GHz)');
    expect(checked(r, `lock-net-${AP1}`)).toBe(true);
    expect(checked(r, `lock-net-${AP5}`)).toBe(false);
    expect(byId(r, `lock-list-${AP1}-${TV}`)).toBeDefined();
    expect(byId(r, `lock-list-${AP5}-${PC}`)).toBeUndefined();
    // Only the ticked network counts: this phone, the relay, the TV.
    expect(texts(byId(r, 'lock-count')).join('')).toBe('3 appareils sur 34 places');
    // The preview is asked for the ticked network, for its free places.
    expect(calls('POST', '/api/wifi/lock/close').some(([, , b]) => JSON.stringify(JSON.parse(b).networks) === JSON.stringify([AP1]))).toBe(
      true,
    );
    await tickNetwork(r, AP5);
    expect(checked(r, `lock-net-${AP5}`)).toBe(true);
    expect(byId(r, `lock-list-${AP5}-${PC}`)).toBeDefined();
    expect(texts(byId(r, 'lock-count')).join('')).toBe('7 appareils sur 34 places');
  });

  it('no network ticked: « Réserver » off, and why', async () => {
    core();
    const r = await openPanel();
    expect(disabled(r, 'lock-reserve')).toBe(false);
    await tickNetwork(r, AP1);
    expect(checked(r, `lock-net-${AP1}`)).toBe(false);
    expect(disabled(r, 'lock-reserve')).toBe(true);
    expect(texts(byId(r, 'lock-networks-none')).join('')).toBe('Cochez au moins un réseau à réserver.');
  });

  it('this phone on no network of the house: nothing ticked', async () => {
    core({ selfSSID: 'Voisin' });
    const r = await openPanel();
    expect(checked(r, `lock-net-${AP1}`)).toBe(false);
    expect(checked(r, `lock-net-${AP5}`)).toBe(false);
    expect(disabled(r, 'lock-reserve')).toBe(true);
  });

  it('« Réserver » sends the network ticked alone, and its list alone', async () => {
    core();
    const r = await openPanel();
    await press(byId(r, 'lock-reserve'));
    await settle(() => calls('POST', '/api/wifi/lock/close').some(([, , b]) => !JSON.parse(b).preview));
    const sent = JSON.parse(calls('POST', '/api/wifi/lock/close').find(([, , b]) => !JSON.parse(b).preview)![2]);
    expect(sent.networks).toEqual([AP1]);
    expect(Object.keys(sent.allow)).toEqual([AP1]);
    expect(new Set(sent.allow[AP1])).toEqual(new Set([SELF, RELAY, TV]));
  });
});

describe('reserving network by network (#160)', () => {
  it('one list per network, the devices seen there checked, the protected ones checked for good, a live counter', async () => {
    core();
    const r = await openPanel();
    await tickNetwork(r, AP5);
    // Seen on the 2.4 GHz network: the TV only; on the 5 GHz one, the laptop and the tablet.
    expect(checked(r, `lock-list-${AP1}-${TV}`)).toBe(true);
    expect(checked(r, `lock-list-${AP1}-${PC}`)).toBe(false);
    expect(checked(r, `lock-list-${AP5}-${PC}`)).toBe(true);
    expect(checked(r, `lock-list-${AP5}-${TV}`)).toBe(false);
    // This phone and the relay: checked, and cannot be unchecked.
    for (const ap of [AP1, AP5])
      for (const m of [SELF, RELAY]) {
        expect(checked(r, `lock-list-${ap}-${m}`)).toBe(true);
        expect(disabled(r, `lock-list-${ap}-${m}`)).toBe(true);
      }
    expect(text(r)).toContain('Ce téléphone · Toujours autorisé');
    // Every box of every network counts: 3 + 4.
    expect(texts(byId(r, 'lock-count')).join('')).toBe('7 appareils sur 34 places');
    await press(byId(r, `lock-list-${AP1}-${PC}`));
    expect(texts(byId(r, 'lock-count')).join('')).toBe('8 appareils sur 34 places');
    await press(byId(r, `lock-list-${AP5}-${TABLET}`));
    expect(texts(byId(r, 'lock-count')).join('')).toBe('7 appareils sur 34 places');
    // A protected box does not move.
    await press(byId(r, `lock-list-${AP1}-${SELF}`));
    expect(texts(byId(r, 'lock-count')).join('')).toBe('7 appareils sur 34 places');
  });

  it('« Réserver » sends the lists of each network', async () => {
    core();
    const r = await openPanel();
    await tickNetwork(r, AP5);
    await press(byId(r, `lock-list-${AP1}-${PC}`));
    await press(byId(r, 'lock-reserve'));
    await settle(() => calls('POST', '/api/wifi/lock/close').some(([, , b]) => !JSON.parse(b).preview));
    const sent = JSON.parse(calls('POST', '/api/wifi/lock/close').find(([, , b]) => !JSON.parse(b).preview)![2]);
    expect(new Set(sent.allow[AP1])).toEqual(new Set([SELF, RELAY, TV, PC]));
    expect(new Set(sent.allow[AP5])).toEqual(new Set([SELF, RELAY, PC, TABLET]));
    expect(new Set(sent.networks)).toEqual(new Set([AP1, AP5]));
    expect(alert.mock.calls[0][1]).toContain('Seuls les 5 appareils autorisés');
  });

  it('beyond the free places: « Réserver » off, and how many to uncheck', async () => {
    core({ slots: 6 });
    const r = await openPanel();
    await tickNetwork(r, AP5);
    expect(texts(byId(r, 'lock-count')).join('')).toBe('7 appareils sur 6 places');
    expect(texts(byId(r, 'lock-slots-over')).join('')).toBe('La box n’a que 6 places. Décochez encore 1 appareil.');
    expect(byId(r, 'lock-reserve').props.accessibilityState?.disabled).toBe(true);
    await press(byId(r, `lock-list-${AP5}-${TABLET}`));
    expect(byId(r, 'lock-slots-over')).toBeUndefined();
    expect(byId(r, 'lock-reserve').props.accessibilityState?.disabled).toBe(false);
  });
});

describe('« Autoriser » while the Wi-Fi is reserved asks on which network(s) (#160)', () => {
  it('by default the one it connects to; the PUT names the networks checked', async () => {
    approved.delete(TABLET);
    core({ lock: lockStatus({ state: 'closed', intended: true, aps: APS.map((a) => ({ ...a, mode: 'Allow' })) }) });
    const r = await render(<Devices />);
    await settle(() => !!byId(r, `device-trust-${TABLET}`));
    await press(byId(r, `device-trust-${TABLET}`));
    await settle(() => !!byId(r, 'trust-panel-authorised'));
    await press(byId(r, 'trust-panel-authorised'));
    await settle(() => !!byId(r, 'trust-panel-networks'));
    expect(text(r)).toContain('Sur quel réseau réservé ?');
    expect(calls('PUT', `/api/approvals/${ENC(TABLET)}`)).toHaveLength(0);
    // The tablet connects to the 5 GHz network: that one is checked.
    expect(checked(r, `trust-panel-network-${AP5}`)).toBe(true);
    expect(checked(r, `trust-panel-network-${AP1}`)).toBe(false);
    await press(byId(r, `trust-panel-network-${AP1}`));
    await press(byId(r, 'trust-panel-networks-go'));
    await settle(() => calls('PUT', `/api/approvals/${ENC(TABLET)}`).length > 0);
    const body = JSON.parse(calls('PUT', `/api/approvals/${ENC(TABLET)}`)[0][2]);
    expect(new Set(body.aps)).toEqual(new Set([AP1, AP5]));
  });

  it('one reserved network: no question', async () => {
    approved.delete(TABLET);
    core({
      lock: lockStatus({ state: 'closed', intended: true, household_aps: [AP1], aps: [{ ...APS[0], mode: 'Allow' }] }),
    });
    const r = await render(<Devices />);
    await settle(() => !!byId(r, `device-trust-${TABLET}`));
    await press(byId(r, `device-trust-${TABLET}`));
    await settle(() => !!byId(r, 'trust-panel-authorised'));
    await press(byId(r, 'trust-panel-authorised'));
    await settle(() => calls('PUT', `/api/approvals/${ENC(TABLET)}`).length > 0);
    expect(byId(r, 'trust-panel-networks')).toBeUndefined();
    expect(calls('PUT', `/api/approvals/${ENC(TABLET)}`)[0][2]).toBe('');
  });
});

describe('networks as headers, devices under them (#171)', () => {
  it('each network is a header with a Wi-Fi icon and its count; its devices are indented with their type icon', async () => {
    core();
    const r = await openPanel();
    const head = texts(byId(r, `lock-net-${AP1}`)).join('|');
    expect(head).toContain('icon:wifi');
    expect(head).toContain('MonWiFi-2G (2,4 GHz)');
    // This phone, the relay, the TV: 3 of the 5 devices offered.
    expect(head).toContain('3 sur 5');
    expect(byId(r, `lock-net-${AP1}`).props.accessibilityLabel).toContain('3 appareils cochés sur 5');
    // The devices are in the indented group of their network, each with its icon.
    const group = byId(r, `lock-devices-${AP1}`);
    expect(group).toBeDefined();
    expect(group.queryAll((n) => n.props.testID === `lock-list-${AP1}-${TV}`)).toHaveLength(1);
    expect(byId(r, `lock-kind-${AP1}-${TV}`)).toBeDefined();
    expect(texts(byId(r, `lock-list-${AP1}-${TV}`)).join('|')).toMatch(/icon:\S+\|TV salon/);
    expect(texts(byId(r, `lock-list-${AP1}-${PC}`)).join('|')).toContain('icon:laptop');
    // « Toujours autorisé » stays greyed, in the same group.
    const mine = byId(r, `lock-list-${AP1}-${SELF}`);
    expect(group.queryAll((n) => n === mine)).toHaveLength(1);
    expect(disabled(r, `lock-list-${AP1}-${SELF}`)).toBe(true);
    expect(texts(mine).join('')).toContain('Ce téléphone · Toujours autorisé');
  });

  it('an unticked network collapses its devices, and says it stays open', async () => {
    core();
    const r = await openPanel();
    expect(byId(r, `lock-devices-${AP5}`)).toBeUndefined();
    expect(texts(byId(r, `lock-net-${AP5}`)).join('|')).toContain('Reste ouvert');
    await tickNetwork(r, AP5);
    expect(byId(r, `lock-devices-${AP5}`)).toBeDefined();
    await tickNetwork(r, AP5);
    expect(byId(r, `lock-devices-${AP5}`)).toBeUndefined();
  });

  it('the confirmation names the networks reserved and the ones left open', async () => {
    core();
    const r = await openPanel();
    await press(byId(r, 'lock-reserve'));
    expect(alert.mock.calls[0][1]).toContain('pourront se connecter à MonWiFi-2G.');
    expect(alert.mock.calls[0][1]).toContain('MonWiFi-5G reste ouvert avec son mot de passe.');
  });

  it('the reserved card and panel say which network is reserved and which is open', async () => {
    core({ lock: lockStatus({ state: 'closed', intended: true, networks: [AP1], aps: APS.map((a) => ({ ...a, mode: 'Allow' })) }) });
    const r = await render(<WiFi />);
    await settle(() => !!byId(r, 'lock-networks'));
    const line = 'MonWiFi-2G : réservé · MonWiFi-5G : ouvert avec mot de passe';
    expect(texts(byId(r, 'lock-networks')).join('')).toBe(line);
    await press(byId(r, 'lock-manage'));
    await settle(() => !!byId(r, 'lock-panel-networks'));
    expect(texts(byId(r, 'lock-panel-networks')).join('')).toBe(line);
  });
});

describe('the same network name on two bands (#171)', () => {
  const twin = [
    { id: 'A', band: '2.4GHz', name: 'Maestro-kergui', mode: 'Allow', visitors: false },
    { id: 'B', band: '2.4GHz', name: 'Make-money', mode: 'Disabled', visitors: false },
    { id: 'C', band: '5GHz', name: 'Make-money', mode: 'Disabled', visitors: false },
  ];
  it('the confirmation groups the bands of an open network', () => {
    expect(reserveConfirmBody(4, ['A'], ['A', 'B', 'C'], twin)).toBe(
      'Seuls les 4 appareils autorisés pourront se connecter à Maestro-kergui. Make-money (2,4 et 5 GHz) reste ouvert avec son mot de passe. Les autres appareils seront déconnectés dans la minute.',
    );
  });
  it('the reserved line groups them too', () => {
    const s = lockStatus({ state: 'closed', aps: twin, household_aps: ['A', 'B', 'C'], networks: ['A'] });
    expect(networkStates(s).line).toBe('Maestro-kergui : réservé · Make-money (2,4 et 5 GHz) : ouvert avec mot de passe');
  });
});
