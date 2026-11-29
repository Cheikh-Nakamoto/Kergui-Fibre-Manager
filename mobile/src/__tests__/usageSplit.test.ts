// #149: ↑ / ↓ alone only when they cover the device's whole figure. The
// direction is kept since late November, and figures brought by an older
// backup have none: « 259 Go » over « ↑ 2 Go envoyés · ↓ 9,4 Go reçus »
// read as an error. Then the line says what they cover, and since when.
import { dayMonth, measuredBy, splitLine } from '../lib/usage';

test('the split covers the whole figure: sent and received alone', () => {
  expect(splitLine({ bytes: 1_100, sent: 100, received: 1_000 })).toEqual({ kind: 'all', sent: 100, received: 1_000 });
});

test('the split covers part of it: « dont … depuis le » the first day it covers', () => {
  const r = { bytes: 259e9, sent: 2e9, received: 9.4e9, splitSince: '2026-11-22' };
  expect(splitLine(r)).toEqual({ kind: 'part', sent: 2e9, received: 9.4e9, since: '22/11' });
  // No day known: « dont » without a date.
  expect(splitLine({ ...r, splitSince: undefined })).toEqual({ kind: 'part', sent: 2e9, received: 9.4e9, since: undefined });
});

test('no split at all, or nothing measured: no line', () => {
  expect(splitLine({ bytes: 87e9, sent: 0, received: 0 })).toEqual({ kind: 'none' });
  expect(splitLine({ bytes: 0, sent: 0, received: 0 })).toEqual({ kind: 'none' });
});

test('dayMonth', () => {
  expect(dayMonth('2026-11-02')).toBe('02/11');
});

test('who measured: this phone, both, or the relay alone', () => {
  const u = { mac: 'aa', period: '2026-11', bytes: 10, sent: 1, received: 9 };
  expect(measuredBy([u])).toBe('phone');
  expect(measuredBy([u, { ...u, mac: 'bb', others: true }])).toBe('both');
  expect(measuredBy([{ ...u, bytes: 0, others: true }])).toBe('phone');
  expect(measuredBy([u], true)).toBe('relay');
});
