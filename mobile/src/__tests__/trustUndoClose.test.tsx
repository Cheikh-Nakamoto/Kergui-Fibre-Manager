/* eslint-disable import/first -- the mocks must come before the modules they replace */
// The « Annuler » bar (#172): a cross closes it, it closes by itself after
// 10 s, and the floating button never covers « Annuler ».
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { act } from 'react';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root } from 'test-renderer';

jest.mock('../core/client', () => ({ api: {}, core: {} }));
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
jest.mock('../features/queries', () => ({
  ...jest.requireActual('../features/queries'),
  useHouseInternet: () => ({ available: true }),
}));

import { useTrustState } from '../features/wifiLock';
import { HouseInternetFab } from '../ui/HouseInternet';
import { TRUST_UNDO_MS, TrustUndo } from '../ui/TrustUndo';

let root: Root | null = null;
const all = (id: string) => root!.container.queryAll((n) => n.props.testID === id);
const change = {
  mac: 'aa:bb:cc:dd:ee:01',
  name: 'iPhone',
  to: 'blocked' as const,
  cutWiFi: false,
  from: { trust: 'authorised' as const, cut: false, legacyCut: false },
  reserved: false,
  n: 1,
};
const show = () => act(async () => useTrustState.setState({ last: change as never }));
const tick = (ms: number) => act(async () => void jest.advanceTimersByTime(ms));

beforeEach(async () => {
  jest.useFakeTimers();
  useTrustState.setState({ pending: {}, last: null });
  root = createRoot();
  await act(async () => {
    root!.render(
      <QueryClientProvider client={new QueryClient()}>
        <PaperProvider settings={{ icon: () => null }}>
          <HouseInternetFab />
          <TrustUndo />
        </PaperProvider>
      </QueryClientProvider>,
    );
  });
});
afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
  jest.useRealTimers();
});

describe('TrustUndo (#172)', () => {
  it('draws a cross, labelled, that closes the bar', async () => {
    await show();
    expect(all('trust-undo-bar').length).toBeGreaterThan(0);
    const cross = all('trust-undo-bar-icon').find((n) => typeof n.props.onPress === 'function' || typeof n.props.onClick === 'function');
    expect(cross).toBeTruthy();
    expect(cross!.props.accessibilityLabel).toBe('Fermer ce message');
    await act(async () => void (cross!.props.onClick ?? cross!.props.onPress)({ nativeEvent: {}, persist: () => undefined }));
    expect(useTrustState.getState().last).toBeNull();
  });

  it('closes by itself after 10 s, not before', async () => {
    await show();
    await tick(TRUST_UNDO_MS - 1000);
    expect(useTrustState.getState().last).not.toBeNull();
    await tick(1500);
    await tick(500);
    expect(useTrustState.getState().last).toBeNull();
  });

  it('the floating button steps aside while « Annuler » shows, then returns', async () => {
    expect(all('house-internet-fab').length).toBeGreaterThan(0);
    await show();
    expect(all('trust-undo').length).toBeGreaterThan(0);
    expect(all('house-internet-fab').length).toBe(0);
    await act(async () => useTrustState.getState().dismiss());
    expect(all('house-internet-fab').length).toBeGreaterThan(0);
  });
});
