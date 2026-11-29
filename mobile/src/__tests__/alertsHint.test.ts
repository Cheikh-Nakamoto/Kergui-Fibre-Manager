// Issue #148: Réglages › « Alerter à chaque nouvel appareil » says how often
// the box is really checked. On Android the watch service (WatchService)
// reads it every WATCH_INTERVAL_SEC seconds, app closed: no « 15 minutes ».
// 15 minutes is said only where it is true: Android may stop the watch to
// save the battery, and a phone without the watch checks in the background
// task, at most every 15 minutes.
import { alertsHint, WATCH_INTERVAL_SEC } from '../alerts/hint';

test('the Android watch: the real interval, in seconds, and no 15 minutes', () => {
  const s = alertsHint({ nativeWatch: true, restricted: false });
  expect(s).toContain(`toutes les ${WATCH_INTERVAL_SEC} secondes`);
  expect(s).toContain('Une notification quand un appareil à vérifier se connecte.');
  expect(s).not.toMatch(/15 minutes/);
});

test('the watch every 30 s, in words', () => {
  expect(WATCH_INTERVAL_SEC).toBe(30);
  expect(alertsHint({ nativeWatch: true, restricted: false })).toBe(
    'Une notification quand un appareil à vérifier se connecte. Même quand l’app est fermée, Kergui vérifie la box toutes les 30 secondes, sur le Wi-Fi de la box.',
  );
});

test('Android may stop the watch (battery restricted): then, and only then, about 15 minutes', () => {
  const s = alertsHint({ nativeWatch: true, restricted: true });
  expect(s).toContain('15 minutes');
  expect(s).toContain('batterie');
  expect(s).not.toContain('30 secondes');
});

test('no watch on this phone: the background check, about every 15 minutes', () => {
  const s = alertsHint({ nativeWatch: false, restricted: false });
  expect(s).toContain('environ toutes les 15 minutes');
  expect(s).not.toContain('secondes');
});
