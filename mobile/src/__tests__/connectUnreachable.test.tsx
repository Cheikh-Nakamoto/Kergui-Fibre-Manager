/* eslint-disable import/first -- the mocks must come before the modules they replace */
// « Connecter ma box » when no address leads to a box (#179): the most
// common first connection that fails says what to do, by the network the
// phone is on when it fails. On mobile data or with no network: « pas sur le
// Wi-Fi de votre box ». On Wi-Fi: the box does not answer at this address,
// or a device answers that is not a box Kergui knows. On a network the phone
// cannot name (iPhone): the sentence from before. Never « Ça n'a pas
// marché » nor « Signaler un problème », which asks for an account the
// household does not have yet; the report still goes, with its network.
import { act } from 'react';
import { Text } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn(), canGoBack: () => true },
  Stack: { Screen: () => null },
}));
const mockStore = new Map<string, string>();
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async (k: string) => mockStore.get(k) ?? null,
  setItemAsync: async (k: string, v: string) => void mockStore.set(k, v),
  deleteItemAsync: async (k: string) => void mockStore.delete(k),
}));
jest.mock('expo-crypto', () => ({
  randomUUID: () => '0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0',
  getRandomBytes: (n: number) => new Uint8Array(n),
}));
// The app's folder, in memory: name → text.
const mockFiles = new Map<string, string>();
jest.mock('expo-file-system', () => {
  class File {
    name: string;
    constructor(_dir: unknown, name: string) {
      this.name = name;
    }
    get exists() {
      return mockFiles.has(this.name);
    }
    textSync() {
      return mockFiles.get(this.name) ?? '';
    }
    create() {
      mockFiles.set(this.name, '');
    }
    writeSync(text: string) {
      mockFiles.set(this.name, text);
    }
    delete() {
      mockFiles.delete(this.name);
    }
  }
  return { File, Paths: { document: 'document', cache: 'cache' } };
});
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test', publicKeys: [] } }));
const mockApi = { discover: jest.fn(), login: jest.fn(), firstPassword: jest.fn() };
const mockCore = { note: jest.fn(), fingerprint: jest.fn(), configure: jest.fn(), journal: jest.fn() };
jest.mock('../core/client', () => ({
  ApiError: jest.requireActual('../core/client').ApiError,
  get api() {
    return mockApi;
  },
  get core() {
    return mockCore;
  },
}));
jest.mock('../session/store', () => {
  const useSession = (select: (s: object) => unknown) => select({ connected: jest.fn() });
  useSession.getState = () => ({ session: null });
  return { useSession };
});
jest.mock('../session/filterSetup', () => ({ setupMACFilter: jest.fn(() => Promise.resolve()) }));
jest.mock('../licensing/relays', () => ({ relays: { afterBoxLogin: jest.fn(() => Promise.resolve()) } }));
jest.mock('../session/boxOwner', () => ({ boxRole: jest.fn(async () => ({ owner: true })) }));
jest.mock('../lib/localNetwork', () => ({
  askLocalNetwork: async () => true,
  localNetworkState: async () => 'granted',
}));

import KerguiCore from '../../modules/kergui-core';
import Connect from '../app/connect';
import { ApiError } from '../core/client';
import { setReportsEnabled } from '../diagnostics';
import type { ReportBody } from '../diagnostics/reports';
import { errorMessage, isUnknownError } from '../i18n';
import { fr } from '../i18n/fr';
import { BoxNotReached } from '../lib/boxReach';

const OFF_WIFI = 'Vous n’êtes pas sur le Wi-Fi de votre box. Connectez-vous à son Wi-Fi, puis réessayez.';
// Mobile data may also be Android routing around a box Wi-Fi without internet:
// the sentence covers both.
const ON_MOBILE_DATA =
  'Le téléphone passe par les données mobiles, pas par le Wi-Fi de votre box. Connectez-vous à son Wi-Fi, ou coupez les données mobiles si vous y êtes déjà, puis réessayez.';
const NO_ANSWER = 'La box ne répond pas à cette adresse. Vérifiez que ce Wi-Fi est bien celui de votre box.';
const NOT_RECOGNISED =
  'Un appareil répond à cette adresse, mais ce n’est pas une box que Kergui connaît. Vérifiez l’adresse dans « Paramètres avancés ».';
const BEFORE = 'Box injoignable à cette adresse. Vérifiez que vous êtes sur son Wi-Fi.';
const GENERIC = 'Ça n’a pas marché. Réessayez. Si ça continue, signalez-le.';
const REPORT_BUTTON = 'Signaler un problème';
const SENT = 'Rapport envoyé à l’équipe Kergui.';

// The network the phone is on, as the native module says it (environment.ts).
const native = KerguiCore as unknown as { networkKind?: () => string; onUnmeteredNetwork?: () => boolean };
const onNetwork = (kind: string | undefined) => {
  if (kind === undefined) delete native.networkKind;
  else native.networkKind = () => kind;
};

// The hub, through fetch: the reports it received.
const reports: ReportBody[] = [];
const fetchMock = jest.fn(async (url: string, init: RequestInit) => {
  if (!String(url).endsWith('/diagnostics/v1/reports')) throw new Error(`unexpected ${url}`);
  reports.push(JSON.parse(String(init.body)));
  return new Response(JSON.stringify({ id: `r${reports.length}`, group: 'g-reach' }), { status: 202 });
});

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) {
    if (typeof c === 'string') out.push(c);
    else out.push(...texts(c));
  }
  return out;
}

let root: Root | null = null;

async function settle() {
  for (let i = 0; i < 20; i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 5))));
}

const all = (id: string) => root!.container.queryAll((n) => n.props.testID === id);
const text = () => texts(root!.container).join('\n');
const shown = () => texts(all('connect-error')[0] ?? root!.container).join('');
const press = async (id: string) => {
  const node = all(id).find((n) => typeof n.props.onClick === 'function' || typeof n.props.onPress === 'function');
  if (!node) throw new Error(`no ${id} in ${text()}`);
  const ev = { nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined };
  await act(async () => void (node.props.onClick ?? node.props.onPress)(ev));
  await settle();
};
const type = async (id: string, value: string) => {
  const node = all(id).find((n) => typeof n.props.onChangeText === 'function');
  if (!node) throw new Error(`no input ${id}`);
  await act(async () => void node.props.onChangeText(value));
  await settle();
};

async function tryToConnect() {
  root = createRoot();
  await act(async () => {
    root!.render(
      <PaperProvider settings={{ icon: ({ name }: { name: string }) => <Text>{`icon:${name}`}</Text> }}>
        <Connect />
      </PaperProvider>,
    );
  });
  await settle();
  await type('connect-password', 'Etiquette-2026');
  await press('connect-submit');
}

/** Nothing on 443, then http answers nothing either. */
function noBox() {
  mockCore.fingerprint.mockRejectedValue(new Error('dial tcp 192.168.1.1:443: i/o timeout'));
  mockApi.discover.mockRejectedValue(new ApiError(502, 'router unreachable: dial tcp 192.168.1.1:80: i/o timeout'));
}

/** The address answers, but not as a box Kergui knows. */
function notABox() {
  mockCore.fingerprint.mockResolvedValue('ab'.repeat(32));
  mockApi.discover.mockResolvedValue({ Reachable: false });
}

beforeAll(() => {
  global.fetch = fetchMock as unknown as typeof fetch;
});

beforeEach(() => {
  mockStore.clear();
  setReportsEnabled(false);
  setReportsEnabled(true);
  reports.length = 0;
  fetchMock.mockClear();
  for (const m of [...Object.values(mockApi), ...Object.values(mockCore)]) m.mockReset();
  mockCore.configure.mockResolvedValue(undefined);
  mockCore.journal.mockResolvedValue([]);
});

afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
  delete native.networkKind;
  delete native.onUnmeteredNetwork;
});

test('on mobile data: « passe par les données mobiles », no « Signaler », the report sent with its network', async () => {
  onNetwork('cellular');
  noBox();
  await tryToConnect();
  expect(shown()).toBe(ON_MOBILE_DATA);
  expect(text()).not.toContain(GENERIC);
  expect(text()).not.toContain(REPORT_BUTTON);
  // The line of #175 stays.
  expect(text()).toContain(SENT);
  expect(reports).toHaveLength(1);
  expect(reports[0]).toMatchObject({ stage: 'reach', code: 'BOX_UNREACHABLE', message: ON_MOBILE_DATA });
  expect(reports[0].context).toMatchObject({ network: 'cellular' });
});

test('with no network at all: « pas sur le Wi-Fi »', async () => {
  onNetwork('none');
  noBox();
  await tryToConnect();
  expect(shown()).toBe(OFF_WIFI);
  expect(text()).not.toContain(REPORT_BUTTON);
  expect(reports[0].context).toMatchObject({ network: 'none' });
});

test('on Wi-Fi, nothing answers: « La box ne répond pas à cette adresse »', async () => {
  onNetwork('wifi');
  noBox();
  await tryToConnect();
  expect(shown()).toBe(NO_ANSWER);
  expect(text()).not.toContain(REPORT_BUTTON);
  expect(reports[0]).toMatchObject({ code: 'BOX_UNREACHABLE', message: NO_ANSWER });
  expect(reports[0].context).toMatchObject({ network: 'wifi' });
});

test('on Wi-Fi, a device answers that is not a box: « pas une box que Kergui connaît », and where the address is', async () => {
  onNetwork('wifi');
  notABox();
  await tryToConnect();
  expect(shown()).toBe(NOT_RECOGNISED);
  expect(text()).not.toContain(REPORT_BUTTON);
  expect(reports[0]).toMatchObject({ code: 'BOX_NOT_RECOGNISED', message: NOT_RECOGNISED });
  // The fold it sends the household to is the screen's own.
  expect(text()).toContain(fr['connect.advanced']);
  expect(fr['connect.notRecognised']).toContain(`« ${fr['connect.advanced']} »`);
});

test('a network the phone cannot name (iPhone, or a build without it): the sentence from before', async () => {
  onNetwork(undefined);
  noBox();
  await tryToConnect();
  expect(shown()).toBe(BEFORE);
  expect(text()).not.toContain(REPORT_BUTTON);
  expect(reports[0].context).toMatchObject({ network: 'unknown' });
});

test('the network is the one at the failure: carried by the error', () => {
  expect(new BoxNotReached('BOX_UNREACHABLE', 'cellular')).toMatchObject({ name: 'BoxNotReached', code: 'BOX_UNREACHABLE', network: 'cellular' });
  expect(new BoxNotReached('BOX_NOT_RECOGNISED')).toMatchObject({ network: 'unknown' });
});

test.each([
  ['BOX_UNREACHABLE', 'cellular', ON_MOBILE_DATA],
  ['BOX_NOT_RECOGNISED', 'cellular', ON_MOBILE_DATA],
  ['BOX_UNREACHABLE', 'none', OFF_WIFI],
  ['BOX_UNREACHABLE', 'wifi', NO_ANSWER],
  ['BOX_NOT_RECOGNISED', 'wifi', NOT_RECOGNISED],
  ['BOX_UNREACHABLE', 'unknown', BEFORE],
  ['BOX_NOT_RECOGNISED', 'unknown', BEFORE],
  ['BOX_UNREACHABLE', 'ethernet', BEFORE],
  ['BOX_UNREACHABLE', 'other', BEFORE],
] as const)('%s on %s: a sentence of its own, never an unknown error', (code, network, said) => {
  const e = new BoxNotReached(code, network);
  expect(errorMessage(e)).toBe(said);
  expect(isUnknownError(e)).toBe(false);
});
