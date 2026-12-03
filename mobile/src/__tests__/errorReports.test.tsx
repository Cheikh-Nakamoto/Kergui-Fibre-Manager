/* eslint-disable import/first -- the mocks must come before the modules they replace */
// « Connecter ma box » reports each blocking failure by itself (#175), once
// per try, to the hub (simulated here through fetch): the stage and a stable
// code, the build, the end of the journal and what was tried; never the
// password typed. A line under the error says the report went, or that it
// waits for Internet. No hub, the demo or the switch off: nothing at all.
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
jest.mock('expo-constants', () => ({
  __esModule: true,
  default: { expoConfig: { version: '0.3.8', android: { versionCode: 38 }, ios: { buildNumber: '38' }, extra: {} } },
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
// Read at import by the hub client: made here, changed through the import below.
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
const mockConnected = jest.fn();
let mockMode: 'demo' | null = null;
jest.mock('../session/store', () => {
  const useSession = (select: (s: object) => unknown) => select({ connected: mockConnected });
  useSession.getState = () => ({ session: mockMode ? { mode: mockMode } : null });
  return { useSession };
});
jest.mock('../session/filterSetup', () => ({ setupMACFilter: jest.fn(() => Promise.resolve()) }));
jest.mock('../licensing/relays', () => ({ relays: { afterBoxLogin: jest.fn(() => Promise.resolve()) } }));
jest.mock('../session/boxOwner', () => ({ boxRole: jest.fn(async () => ({ owner: true })) }));
const mockAskLocalNetwork = jest.fn();
jest.mock('../lib/localNetwork', () => ({
  askLocalNetwork: () => mockAskLocalNetwork(),
  localNetworkState: async () => 'granted',
}));

import Connect from '../app/connect';
import { ApiError } from '../core/client';
import { flushReports, reportedGroups, reportsEnabled, setReportsEnabled, REPORTS_FILE, type ReportedGroup } from '../diagnostics';
import type { ReportBody } from '../diagnostics/reports';
import { config } from '../licensing/config';
import { rememberBoxPin } from '../session/boxPins';
import { ConfirmHost } from '../ui/ConfirmHost';

const mockConfig = config as { hubUrl: string };
const PASSWORD = 'Etiquette-2026';
const PIN = 'ab'.repeat(32);
const OTHER = 'cd'.repeat(32);
const SENT = 'Rapport envoyé à l’équipe Kergui.';
const WAITING = 'Rapport prêt : il partira dès qu’Internet revient.';

// The hub: what it answers to the reports, and what it received.
let hubDown = false;
const reports: ReportBody[] = [];
const fetchMock = jest.fn(async (url: string, init: RequestInit) => {
  if (!String(url).endsWith('/diagnostics/v1/reports')) throw new Error(`unexpected ${url}`);
  if (hubDown) throw new TypeError('Network request failed');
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
const file = () => mockFiles.get(REPORTS_FILE) ?? '';
const queued = () => (JSON.parse(file() || '{"queue":[]}') as { queue: { body: ReportBody }[] }).queue;

async function render() {
  root = createRoot();
  await act(async () => {
    root!.render(
      <PaperProvider settings={{ icon: ({ name }: { name: string }) => <Text>{`icon:${name}`}</Text> }}>
        <Connect />
        <ConfirmHost />
      </PaperProvider>,
    );
  });
  await settle();
}

async function connect() {
  await type('connect-password', PASSWORD);
  await press('connect-submit');
}

/** Nothing on 443, then http answers nothing either. */
function noBox() {
  mockCore.fingerprint.mockRejectedValue(new Error('dial tcp 192.168.1.1:443: i/o timeout'));
  mockApi.discover.mockRejectedValue(new ApiError(502, 'router unreachable: dial tcp 192.168.1.1:80: i/o timeout'));
}

beforeAll(() => {
  global.fetch = fetchMock as unknown as typeof fetch;
});

beforeEach(() => {
  mockStore.clear();
  // A fresh queue, through the switch itself.
  setReportsEnabled(false);
  setReportsEnabled(true);
  reports.length = 0;
  hubDown = false;
  mockMode = null;
  mockConfig.hubUrl = 'https://hub.test';
  fetchMock.mockClear();
  for (const m of [...Object.values(mockApi), ...Object.values(mockCore), mockConnected]) m.mockReset();
  mockCore.fingerprint.mockResolvedValue(PIN);
  mockCore.configure.mockResolvedValue(undefined);
  // The core's journal, the password in it as a careless line would have it.
  mockCore.journal.mockResolvedValue([
    { seq: 1, time: '2026-12-03T10:00:00Z', level: 'INFO', msg: 'connexion: essai de https://192.168.1.1' },
    { seq: 2, time: '2026-12-03T10:00:03Z', level: 'WARN', msg: `login user/${PASSWORD} on aa:bb:cc:dd:ee:ff` },
  ]);
  mockApi.discover.mockResolvedValue({ Reachable: true, Vendor: 'ZTE', Model: 'F6600P', AdapterID: 'zte_f6600p' });
  mockApi.login.mockResolvedValue({ status: 'ok' });
  mockConnected.mockResolvedValue(undefined);
  mockAskLocalNetwork.mockReset().mockResolvedValue(true);
});

afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
});

test('« box injoignable »: queued, then sent with the stage, the code, the build and the journal, never the password', async () => {
  noBox();
  await render();
  await connect();
  expect(reports).toHaveLength(1);
  const r = reports[0];
  expect(r).toMatchObject({
    installationId: '0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0',
    stage: 'reach',
    code: 'BOX_UNREACHABLE',
    app: { version: '0.3.8', build: 38 },
  });
  expect(r.message).toBeTruthy();
  expect(r.journal).toContain('connexion: essai de https://192.168.1.1');
  expect(r.journal).toContain('AA:BB:CC:xx:xx:xx');
  expect(r.context).toMatchObject({
    address: 'default',
    username: 'user',
    localNetwork: 'granted',
    tried: [
      { url: 'https://192.168.1.1', result: 'no_certificate' },
      { url: 'http://192.168.1.1', result: 'failed' },
    ],
  });
  expect(typeof r.context?.durationMs).toBe('number');
  expect(JSON.stringify(r)).not.toContain(PASSWORD);
  // The file the report waited in never had it either.
  expect(file()).not.toContain(PASSWORD);
  expect(queued()).toEqual([]);
  expect(text()).toContain(SENT);
  // The hub's group, kept with its date for « corrigé dans cette mise à jour » (#177).
  expect(reportedGroups().map((g: ReportedGroup) => [g.group, g.code])).toContainEqual(['g-reach', 'BOX_UNREACHABLE']);
});

test('without Internet the report waits in the file, says so, and goes at the next flush', async () => {
  noBox();
  hubDown = true;
  await render();
  await connect();
  expect(reports).toEqual([]);
  expect(text()).toContain(WAITING);
  expect(queued().map((q) => q.body.code)).toEqual(['BOX_UNREACHABLE']);
  expect(file()).not.toContain(PASSWORD);

  hubDown = false;
  await act(async () => flushReports());
  expect(reports.map((r) => r.code)).toEqual(['BOX_UNREACHABLE']);
  expect(queued()).toEqual([]);
});

test('an address that answers without being a box Kergui knows: BOX_NOT_RECOGNISED, once per try', async () => {
  mockApi.discover.mockResolvedValue({ Reachable: false });
  await render();
  await connect();
  expect(reports.map((r) => [r.stage, r.code])).toEqual([['reach', 'BOX_NOT_RECOGNISED']]);
});

test('the local network refused: permission, LOCAL_NETWORK_DENIED', async () => {
  mockAskLocalNetwork.mockResolvedValue(false);
  await render();
  await connect();
  expect(reports.map((r) => [r.stage, r.code])).toEqual([['permission', 'LOCAL_NETWORK_DENIED']]);
  expect(text()).toContain(SENT);
});

test('« Non » to the certificate: tls, TLS_REFUSED', async () => {
  await rememberBoxPin('https://192.168.1.1', PIN);
  mockCore.fingerprint.mockResolvedValue(OTHER);
  await render();
  await connect();
  await press('confirm-cancel');
  expect(reports.map((r) => [r.stage, r.code])).toEqual([['tls', 'TLS_REFUSED']]);
});

test('a refused login: login, AUTH_FAILED, the identifier reduced to user, admin or « autre »', async () => {
  mockApi.login.mockRejectedValue(new ApiError(401, 'authentication failed'));
  await render();
  await press('connect-advanced');
  await type('connect-username', 'Fatou');
  await connect();
  expect(reports.map((r) => [r.stage, r.code])).toEqual([['login', 'AUTH_FAILED']]);
  expect(reports[0].context).toMatchObject({ username: 'autre', scheme: 'https', model: 'ZTE F6600P', adapter: 'zte_f6600p' });
  expect(JSON.stringify(reports[0])).not.toContain('Fatou');
  expect(JSON.stringify(reports[0])).not.toContain(PASSWORD);
});

test('a failure after the login: setup, with the error’s code', async () => {
  mockConnected.mockRejectedValue(new Error('disk full'));
  await render();
  await connect();
  expect(reports.map((r) => [r.stage, r.code])).toEqual([['setup', 'UNKNOWN']]);
});

test('the new password refused: first_password with its code; neither password goes', async () => {
  mockApi.login.mockRejectedValue(new ApiError(409, 'password change required', 'password_change_required'));
  mockApi.firstPassword.mockRejectedValue(new ApiError(422, 'the router refused the new password', 'password_rejected'));
  await render();
  await connect();
  await press('box-first-own');
  await type('box-first-new', 'Kergui2026-New');
  await type('box-first-confirm', 'Kergui2026-New');
  await press('box-first-next');
  await press('box-first-written');
  await press('box-first-submit');
  expect(reports.map((r) => [r.stage, r.code])).toEqual([['first_password', 'PASSWORD_REJECTED']]);
  const body = JSON.stringify(reports[0]);
  expect(body).not.toContain(PASSWORD);
  expect(body).not.toContain('Kergui2026-New');
  expect(text()).toContain(SENT);
});

test('no hub in this build, or the demo: nothing collected, nothing said', async () => {
  noBox();
  mockConfig.hubUrl = '';
  const before = file();
  await render();
  await connect();
  expect(fetchMock).not.toHaveBeenCalled();
  expect(file()).toBe(before);
  expect(text()).not.toContain(SENT);
  expect(text()).not.toContain(WAITING);
  await act(async () => root?.unmount());

  mockConfig.hubUrl = 'https://hub.test';
  mockMode = 'demo';
  await render();
  await connect();
  expect(fetchMock).not.toHaveBeenCalled();
  expect(file()).toBe(before);
  expect(text()).not.toContain(SENT);
});

test('the switch off: nothing collected, nothing said', async () => {
  noBox();
  setReportsEnabled(false);
  expect(reportsEnabled()).toBe(false);
  await render();
  await connect();
  expect(fetchMock).not.toHaveBeenCalled();
  expect(queued()).toEqual([]);
  expect(text()).not.toContain(SENT);
});
