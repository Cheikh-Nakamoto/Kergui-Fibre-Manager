/* eslint-disable import/first -- the mocks must come before the modules they replace */
// The state of the house in the top bar (#147): one rounded pill per tab —
// « À la maison », « Relais actif · il y a 1 min », « Relais en pause »,
// « Hors ligne · lu il y a 5 min » — whose words follow the time of the read
// (the relay's asOf), never its colour alone; read aloud, 48 dp to touch;
// touched, a panel with the time of the read, the relay used, what is set
// only at home, and « Réessayer » for a read that failed while the data
// stays on screen. Fake clock.
import { act } from 'react';
import { Text } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

const mockPush = jest.fn();
jest.mock('expo-router', () => ({
  router: { push: (...a: unknown[]) => mockPush(...a), replace: jest.fn(), back: jest.fn() },
  Stack: { Screen: () => null },
}));
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async () => null,
  setItemAsync: async () => undefined,
  deleteItemAsync: async () => undefined,
}));

import { HubError } from '../licensing/api';
import { sourceFor, statusOf, useStatus, type StatusSource } from '../features/status';
import { fr } from '../i18n/fr';
import { useSession } from '../session/store';
import { StatusPill, TabStatus } from '../ui/StatusPill';
import { TARGET } from '../ui/targets';

const NOW = Date.parse('2026-11-29T10:00:00.000Z');
const ago = (s: number) => new Date(NOW - s * 1000).toISOString();

describe('the words follow the time of the read', () => {
  const relay = (readAt: string | null, state: 'active' | 'paused' | 'standby' | 'offline' | 'none' = 'active'): StatusSource => ({
    where: 'relay',
    readAt,
    relay: { state, name: 'PC du salon' },
  });

  test('through an active relay: « Relais actif » and how long ago it read the box', () => {
    expect(statusOf(relay(ago(20)), NOW).label).toBe('Relais actif · à l’instant');
    expect(statusOf(relay(ago(60)), NOW).label).toBe('Relais actif · il y a 1 min');
    expect(statusOf(relay(ago(150)), NOW).label).toBe('Relais actif · il y a 2 min');
    expect(statusOf(relay(ago(60)), NOW)).toMatchObject({ key: 'relay-active', role: 'connected', stale: false });
  });

  test('a read older than three minutes is worth a look: another icon, not only another colour', () => {
    const fresh = statusOf(relay(ago(60)), NOW);
    const old = statusOf(relay(ago(25 * 60)), NOW);
    expect(old.label).toBe('Relais actif · il y a 25 min');
    expect(old).toMatchObject({ role: 'attention', stale: true });
    expect(old.icon).not.toBe(fresh.icon);
  });

  test('the relay’s other states, each in words, with the time of the last read', () => {
    expect(statusOf(relay(ago(180), 'paused'), NOW).label).toBe('Relais en pause · lu il y a 3 min');
    expect(statusOf(relay(ago(60), 'standby'), NOW).label).toBe('Relais en attente · lu il y a 1 min');
    expect(statusOf(relay(ago(600), 'offline'), NOW).label).toBe('Relais hors ligne · lu il y a 10 min');
    expect(statusOf(relay(null, 'none'), NOW).label).toBe('Relais pas encore vu');
    for (const s of ['paused', 'standby', 'offline', 'none'] as const) expect(statusOf(relay(ago(60), s), NOW).role).toBe('attention');
  });

  test('the relay’s state not known yet (the Wi-Fi tab before Appareils): « Via le relais »', () => {
    expect(statusOf({ where: 'relay', readAt: ago(60) }, NOW).label).toBe('Via le relais · il y a 1 min');
  });

  test('at home: « À la maison »; a list kept through a switch says its time', () => {
    expect(statusOf({ where: 'home', readAt: NOW - 5000 }, NOW).label).toBe('À la maison');
    expect(statusOf({ where: 'home', readAt: NOW - 120_000, held: true }, NOW).label).toBe('À la maison · lu il y a 2 min');
  });

  test('a read that failed while the data stays: « Hors ligne », the time of what is shown', () => {
    const err = new HubError(0, 'NETWORK', 'Network request failed');
    expect(statusOf({ where: 'relay', readAt: ago(300), relay: { state: 'active' }, error: err }, NOW).label).toBe('Hors ligne · lu il y a 5 min');
    expect(statusOf({ where: 'home', readAt: NOW - 300_000, error: err }, NOW)).toMatchObject({ key: 'offline', role: 'attention' });
    expect(statusOf({ where: 'home', readAt: null, error: err }, NOW).label).toBe('Hors ligne');
  });

  test('the demo’s relay says it is the demo', () => {
    expect(statusOf({ where: 'demoRelay', readAt: NOW - 60_000, relay: { state: 'active', name: 'PC du salon (démo)' } }, NOW).label).toBe(
      'Relais de démo · il y a 1 min',
    );
  });

  test('Réglages shows the house as Appareils read it; a tab without the relay’s state borrows Appareils’', () => {
    const devices: StatusSource = { where: 'relay', readAt: ago(60), relay: { state: 'paused' } };
    const wifi: StatusSource = { where: 'relay', readAt: ago(120) };
    expect(sourceFor({ devices }, 'settings')).toBe(devices);
    expect(sourceFor({ devices, wifi }, 'wifi')).toEqual({ ...wifi, relay: { state: 'paused' } });
    expect(sourceFor({}, 'usage')).toBeNull();
  });
});

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) out.push(...(typeof c === 'string' ? [c] : texts(c)));
  return out;
}

let root: Root | null = null;
const all = (id: string) => root!.container.queryAll((n) => n.props.testID === id);
const byId = (id: string) => all(id)[0];
const text = () => texts(root!.container).join('\n');
const press = async (id: string) => {
  const node = all(id).find((n) => typeof n.props.onClick === 'function');
  if (!node) throw new Error(`no ${id}`);
  await act(async () => void node.props.onClick({ nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined }));
  await act(async () => void jest.advanceTimersByTime(500));
};
/** The pill's touch target: the node that carries its words for the screen reader. */
const pill = () => all('status-pill').find((n) => n.props.accessibilityLabel !== undefined)!;

async function render(ui: React.ReactElement) {
  root = createRoot();
  await act(async () => {
    root!.render(<PaperProvider settings={{ icon: ({ name }: { name: string }) => <Text>{`icon:${name}`}</Text> }}>{ui}</PaperProvider>);
  });
  return root;
}

beforeEach(() => {
  jest.useFakeTimers({ now: NOW });
  mockPush.mockReset();
  useSession.setState({ session: { mode: 'router', routerUrl: 'https://192.168.1.1', pin: '' } });
  useStatus.setState({ byTab: {} });
});
afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
  jest.useRealTimers();
});

describe('the pill', () => {
  test('its words change with the clock: « à l’instant », then « il y a 1 min »', async () => {
    await render(<StatusPill source={{ where: 'relay', readAt: ago(30), relay: { state: 'active' } }} />);
    expect(text()).toContain('Relais actif · à l’instant');
    await act(async () => void jest.advanceTimersByTime(45_000));
    expect(text()).toContain('Relais actif · il y a 1 min');
    expect(text()).not.toContain('à l’instant');
  });

  test('read aloud with its words, a button 48 dp high, an icon beside the words', async () => {
    await render(<StatusPill source={{ where: 'relay', readAt: ago(60), relay: { state: 'paused' } }} />);
    const p = pill();
    expect(p.props.accessibilityRole).toBe('button');
    expect(p.props.accessibilityLabel).toBe('Relais en pause · lu il y a 1 min');
    expect(p.props.accessibilityHint).toBe(fr['pill.hint']);
    const style = [p.props.style].flat(Infinity).reduce((a: object, b: object) => ({ ...a, ...b }), {});
    expect((style as { minHeight: number }).minHeight).toBeGreaterThanOrEqual(TARGET);
    expect(text()).toContain('icon:pause-circle-outline');
    expect(byId('status-pill-relay-paused')).toBeDefined();
  });

  test('touched through the relay: the time of the read, the relay used, what is set only at home', async () => {
    await render(<StatusPill source={{ where: 'relay', readAt: ago(60), relay: { state: 'active', name: 'PC du salon' } }} />);
    expect(byId('status-panel')).toBeUndefined();
    await press('status-pill');
    expect(byId('status-panel')).toBeDefined();
    expect(text()).toMatch(/Lu à \d\d:\d\d, il y a 1 min\./);
    expect(text()).toContain('Relais utilisé : PC du salon.');
    expect(byId('status-panel-home-only')).toBeDefined();
    expect(text()).toContain(fr['pill.homeOnly.unblockAll']);
    expect(text()).toContain(fr['pill.homeOnly.password']);
    await press('status-panel-close');
    expect(byId('status-panel')).toBeUndefined();
  });

  test('an offline relay: its sentence, with since when', async () => {
    await render(
      <StatusPill
        source={{ where: 'relay', readAt: ago(25 * 60), relay: { state: 'offline', lastSeenAt: ago(25 * 60), ageSeconds: 25 * 60 } }}
      />,
    );
    await press('status-pill');
    expect(text()).toMatch(/Relais hors ligne depuis \d\d:\d\d \(il y a 25 min\)/);
    expect(text()).toContain('Liste peut-être dépassée : le relais l’a lue il y a 25 min.');
  });

  test('a read that failed: the error in the panel, « Réessayer » runs the tab’s refresh', async () => {
    const retry = jest.fn();
    const error = new HubError(0, 'NETWORK', 'Network request failed');
    await render(<StatusPill source={{ where: 'relay', readAt: ago(300), relay: { state: 'active' }, error, retry }} />);
    expect(text()).toContain('Hors ligne · lu il y a 5 min');
    await press('status-pill');
    expect(text()).toContain(fr['remote.error.hub']);
    await press('status-panel-retry');
    expect(retry).toHaveBeenCalledTimes(1);
  });

  test('an error the app has no words for: « Signaler un problème » in the panel', async () => {
    await render(<StatusPill source={{ where: 'home', readAt: NOW - 60_000, error: new Error('EOF'), retry: () => undefined }} />);
    await press('status-pill');
    expect(text()).toContain(fr['error.generic']);
    await press('report-problem');
    expect(mockPush).toHaveBeenCalledWith('/report');
  });

  test('at home: no list of what is set at home, the box itself is read', async () => {
    await render(<StatusPill source={{ where: 'home', readAt: NOW - 5000 }} />);
    expect(text()).toContain('À la maison');
    await press('status-pill');
    expect(text()).toContain(fr['pill.homeDetail']);
    expect(byId('status-panel-home-only')).toBeUndefined();
    expect(byId('status-panel-retry')).toBeUndefined();
  });

  test('the header draws the pill of the tab its screen told, one at a time', async () => {
    useStatus.getState().set('devices', { where: 'relay', readAt: ago(60), relay: { state: 'active' } });
    useStatus.getState().set('wifi', { where: 'relay', readAt: ago(120) });
    await render(<TabStatus tab="wifi" />);
    expect(all('status-pill').filter((n) => n.props.accessibilityLabel !== undefined)).toHaveLength(1);
    expect(text()).toContain('Relais actif · il y a 2 min');
    await act(async () => useStatus.getState().set('wifi', null));
    expect(byId('status-pill')).toBeUndefined();
  });
});
