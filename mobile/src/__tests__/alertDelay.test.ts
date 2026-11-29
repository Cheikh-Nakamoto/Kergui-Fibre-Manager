/* eslint-disable import/first -- the mocks must come before the modules they replace */
// Issue #140: at home, a device that joins the box rings on the phone in
// under a minute. On Android it is the watch service that reads the box with
// the app closed: it is started with WATCH_INTERVAL_SEC (startWatch hands it
// watchSettings), and a device that joined just after one reading is
// signalled by the next one.
jest.mock('expo-notifications', () => ({
  AndroidImportance: { HIGH: 4 },
  setNotificationHandler: jest.fn(),
  setNotificationCategoryAsync: jest.fn(async () => null),
  scheduleNotificationAsync: jest.fn(async () => 'id'),
}));
jest.mock('expo-background-task', () => ({ BackgroundTaskResult: { Success: 1, Failed: 2 } }));
jest.mock('expo-task-manager', () => ({ defineTask: jest.fn() }));
jest.mock('expo-secure-store', () => ({
  getItemAsync: jest.fn(async () => null),
  setItemAsync: jest.fn(async () => undefined),
  deleteItemAsync: jest.fn(async () => undefined),
}));
jest.mock('react-native', () => ({ Platform: { OS: 'android' } }));
jest.mock('../features/approvals', () => ({ approvals: { approve: jest.fn() } }));
jest.mock('../features/relayPolicy', () => ({ refreshEnforcer: jest.fn() }));

import { WATCH_INTERVAL_SEC, watchSettings } from '../alerts/alerts';
import { arrivals } from '../alerts/diff';
import type { Device } from '../core/types';

/** The F6600P's device list, at its slowest in the PC relay's log (1.7 s), rounded up. */
const BOX_READ_MS = 5_000;

const device = (mac: string): Device => ({ MAC: mac, Connected: true }) as unknown as Device;

test('the watch is started on the interval that keeps an alert under a minute', () => {
  const settings = watchSettings({ vaultKey: 'vault-key', routerUrl: 'https://192.168.1.1', pin: 'pin' });
  expect(settings.intervalSec).toBe(WATCH_INTERVAL_SEC);
  expect(settings).toMatchObject({ vaultKey: 'vault-key', routerUrl: 'https://192.168.1.1', pin: 'pin' });
  // Joined just after a reading: rung at the next one, once the box answered.
  expect(WATCH_INTERVAL_SEC * 1000 + BOX_READ_MS).toBeLessThan(60_000);
});

test('a device that joined just after a reading is signalled by the next one', () => {
  jest.useFakeTimers({ now: new Date('2026-11-28T19:00:00Z') });
  try {
    const home = device('ac:bb:cc:00:00:11');
    const first = arrivals([], [home]);
    const read = Date.now();
    jest.advanceTimersByTime(1); // the guest joins right after
    const joined = Date.now();
    const guest = device('aa:11:22:33:44:55');
    jest.advanceTimersByTime(WATCH_INTERVAL_SEC * 1000 - (joined - read));
    const next = arrivals(first.next, [home, guest]);
    expect(next.fresh.map((d) => d.MAC)).toEqual([guest.MAC]);
    expect(Date.now() + BOX_READ_MS - joined).toBeLessThan(60_000);
  } finally {
    jest.useRealTimers();
  }
});
