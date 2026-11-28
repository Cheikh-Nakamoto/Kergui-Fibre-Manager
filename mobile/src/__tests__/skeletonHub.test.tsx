/* eslint-disable import/first -- the mocks must come before the modules they replace */
// Loading (#135), the screens read from the hub: Foyer, WhatsApp, Compte.
// The skeleton on a first load, read « Chargement… »; gone once the data is
// there; never over data a refresh is reading again.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act, type ReactNode } from 'react';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn(), canGoBack: () => false },
  Stack: { Screen: () => null },
  useFocusEffect: () => undefined,
}));
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async () => null,
  setItemAsync: async () => undefined,
  deleteItemAsync: async () => undefined,
}));
jest.mock('../core/client', () => ({ api: { inspect: jest.fn() }, core: {} }));
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test', publicKeys: [] } }));
const mockMembers = jest.fn();
jest.mock('../licensing/household', () => ({
  ...jest.requireActual('../licensing/household'),
  household: { members: () => mockMembers() },
}));
jest.mock('../features/delegations', () => ({
  ...jest.requireActual('../features/delegations'),
  loadDelegations: async () => ({ owner: true, ownerOnly: false, hasRelay: false, delegations: [], member: null }),
  delegations: { publishKey: async () => false, code: async () => '', grant: jest.fn(), revoke: jest.fn(), setOwnerOnly: jest.fn() },
}));
const mockChannels = jest.fn();
jest.mock('../features/whatsapp', () => ({
  ...jest.requireActual('../features/whatsapp'),
  loadAlertChannels: () => mockChannels(),
}));
jest.mock('../licensing/hub', () => ({
  hub: { ...jest.requireActual('../licensing/hub').hub, subscriptions: async () => [], transfer: jest.fn() },
}));
jest.mock('../licensing/deleteAccount', () => ({ DELETE_WORD: 'SUPPRIMER', deleteAccount: jest.fn() }));

import AccountScreen from '../app/account';
import HouseholdScreen from '../app/household';
import WhatsAppScreen from '../app/whatsapp';
import { useAccount } from '../licensing/account';
import { useEntitlement } from '../licensing/entitlement';
import { useSession } from '../session/store';

const LOADING = 'Chargement…';
const OWNER = { membershipId: 'M0', userId: 'U0', role: 'owner' as const, phone: '+221771234567', joinedAt: '2026-11-01T10:00:00Z' };
const LISTING = { household: { id: 'T1', name: 'Foyer +221••••67' }, you: OWNER, members: [OWNER], invites: [] };
const CHANNELS = { provider: { name: 'whatsmeow', notice: '' }, linked: false, linkedCount: 0, canLink: true, hubKey: { state: 'off', keyId: 'k-hub' } };

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) out.push(...(typeof c === 'string' ? [c] : texts(c)));
  return out;
}

let root: Root | null = null;
let qc: QueryClient | null = null;
const settle = async (until: () => boolean = () => false) => {
  for (let i = 0; i < 30 && !until(); i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 5))));
};
const all = (id: string) => root!.container.queryAll((n) => n.props.testID === id);
const text = () => texts(root!.container).join('\n');

async function render(screen: ReactNode) {
  qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 } } });
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={qc!}>
        <PaperProvider settings={{ icon: () => null }}>{screen}</PaperProvider>
      </QueryClientProvider>,
    );
  });
}

/** Answers held until let through. */
function held<T>(mock: jest.Mock, value: T) {
  let open: () => void = () => undefined;
  let gate = new Promise<void>((ok) => (open = ok));
  mock.mockReset().mockImplementation(async () => {
    await gate;
    return value;
  });
  return {
    open: () => open(),
    hold: () => {
      gate = new Promise<void>((ok) => (open = ok));
    },
  };
}

const readBy = (n: TestInstance) => n.props.accessibilityRole === 'progressbar' && n.props.accessibilityLabel === LOADING;

beforeEach(() => {
  useSession.setState({ session: { mode: 'router', routerUrl: 'http://192.168.1.1', pin: '' } });
  useAccount.setState({ ready: true, account: { accountId: 'acc_1', phone: '+221771234567', sessionToken: 'kgs_1', expiresAt: 'x' } });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  qc?.clear();
  root = qc = null;
});

const screens: [string, () => ReactNode, jest.Mock, unknown, string][] = [
  ['household', () => <HouseholdScreen />, mockMembers, LISTING, 'Foyer +221••••67'],
  ['whatsapp', () => <WhatsAppScreen />, mockChannels, CHANNELS, 'Votre numéro ne reçoit pas encore les alertes'],
];

describe.each(screens)('%s', (name, screen, mock, value, loaded) => {
  const id = `skeleton-${name}`;

  test('first load: the skeleton, read « Chargement… »; then the data, no skeleton', async () => {
    const box = held(mock, value);
    await render(screen());
    await settle(() => all(id).length > 0);
    expect(all(id).some(readBy)).toBe(true);
    expect(text()).not.toContain(loaded);
    box.open();
    await settle(() => text().includes(loaded));
    expect(text()).toContain(loaded);
    expect(all(id)).toHaveLength(0);
  });

  test('a refresh over data keeps the data, no skeleton', async () => {
    const box = held(mock, value);
    box.open();
    await render(screen());
    await settle(() => text().includes(loaded));
    box.hold();
    await act(async () => void qc!.refetchQueries());
    await settle(() => all(id).length > 0);
    expect(all(id)).toHaveLength(0);
    expect(text()).toContain(loaded);
    box.open();
  });
});

describe('account', () => {
  const NOW = Date.now();
  const base = { boxId: 'ZTEG00000001', token: null, claims: null, lifetime: false, error: null, refresh: jest.fn(async () => undefined) };

  test('the first reading of the pass: the skeleton, read « Chargement… », in place of the tier', async () => {
    useEntitlement.setState({ ...base, refreshing: true, lastRefresh: 0 });
    await render(<AccountScreen />);
    await settle();
    expect(all('skeleton-account').some(readBy)).toBe(true);
    expect(text()).not.toContain('Niveau sur cette box');
    await act(async () => useEntitlement.setState({ refreshing: false, lastRefresh: NOW }));
    await settle();
    expect(all('skeleton-account')).toHaveLength(0);
    expect(text()).toContain('Gratuit');
  });

  test('a refresh over a pass already read: no skeleton', async () => {
    useEntitlement.setState({ ...base, refreshing: true, lastRefresh: NOW });
    await render(<AccountScreen />);
    await settle();
    expect(all('skeleton-account')).toHaveLength(0);
    expect(text()).toContain('Gratuit');
  });
});
