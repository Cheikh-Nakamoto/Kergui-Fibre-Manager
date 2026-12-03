/* eslint-disable import/first -- the mocks must come before the modules they replace */
// The failures that are not the connection screen's (#175): the core that
// did not start (boot, BOOT_FAILED, on the welcome screen) and a screen that
// crashed while drawing (crash_js, RENDER_ERROR): the root layout's
// ErrorBoundary says « Kergui a rencontré un problème · Relancer ». Both
// report themselves, the crash written to disk first. The hub is simulated
// through fetch.
import { readFileSync } from 'fs';
import { join } from 'path';
import { act } from 'react';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

jest.mock('expo-router', () => ({
  router: { push: jest.fn(), replace: jest.fn(), back: jest.fn(), canGoBack: () => true },
  Stack: { Screen: () => null },
  Redirect: () => null,
}));
const mockStore = new Map<string, string>();
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async (k: string) => mockStore.get(k) ?? null,
  setItemAsync: async (k: string, v: string) => void mockStore.set(k, v),
  deleteItemAsync: async (k: string) => void mockStore.delete(k),
}));
jest.mock('expo-crypto', () => ({ randomUUID: () => '0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0' }));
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
  }
  return { File, Paths: { document: 'document', cache: 'cache' } };
});
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test', publicKeys: [] } }));
jest.mock('../core/client', () => ({
  ApiError: jest.requireActual('../core/client').ApiError,
  api: {},
  core: {
    note: jest.fn(),
    journal: jest.fn(async () => [{ seq: 1, time: '2026-12-03T10:00:00Z', level: 'ERROR', msg: 'démarrage : open db: disk I/O error' }]),
  },
}));

import Welcome from '../app/index';
import { REPORTS_FILE, setReportsEnabled } from '../diagnostics';
import type { ReportBody } from '../diagnostics/reports';
import { useSession } from '../session/store';
import { CrashScreen } from '../ui/CrashScreen';

const SENT = 'Rapport envoyé à l’équipe Kergui.';

let hubDown = false;
const reports: ReportBody[] = [];
const fetchMock = jest.fn(async (_url: string, init: RequestInit) => {
  if (hubDown) throw new TypeError('Network request failed');
  reports.push(JSON.parse(String(init.body)));
  return new Response(JSON.stringify({ id: `r${reports.length}`, group: 'g1' }), { status: 202 });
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
async function render(screen: React.ReactElement, paper = true) {
  root = createRoot();
  await act(async () => {
    root!.render(paper ? <PaperProvider settings={{ icon: () => null }}>{screen}</PaperProvider> : screen);
  });
  await settle();
}
const queued = () => (JSON.parse(mockFiles.get(REPORTS_FILE) || '{"queue":[]}') as { queue: { body: ReportBody }[] }).queue;

beforeAll(() => {
  global.fetch = fetchMock as unknown as typeof fetch;
});

beforeEach(() => {
  setReportsEnabled(false);
  setReportsEnabled(true);
  reports.length = 0;
  hubDown = false;
  fetchMock.mockClear();
  useSession.setState({ session: null, bootError: null });
});

afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
});

test('the core that did not start reports boot, BOOT_FAILED, and says it under the error', async () => {
  useSession.setState({ session: null, bootError: 'open db: disk I/O error' });
  await render(<Welcome />);
  expect(reports.map((r) => [r.stage, r.code])).toEqual([['boot', 'BOOT_FAILED']]);
  expect(reports[0].message).toBe('Le moteur de l’app n’a pas démarré. Fermez puis rouvrez Kergui.');
  expect(reports[0].context?.error).toContain('disk I/O error');
  expect(reports[0].journal).toContain('démarrage');
  expect(text()).toContain(SENT);
});

test('a welcome screen without a boot error reports nothing', async () => {
  await render(<Welcome />);
  expect(fetchMock).not.toHaveBeenCalled();
  expect(text()).not.toContain(SENT);
});

test('a screen that crashed: « Kergui a rencontré un problème · Relancer », and crash_js, RENDER_ERROR written to disk first', async () => {
  hubDown = true;
  const boom = new Error('Cannot read properties of undefined (reading "MAC")');
  boom.stack = 'Error: Cannot read properties of undefined\n    at DeviceRow (devices.tsx:42)';
  const retry = jest.fn(async () => undefined);
  // Outside the app's PaperProvider: the boundary replaces the root layout.
  await render(<CrashScreen error={boom} retry={retry} />, false);
  expect(text()).toContain('Kergui a rencontré un problème');
  expect(queued().map((q) => [q.body.stage, q.body.code])).toEqual([['crash_js', 'RENDER_ERROR']]);
  expect(queued()[0].body.context?.stack).toContain('at DeviceRow (devices.tsx:42)');
  expect(text()).toContain('Rapport prêt : il partira dès qu’Internet revient.');

  await press('crash-retry');
  expect(retry).toHaveBeenCalled();
});

test('the root layout hands its crashes to that screen, and installs the global handler', () => {
  const src = readFileSync(join(__dirname, '../app/_layout.tsx'), 'utf8');
  expect(src).toMatch(/export \{ CrashScreen as ErrorBoundary \} from '\.\.\/ui\/CrashScreen'/);
  expect(src).toMatch(/^installCrashHandler\(\);$/m);
  // Sent at launch and on every return to the front.
  expect(src).toContain('flushReports()');
});
