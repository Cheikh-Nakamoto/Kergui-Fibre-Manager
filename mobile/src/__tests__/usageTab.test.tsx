/* eslint-disable import/first -- the mocks must come before the modules they replace */
// The Conso tab (#32, free): the current month per device, most first, with
// sent / received, the device list's search, and the honest caveat: the
// real total is higher (#120, audit M10).
// The open app samples the box's counters on its own timer (#155), never
// with the tab's reads: the tabs mount it, so does this test.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { Text } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

const mockPush = jest.fn();
jest.mock('expo-router', () => ({
  router: { push: (...a: unknown[]) => mockPush(...a), replace: jest.fn(), back: jest.fn() },
}));
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async () => null,
  setItemAsync: async () => undefined,
  deleteItemAsync: async () => undefined,
}));
jest.mock('../alerts/alerts', () => ({ checkNewDevices: async () => 0, enforceAutoReject: async () => 0 }));

import KerguiCore from '../../modules/kergui-core';
import UsageTab from '../app/(tabs)/usage';
import { useUsageSampling } from '../features/usageSampling';
import { fr } from '../i18n/fr';
import { useSession } from '../session/store';

const request = KerguiCore.request as jest.Mock;
const PC = 'AC:BB:CC:00:00:22';
const PHONE = 'AC:BB:CC:00:00:33';
const TV = 'AC:BB:CC:00:00:44';

const device = (mac: string, name: string) => ({
  ID: mac, MAC: mac, IP: '192.168.1.10', Hostname: name, CustomName: '', Vendor: '', SSID: '',
  FirstSeen: '', LastSeen: '', Connected: true, Blocked: false, NewlySeen: false,
});

function box(opts: { counters: boolean; rows?: unknown[] }) {
  request.mockImplementation(async (method: string, path: string) => {
    if (method === 'GET' && path === '/api/devices') {
      return { status: 200, body: JSON.stringify([device(PC, 'PC-Bureau'), device(PHONE, 'Phone-Salon'), device(TV, 'TV-Salon')]) };
    }
    if (method === 'POST' && path === '/api/usage/sample') {
      return opts.counters
        ? { status: 200, body: '{"devices":3,"bytes":0,"baseline":false}' }
        : { status: 501, body: '{"error":"not implemented: adapter zte_f660 cannot measure traffic"}' };
    }
    if (method === 'GET' && path === '/api/usage') {
      const rows = opts.rows
        ? opts.rows
        : opts.counters
        ? [
            { mac: PHONE.toLowerCase(), period: '2026-11', bytes: 2_500_000_000, sent: 500_000_000, received: 2_000_000_000 },
            { mac: PC.toLowerCase(), period: '2026-11', bytes: 12_000_000, sent: 2_000_000, received: 10_000_000 },
          ]
        : [];
      return { status: 200, body: JSON.stringify(rows) };
    }
    return { status: 404, body: '{"error":"not found"}' };
  });
}

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) out.push(...(typeof c === 'string' ? [c] : texts(c)));
  return out;
}
const iconAsText = ({ name }: { name: string }) => <Text>{`icon:${name}`}</Text>;

let root: Root | null = null;
let qc: QueryClient | null = null;

function Sampler() {
  useUsageSampling();
  return null;
}

async function settle(until: () => boolean = () => false) {
  for (let i = 0; i < 50 && !until(); i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 10))));
}

async function render() {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={qc!}>
        <PaperProvider settings={{ icon: iconAsText }}>
          <Sampler />
          <UsageTab />
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  return root;
}

const byId = (r: Root, id: string) => r.container.queryAll((n) => n.props.testID === id)[0];
const rowIds = (r: Root) =>
  r.container.queryAll((n) => typeof n.props.testID === 'string' && n.props.testID.startsWith('usage-row-')).map((n) => n.props.testID as string);
const uniq = (a: string[]) => a.filter((v, i) => a.indexOf(v) === i);
const text = (r: Root) => texts(r.container).join('\n');

// The sampler reaches the box at most every 10 s: each test starts a minute
// after the previous one.
let clock = Date.now();
let nowSpy: jest.SpyInstance;
beforeEach(() => {
  request.mockReset();
  mockPush.mockReset();
  clock += 60_000;
  nowSpy = jest.spyOn(Date, 'now').mockImplementation(() => clock);
  // Signed in to a box: the tabs sample only then.
  useSession.setState({ session: { mode: 'router', routerUrl: 'https://192.168.1.1', pin: '' } });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
  nowSpy.mockRestore();
});

test('lists the month most first, with sent / received, and says the real total is higher', async () => {
  box({ counters: true });
  const r = await render();
  await settle(() => text(r).includes('2,5 Go'));
  expect(uniq(rowIds(r))).toEqual([`usage-row-${PHONE}`, `usage-row-${PC}`, `usage-row-${TV}`]);
  expect(text(r)).toContain('↑ 500 Mo envoyés · ↓ 2 Go reçus');
  expect(text(r)).toContain('12 Mo');
  expect(text(r)).toContain('Ce mois-ci : 2,5 Go pour toute la maison');
  expect(byId(r, 'usage-estimate')).toBeDefined();
  expect(text(r)).toContain(fr['usage.estimate']);
  expect(fr['usage.estimate']).toMatch(/quand Kergui tourne, sur ce téléphone : le vrai total est plus haut/);
  // The app's timer sampled the box, and the month was read after it.
  const calls = request.mock.calls.map(([m, p]) => `${m} ${p}`);
  const sampled = calls.indexOf('POST /api/usage/sample');
  expect(sampled).toBeGreaterThanOrEqual(0);
  expect(calls.indexOf('GET /api/usage', sampled)).toBeGreaterThan(sampled);
});

test('the search filters by name like the device list', async () => {
  box({ counters: true });
  const r = await render();
  await settle(() => text(r).includes('2,5 Go'));
  await act(async () => byId(r, 'usage-search').props.onChangeText('bureau'));
  expect(uniq(rowIds(r))).toEqual([`usage-row-${PC}`]);
  await act(async () => byId(r, 'usage-search').props.onChangeText('cuisine'));
  expect(rowIds(r)).toEqual([]);
  expect(text(r)).toContain(fr['usage.noMatch']);
});

test('a box without counters still lists its devices, and says it cannot measure', async () => {
  box({ counters: false });
  const r = await render();
  await settle(() => !!byId(r, 'usage-unsupported'));
  expect(text(r)).toContain(fr['usage.unsupported']);
  expect(uniq(rowIds(r)).length).toBe(3);
  expect(byId(r, 'usage-estimate')).toBeDefined();
});

// #133: a device the box no longer lists (blocked, away) keeps a name in
// Conso, as everywhere else (#121): the household's, else the one the
// blocked list knows, else « Appareil sans nom ». Never its MAC: the MAC is
// in its sheet, one touch away, where it can be blocked.
const SALON = 'ac:bb:cc:00:00:11';
const TABLET = 'ac:bb:cc:00:00:55';
const STRANGER = '02:00:00:00:00:99';

function awayBox() {
  request.mockImplementation(async (method: string, path: string) => {
    if (method === 'GET' && path === '/api/devices') {
      return { status: 200, body: JSON.stringify([device(PC, 'PC-Bureau')]) };
    }
    if (method === 'POST' && path === '/api/usage/sample') return { status: 200, body: '{"devices":1,"bytes":0,"baseline":false}' };
    if (method === 'GET' && path === '/api/usage') {
      const row = (mac: string, bytes: number) => ({ mac, period: '2026-11', bytes, sent: bytes / 10, received: (bytes * 9) / 10 });
      return { status: 200, body: JSON.stringify([row(SALON, 3_000_000_000), row(TABLET, 2_000_000_000), row(STRANGER, 1_000_000_000), row(PC.toLowerCase(), 10_000_000)]) };
    }
    if (method === 'GET' && path === '/api/blocked') {
      const held = (mac: string, name: string) => ({ mac, name, last_seen: '', present: false, firewall: true, wifi: false, by_kergui: true });
      return { status: 200, body: JSON.stringify({ devices: [held(SALON, 'Phone-Salon'), held(STRANGER, '')] }) };
    }
    if (method === 'GET' && path === '/api/labels') {
      return { status: 200, body: JSON.stringify({ labels: [{ mac: TABLET, name: 'Tablette Awa', at: '2026-11-01T10:00:00Z' }] }) };
    }
    return { status: 404, body: '{"error":"not found"}' };
  });
}

const rowName = (r: Root, mac: string) => texts(byId(r, `usage-name-${mac}`)).join('');

test('a blocked device the box no longer lists keeps its name, never its MAC as a title (#133)', async () => {
  awayBox();
  const r = await render();
  await settle(() => rowName(r, SALON) === 'Phone-Salon' && rowName(r, TABLET) === 'Tablette Awa');
  // The blocked list's name, and the household's.
  expect(rowName(r, SALON)).toBe('Phone-Salon');
  expect(rowName(r, TABLET)).toBe('Tablette Awa');
  // Nothing tells: « Appareil sans nom », no MAC in the list.
  expect(rowName(r, STRANGER)).toBe(fr['device.unnamed']);
  expect(texts(byId(r, `usage-row-${STRANGER}`)).join('')).not.toContain(STRANGER);
  // It opens its sheet all the same.
  await act(async () => byId(r, `usage-row-${STRANGER}`).props.onClick());
  expect(mockPush).toHaveBeenCalledWith({ pathname: '/device/[mac]', params: { mac: STRANGER } });
  for (const mac of [SALON, TABLET, STRANGER, PC]) {
    expect(rowName(r, mac)).not.toMatch(/^([0-9a-f]{2}:){5}[0-9a-f]{2}$/i);
  }
  // What the screen reader says follows the same title.
  expect(byId(r, `usage-row-${SALON}`).props.accessibilityLabel).toMatch(/^Phone-Salon, 3 Go/);
  expect(byId(r, `usage-row-${STRANGER}`).props.accessibilityLabel).toMatch(new RegExp(`^${fr['device.unnamed']}, 1 Go`));
  expect(byId(r, `usage-row-${SALON}`).props.accessibilityLabel).not.toContain(SALON);
  // The search finds it by that name.
  await act(async () => byId(r, 'usage-search').props.onChangeText('salon'));
  expect(uniq(rowIds(r))).toEqual([`usage-row-${SALON}`]);
});

// #149: a figure partly brought by an older backup (before the direction was
// kept) says what ↑ / ↓ cover, and since when; one counted with the relay
// says so in the line under the total.
test('↑ / ↓ that cover only part of a figure say « dont … depuis le »; the relay counted too', async () => {
  box({
    counters: true,
    rows: [
      { mac: PHONE.toLowerCase(), period: '2026-11', bytes: 259_000_000_000, sent: 2_000_000_000, received: 9_400_000_000, split_since: '2026-11-22', others: true },
      { mac: PC.toLowerCase(), period: '2026-11', bytes: 12_000_000, sent: 2_000_000, received: 10_000_000 },
      { mac: TV.toLowerCase(), period: '2026-11', bytes: 87_000_000_000, sent: 0, received: 0 },
    ],
  });
  const r = await render();
  await settle(() => text(r).includes('259 Go'));
  expect(texts(byId(r, `usage-split-${PHONE}`)).join('')).toBe('dont ↑ 2 Go · ↓ 9,4 Go depuis le 22/11');
  // A figure split all the way keeps the plain line.
  expect(texts(byId(r, `usage-split-${PC}`)).join('')).toBe('↑ 2 Mo envoyés · ↓ 10 Mo reçus');
  // No direction known: no line rather than « ↑ 0 o ».
  expect(byId(r, `usage-split-${TV}`)).toBeUndefined();
  expect(text(r)).not.toContain('0 o envoyés');
  expect(texts(byId(r, 'usage-estimate')).join('')).toBe(fr['usage.estimateBoth']);
  expect(fr['usage.estimateBoth']).toBe('Compté quand Kergui tourne, sur ce téléphone et le relais : le vrai total est plus haut.');
});
