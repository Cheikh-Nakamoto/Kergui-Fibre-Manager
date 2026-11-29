/* eslint-disable import/first -- the mocks must come before the modules they replace */
// « Signaler un problème » on every screen (#131, after #119): an error the
// app has no words for (« Ça n'a pas marché… signalez-le. ») always has the
// button under it, leading to the request screen (/report), never to a
// payment. Screens do not build their error in a HelperText of their own:
// they all go through one component, ErrorText.
import { readdirSync, readFileSync, statSync } from 'fs';
import { join, relative } from 'path';

import { act } from 'react';
import { Text } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

const mockPush = jest.fn();
jest.mock('expo-router', () => ({
  router: { push: (...a: unknown[]) => mockPush(...a), navigate: jest.fn(), replace: jest.fn(), back: jest.fn(), canGoBack: () => false },
  Stack: { Screen: () => null },
}));
jest.mock('expo-secure-store', () => ({
  WHEN_UNLOCKED_THIS_DEVICE_ONLY: 'x',
  getItemAsync: async () => null,
  setItemAsync: async () => undefined,
  deleteItemAsync: async () => undefined,
}));
jest.mock('../licensing/config', () => ({ config: { hubUrl: 'https://hub.test', publicKeys: [] } }));

import SignInScreen from '../app/sign-in';
import { t } from '../i18n';
import { fr } from '../i18n/fr';
import { HubError } from '../licensing/api';
import { useAccount } from '../licensing/account';
import { ErrorText } from '../ui/ErrorText';

const SRC = join(__dirname, '..');
// The one error component, and the two that build on it.
const SHARED = new Set(['ui/ErrorText.tsx', 'ui/ActionError.tsx', 'ui/ErrorBanner.tsx']);
// Words an error, possibly as « Ça n'a pas marché ».
const WORDS = /\b(errorMessage|hubErrorMessage|recoveryErrorMessage)\(/;
// A HelperText drawn as an error, even when only sometimes.
const ERROR_HELPER = /<HelperText\b[^>]*\btype=(?:"error"|\{[^}]*'error')/;

function sources(dir: string): string[] {
  return readdirSync(dir).flatMap((name) => {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) return sources(path);
    return /\.tsx?$/.test(name) ? [path] : [];
  });
}

const screens = [...sources(join(SRC, 'app')), ...sources(join(SRC, 'ui'))].map((p) => ({
  file: relative(SRC, p),
  code: readFileSync(p, 'utf8'),
}));

function texts(node: TestInstance): string[] {
  const out: string[] = [];
  for (const c of node.children) out.push(...(typeof c === 'string' ? [c] : texts(c)));
  return out;
}

let root: Root | null = null;
const settle = async () => {
  for (let i = 0; i < 5; i++) await act(async () => void (await new Promise((ok) => setTimeout(ok, 5))));
};
const all = (id: string) => root!.container.queryAll((n) => n.props.testID === id);
const text = () => texts(root!.container).join('\n');
const press = async (id: string) => {
  const node = all(id).find((n) => typeof n.props.onClick === 'function');
  if (!node) throw new Error(`no ${id}`);
  await act(async () => void node.props.onClick({ nativeEvent: {}, persist: () => undefined, stopPropagation: () => undefined }));
  await settle();
};

async function render(ui: React.ReactElement) {
  root = createRoot();
  await act(async () => {
    root!.render(<PaperProvider settings={{ icon: ({ name }: { name: string }) => <Text>{`icon:${name}`}</Text> }}>{ui}</PaperProvider>);
  });
  await settle();
}

beforeEach(() => mockPush.mockReset());
afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
});

test('the sources were found', () => {
  expect(screens.length).toBeGreaterThan(20);
  expect(screens.map((s) => s.file)).toEqual(expect.arrayContaining(['app/sign-in.tsx', 'app/household.tsx', 'ui/ErrorText.tsx']));
});

test('no screen words an error into a HelperText of its own: it goes through ErrorText, with the button', () => {
  const handMade = screens.filter((s) => !SHARED.has(s.file) && WORDS.test(s.code) && ERROR_HELPER.test(s.code)).map((s) => s.file);
  expect(handMade).toEqual([]);
});

test('no screen writes « Ça n’a pas marché » itself', () => {
  const direct = screens.filter((s) => !SHARED.has(s.file) && /['"]error\.generic['"]|Ça n.a pas marché/.test(s.code)).map((s) => s.file);
  expect(direct).toEqual([]);
});

test('an error the app cannot name: the sentence, then « Signaler un problème » to the request screen', async () => {
  await render(<ErrorText message={t('error.generic')} testID="some-error" />);
  expect(texts(all('some-error')[0]).join('')).toBe(fr['error.generic']);
  expect(text()).toContain('Signaler un problème');
  await press('report-problem');
  expect(mockPush).toHaveBeenCalledWith('/report');
});

test('an error with words of its own has no button', async () => {
  await render(<ErrorText message={fr['error.busy']} testID="some-error" />);
  expect(text()).toContain(fr['error.busy']);
  expect(all('report-problem')).toEqual([]);
});

test('on the request screen itself, no button that opens it again', async () => {
  await render(<ErrorText message={t('error.generic')} report={false} />);
  expect(text()).toContain(fr['error.generic']);
  expect(all('report-problem')).toEqual([]);
});

test('a real screen (sign-in): an unknown hub error shows the button, a known one does not', async () => {
  const requestCode = jest.fn().mockRejectedValueOnce(new HubError(500, 'INTERNAL', 'pq: boom'));
  useAccount.setState({ requestCode });
  await render(<SignInScreen />);
  const phone = all('sign-in-phone').find((n) => typeof n.props.onChangeText === 'function');
  await act(async () => phone!.props.onChangeText('771234567'));
  await press('sign-in-send');
  expect(text()).toContain(fr['error.generic']);
  expect(text()).not.toContain('pq: boom');
  expect(all('report-problem').length).toBeGreaterThan(0);

  requestCode.mockRejectedValueOnce(new HubError(400, 'INVALID_PHONE', 'bad'));
  await press('sign-in-send');
  expect(text()).not.toContain(fr['error.generic']);
  expect(all('report-problem')).toEqual([]);
});
