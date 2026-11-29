/* eslint-disable import/first -- the mocks must come before the modules they replace */
// « Retirer ce relais » (#138): in « Relais à la maison » the owner removes a
// relay after a titled confirmation with the red button; the core signs it
// out of the bundle and the hub cuts it (licensing/relays.ts, relays.test.ts).
// Foyer only lists the names; a member removes nothing. The demo relay is
// removed in memory.
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn(), canGoBack: () => false },
  Stack: { Screen: () => null },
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
const mockView = jest.fn();
jest.mock('../features/delegations', () => ({
  ...jest.requireActual('../features/delegations'),
  loadDelegations: () => mockView(),
  renameRelay: jest.fn(),
  delegations: { publishKey: async () => false, code: async () => '', grant: jest.fn(), revoke: jest.fn(), setOwnerOnly: jest.fn() },
}));
const mockRemove = jest.fn();
jest.mock('../licensing/relays', () => ({
  ...jest.requireActual('../licensing/relays'),
  relays: { remove: (id: string) => mockRemove(id) },
}));
const mockConfirm = jest.fn();
jest.mock('../ui/confirm', () => ({ confirm: (q: unknown) => mockConfirm(q) }));

import HouseholdScreen from '../app/household';
import RelayScreen from '../app/relay';
import { useDemoRemote } from '../features/demoRemote';
import { useAccount } from '../licensing/account';
import { useSession } from '../session/store';

const OWNER = { membershipId: 'M0', userId: 'U0', role: 'owner' as const, phone: '+221771234567', joinedAt: '2026-11-01T10:00:00Z' };
const AWA = { membershipId: 'M1', userId: 'U1', role: 'viewer' as const, phone: '+221772222222', joinedAt: '2026-11-10T10:00:00Z' };
const RELAYS = [
  { agentId: 'A1', kind: 'pc', label: 'PC du salon' },
  { agentId: 'A2', kind: 'dedicated', label: 'Téléphone de Awa' },
];
const view = (owner: boolean, relays = RELAYS) => ({ owner, ownerOnly: false, hasRelay: relays.length > 0, relays, delegations: [], member: null });

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) out.push(...(typeof c === 'string' ? [c] : texts(c)));
  return out;
}

let root: Root | null = null;
async function settle() {
  for (let i = 0; i < 10; i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 5))));
}
const all = (id: string) => root!.container.queryAll((n) => n.props.testID === id);
const text = () => texts(root!.container).join('\n');
const press = async (id: string) => {
  const node = all(id).find((n) => typeof n.props.onClick === 'function' || typeof n.props.onPress === 'function');
  if (!node) throw new Error(`no ${id}`);
  const ev = { nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined };
  await act(async () => void (node.props.onClick ?? node.props.onPress)(ev));
  await settle();
};

async function render(Screen: () => React.ReactNode) {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false, gcTime: 0 }, mutations: { retry: false } } });
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={qc}>
        <PaperProvider settings={{ icon: () => null }}>
          <Screen />
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
  await settle();
}

beforeEach(() => {
  mockMembers.mockReset().mockResolvedValue({ household: { id: 'T1', name: 'Foyer' }, you: OWNER, members: [OWNER, AWA], invites: [] });
  mockView.mockReset().mockResolvedValue(view(true));
  mockRemove.mockReset().mockResolvedValue(undefined);
  mockConfirm.mockReset().mockResolvedValue(true);
  useSession.setState({ session: { mode: 'router', routerUrl: 'http://192.168.1.1', pin: '' } });
  useAccount.setState({ ready: true, account: { accountId: 'acc_1', phone: '+221771234567', sessionToken: 'kgs_1', expiresAt: 'x' } });
  useDemoRemote.setState({ relay: null, kind: 'pc' });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
});

test('the owner removes a relay after a titled confirmation with the red button', async () => {
  await render(RelayScreen);
  expect(all('relay-remove-A1').length).toBeGreaterThan(0);
  expect(all('relay-remove-A2').length).toBeGreaterThan(0);
  expect(text()).toContain('Retirer ce relais');

  // « Annuler »: nothing removed.
  mockConfirm.mockResolvedValueOnce(false);
  await press('relay-remove-A1');
  expect(mockConfirm).toHaveBeenLastCalledWith({
    title: 'Retirer « PC du salon » ?',
    message: 'Il ne pourra plus rien faire sur la box. Pour le remettre, il faudra l’associer à nouveau.',
    confirmLabel: 'Oui, retirer',
    destructive: true,
    icon: 'link-off',
  });
  expect(mockRemove).not.toHaveBeenCalled();

  // « Oui, retirer »: removed, and no longer listed.
  mockView.mockResolvedValue(view(true, [RELAYS[1]]));
  await press('relay-remove-A1');
  expect(mockRemove).toHaveBeenCalledWith('A1');
  expect(all('relay-removed').length).toBeGreaterThan(0);
  expect(text()).toContain('« PC du salon » ne fait plus partie de la maison.');
  expect(all('relay-row-A1')).toHaveLength(0);
  expect(text()).toContain('Relais (1)');
});

test('a failed removal says so, with the shared error words', async () => {
  mockRemove.mockRejectedValue(new Error('boom'));
  await render(RelayScreen);
  await press('relay-remove-A1');
  expect(all('relay-remove-error').length).toBeGreaterThan(0);
});

test('Foyer lists the relays but removes none; a member removes none either', async () => {
  await render(HouseholdScreen);
  expect(text()).toContain('PC du salon');
  expect(all('relay-remove-A1')).toHaveLength(0);
  await act(async () => root?.unmount());

  mockMembers.mockResolvedValue({ household: { id: 'T1', name: 'Foyer' }, you: AWA, members: [OWNER, AWA], invites: [] });
  mockView.mockResolvedValue(view(false));
  await render(RelayScreen);
  expect(all('relay-remove-A1')).toHaveLength(0);
});

test('demo: the demo relay is removed in memory, nothing is sent', async () => {
  useSession.setState({ session: { mode: 'demo' } });
  useDemoRemote.getState().paired('PC du salon (démo)', 'pc');
  await render(RelayScreen);
  await press('relay-remove-demo');
  expect(mockConfirm).toHaveBeenCalledWith(expect.objectContaining({ title: 'Retirer « PC du salon (démo) » ?', destructive: true }));
  expect(useDemoRemote.getState().relay).toBeNull();
  expect(mockRemove).not.toHaveBeenCalled();
  expect(all('relay-row-demo')).toHaveLength(0);
  expect(text()).toContain('« PC du salon (démo) » ne fait plus partie de la maison.');
});
