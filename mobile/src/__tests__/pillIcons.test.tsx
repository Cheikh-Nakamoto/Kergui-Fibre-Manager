// « Autorisé » showed an empty green space on the left in dark mode (#138):
// Paper's Chip draws its icon in the theme's primary whatever selectedColor
// says (MD3), and in the dark theme primary is the very green of the
// « connected » chip. Every state chip now draws its icon itself, in the
// role's on-colour: present, a real icon name, and never the chip's colour.
import glyphs from '@expo/vector-icons/build/vendor/react-native-vector-icons/glyphmaps/MaterialCommunityIcons.json';
import { act } from 'react';
import { Text } from 'react-native';
import { PaperProvider } from 'react-native-paper';
import { createRoot, type Root } from 'test-renderer';

import { trustPill } from '../lib/trust';
import { StateChip } from '../ui/StateMarks';
import { semantic, semanticRoles, themes } from '../ui/theme';

type Drawn = { name: string; color: string };
let drawn: Drawn[] = [];
const iconSpy = ({ name, color }: { name: string; color?: string }) => {
  drawn.push({ name, color: color ?? '' });
  return <Text>{`icon:${name}`}</Text>;
};

let root: Root | null = null;
async function render(scheme: 'light' | 'dark', ui: React.ReactElement) {
  drawn = [];
  root = createRoot();
  await act(async () =>
    root!.render(
      <PaperProvider theme={themes(scheme).paper} settings={{ icon: iconSpy }}>
        {ui}
      </PaperProvider>,
    ),
  );
}

afterEach(async () => {
  await act(async () => root?.unmount());
  root = null;
});

const NOW = Date.parse('2026-11-28T12:00:00Z');
const device = { CustomName: '', LastSeen: '2026-11-28T11:00:00Z', FirstSeen: '', Connected: true };
// Every pill the device list can show: « Autorisé », « À vérifier » (orange
// and neutral), « Bloqué » (no internet, or cut off the Wi-Fi).
const pills = [
  trustPill({ ...device, Blocked: false, Approved: true }, { capable: true, reserved: false, cut: false, now: NOW }),
  trustPill({ ...device, Blocked: false, Approved: false }, { capable: true, reserved: false, cut: false, now: NOW }),
  trustPill({ ...device, Blocked: false, Approved: false, Connected: false, LastSeen: '2026-01-01T00:00:00Z' }, { capable: true, reserved: false, cut: false, now: NOW }),
  trustPill({ ...device, Blocked: true, Approved: false }, { capable: true, reserved: false, cut: false, now: NOW }),
  trustPill({ ...device, Blocked: false, Approved: false }, { capable: true, reserved: false, cut: true, now: NOW }),
].map((p) => p!);

test('every pill of the list names an icon that exists', () => {
  expect(pills.map((p) => p.label)).toEqual(['Autorisé', 'À vérifier', 'À vérifier', 'Bloqué', 'Bloqué']);
  for (const p of [...pills, { icon: 'new-box' }, { icon: 'progress-clock' }]) {
    expect(Object.keys(glyphs)).toContain(p.icon);
  }
});

describe.each(['light', 'dark'] as const)('in the %s theme', (scheme) => {
  test.each(pills.map((p) => [p.label, p.role, p.icon] as const))('« %s » (%s) draws its icon in the on-colour', async (label, role, icon) => {
    await render(
      scheme,
      <StateChip role={role} icon={icon} testID="chip">
        {label}
      </StateChip>,
    );
    const tone = semantic[scheme][role];
    const mine = drawn.filter((d) => d.name === icon);
    expect(mine.length).toBeGreaterThan(0);
    for (const d of mine) {
      expect(d.color).toBe(tone.onColor);
      expect(d.color.toLowerCase()).not.toBe(tone.color.toLowerCase());
    }
  });

  test.each([...semanticRoles])('a %s chip never paints its icon in its own colour', async (role) => {
    await render(
      scheme,
      <StateChip role={role} icon="check-decagram">
        x
      </StateChip>,
    );
    const tone = semantic[scheme][role];
    const icons = drawn.filter((d) => d.name === 'check-decagram');
    expect(icons.length).toBeGreaterThan(0);
    expect(icons.every((d) => d.color === tone.onColor)).toBe(true);
  });
});

test('the cause: in the dark theme the « connected » green is Paper’s primary', () => {
  // What made the icon vanish; if this ever changes, the test above still holds.
  expect(themes('dark').paper.colors.primary.toLowerCase()).toBe(semantic.dark.connected.color.toLowerCase());
});
