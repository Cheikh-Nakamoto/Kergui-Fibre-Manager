// Android 17 hides the box from an app without « accès au réseau local »:
// the app asks for it on that Android only, and never twice once granted.
import { PermissionsAndroid, Platform } from 'react-native';

import { askLocalNetwork, LOCAL_NETWORK, needsLocalNetwork } from '../lib/localNetwork';

const GRANTED = PermissionsAndroid.RESULTS.GRANTED;
const DENIED = PermissionsAndroid.RESULTS.DENIED;

function phone(os: 'android' | 'ios', version: number) {
  Object.defineProperty(Platform, 'OS', { configurable: true, get: () => os });
  Object.defineProperty(Platform, 'Version', { configurable: true, get: () => version });
}

let check: jest.SpyInstance;
let request: jest.SpyInstance;

beforeEach(() => {
  check = jest.spyOn(PermissionsAndroid, 'check').mockResolvedValue(false);
  request = jest.spyOn(PermissionsAndroid, 'request').mockResolvedValue(GRANTED);
});
afterEach(() => jest.restoreAllMocks());

test('Android 16 and older, and iOS, never ask', async () => {
  for (const [os, v] of [['android', 36], ['android', 30], ['ios', 26]] as const) {
    phone(os, v);
    expect(needsLocalNetwork()).toBe(false);
    await expect(askLocalNetwork()).resolves.toBe(true);
  }
  expect(request).not.toHaveBeenCalled();
});

test('Android 17 asks for the local network, and a yes lets the box through', async () => {
  phone('android', 37);
  await expect(askLocalNetwork()).resolves.toBe(true);
  expect(request).toHaveBeenCalledWith(LOCAL_NETWORK);
});

test('already granted: no question', async () => {
  phone('android', 37);
  check.mockResolvedValue(true);
  await expect(askLocalNetwork()).resolves.toBe(true);
  expect(request).not.toHaveBeenCalled();
});

test('a no, or a permission call that fails, says false', async () => {
  phone('android', 37);
  request.mockResolvedValue(DENIED);
  await expect(askLocalNetwork()).resolves.toBe(false);
  request.mockRejectedValue(new Error('no activity'));
  await expect(askLocalNetwork()).resolves.toBe(false);
});
