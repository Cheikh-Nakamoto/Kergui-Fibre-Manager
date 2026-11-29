// The Kergui logo in the app (#138): the site's logo, in the scheme's
// colours, beside the Appareils title and at the app's start; read « Kergui »,
// never a button that does nothing.
import { readFileSync } from 'fs';
import { join } from 'path';
import { act } from 'react';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root, type TestInstance } from 'test-renderer';

import { BrandTitle, KerguiLogo } from '../ui/KerguiLogo';
import { themes } from '../ui/theme';

let root: Root | null = null;
async function render(scheme: 'light' | 'dark', ui: React.ReactElement) {
  root = createRoot();
  await act(async () => root!.render(<PaperProvider theme={themes(scheme).paper}>{ui}</PaperProvider>));
}
afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
});

const byId = (id: string) => root!.container.queryAll((n) => n.props.testID === id && n.props.source !== undefined)[0];
const ancestors = (n: TestInstance | null): TestInstance[] => (n ? [n, ...ancestors(n.parent)] : []);
const texts = (node: TestInstance): string[] => node.children.flatMap((c) => (typeof c === 'string' ? [c] : texts(c)));

test.each([
  ['light', require('../../assets/logo.png')],
  ['dark', require('../../assets/logo-dark.png')],
] as const)('in the %s theme: the site’s logo for that scheme, read « Kergui »', async (scheme, asset) => {
  await render(scheme, <KerguiLogo />);
  const logo = byId('kergui-logo');
  expect(logo.props.source).toBe(asset);
  expect(logo.props.accessible).toBe(true);
  expect(logo.props.accessibilityRole).toBe('image');
  expect(logo.props.accessibilityLabel).toBe('Kergui');
  // Not a button: nothing to press, here or above it.
  expect(ancestors(logo).some((n) => typeof n.props.onPress === 'function' || typeof n.props.onClick === 'function')).toBe(false);
});

test('the site’s logo is the app’s light logo', () => {
  const site = readFileSync(join(__dirname, '../../../landing/public/logo.png'));
  const app = readFileSync(join(__dirname, '../../assets/logo.png'));
  expect(app.equals(site)).toBe(true);
});

test('the Appareils title: the logo, then « Appareils »', async () => {
  await render('dark', <BrandTitle title="Appareils" color="#fff" />);
  const row = root!.container.queryAll((n) => n.props.testID === 'brand-title')[0];
  expect(texts(row)).toEqual(['Appareils']);
  expect(byId('brand-title-logo').props.source).toBe(require('../../assets/logo-dark.png'));
});

describe('where it is shown', () => {
  // The layouts are not rendered under Jest (expo-router, fonts, session):
  // their source is checked, as skeleton.test.tsx does.
  const tabs = readFileSync(join(__dirname, '../app/(tabs)/_layout.tsx'), 'utf8');
  const root = readFileSync(join(__dirname, '../app/_layout.tsx'), 'utf8');

  test('beside the Appareils title, and only there', () => {
    const devices = tabs.slice(tabs.indexOf('name="devices"'), tabs.indexOf('name="usage"'));
    expect(devices).toMatch(/headerTitle: .*<BrandTitle/);
    expect(tabs.match(/<BrandTitle/g)).toHaveLength(1);
  });

  test('at the app’s start, above the skeleton, inside Paper', () => {
    const logo = root.indexOf('<KerguiLogo');
    expect(logo).toBeGreaterThan(root.indexOf('<PaperProvider'));
    expect(logo).toBeLessThan(root.indexOf('<DevicesSkeleton'));
  });
});
