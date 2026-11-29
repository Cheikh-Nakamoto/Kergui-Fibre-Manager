// Issue #148: Appareils said « 8 connectés · 0 bloqué · 0 nouveau » above a
// « Bloqués (12) » tab: the line counted only the blocked devices the box
// lists as present, the tab also those whose Wi-Fi is cut and those blocked
// away from the network. Both now count from the same groups.
import type { BlockedDevice, Device } from '../core/types';
import { filterCounts, groupDevices, summaryCounts, type GroupInput } from '../features/deviceGroups';
import { t } from '../i18n';

const device = (mac: string, name: string, extra: Partial<Device> = {}): Device =>
  ({
    ID: mac,
    MAC: mac,
    IP: '192.168.1.10',
    Hostname: name,
    CustomName: '',
    Vendor: '',
    SSID: 'MonWiFi-2G',
    FirstSeen: '',
    LastSeen: '',
    Connected: true,
    Blocked: false,
    NewlySeen: false,
    ...extra,
  }) as Device;

const held = (mac: string, extra: Partial<BlockedDevice> = {}): BlockedDevice => ({
  mac,
  name: '',
  last_seen: '',
  present: false,
  firewall: true,
  wifi: false,
  by_kergui: true,
  ...extra,
});

const PC = device('ac:bb:cc:00:00:22', 'Laptop-Bureau', { Approved: true });
const TV = device('ac:bb:cc:00:00:33', 'TV-Salon', { NewlySeen: true });
const SALON = device('ac:bb:cc:00:00:11', 'Phone-Salon', { Blocked: true });
const CUT = device('ac:bb:cc:00:00:44', 'Tablette', { Connected: false });
const ME = device('fa:4b:47:00:00:86', 'Mon-Telephone', { Mark: 'Self', Approved: true });

/** The APK's case: nothing blocked on the network, a dozen blocked away from it. */
function aDozenAway(): GroupInput {
  const away = Array.from({ length: 11 }, (_, i) => held(`de:ad:be:ef:00:${String(10 + i)}`));
  return {
    devices: [PC, TV, CUT],
    listed: [PC, TV, CUT, ME],
    deny: [CUT.MAC],
    held: [...away, held(CUT.MAC, { present: true, firewall: false, wifi: true })],
    approvedMacs: [PC.MAC],
    query: '',
  };
}

test('the groups: the list, the cut ones, the blocked present and away, the authorised', () => {
  const g = groupDevices({ ...aDozenAway(), devices: [PC, TV, SALON, CUT], listed: [PC, TV, SALON, CUT, ME] });
  expect(g.list.map((d) => d.MAC)).toEqual(expect.arrayContaining([PC.MAC, TV.MAC]));
  expect(g.list).toHaveLength(2);
  expect(g.blocked.map((d) => d.MAC)).toEqual([SALON.MAC]);
  expect(g.cut.map((d) => d.MAC)).toEqual([CUT.MAC]);
  expect(g.absent).toHaveLength(11);
  expect(g.allowed.map((d) => d.MAC)).toEqual([PC.MAC]);
});

test('the line counts the blocked devices the « Bloqués » tab counts', () => {
  const input = aDozenAway();
  const tabs = filterCounts(groupDevices(input));
  const line = summaryCounts(input);
  expect(tabs.blocked).toBe(12);
  expect(line.blocked).toBe(tabs.blocked);
  expect(t('devices.summary', line)).toBe('2 connectés · 12 bloqués · 1 nouveau');
  expect(t('devices.filterBlocked', { count: tabs.blocked })).toBe('Bloqués (12)');
});

test('the line is the whole box: a search narrows the tabs, not the line', () => {
  const input = { ...aDozenAway(), query: 'Laptop' };
  const tabs = filterCounts(groupDevices(input));
  expect(tabs).toEqual({ connected: 1, allowed: 1, blocked: 0 });
  expect(summaryCounts(input)).toEqual({ connected: 2, blocked: 12, new: 1 });
});

test('a blocked device present on the box is counted once', () => {
  const input: GroupInput = {
    devices: [PC, SALON],
    listed: [PC, SALON],
    deny: [],
    held: [held(SALON.MAC, { present: true })],
    approvedMacs: [],
    query: '',
  };
  expect(filterCounts(groupDevices(input)).blocked).toBe(1);
  expect(summaryCounts(input)).toEqual({ connected: 2, blocked: 1, new: 0 });
});

test('this phone and the owner’s phones are in no count', () => {
  const input: GroupInput = {
    devices: [PC],
    listed: [PC, ME],
    deny: [ME.MAC],
    held: [held(ME.MAC)],
    approvedMacs: [],
    query: '',
  };
  expect(filterCounts(groupDevices(input))).toEqual({ connected: 1, allowed: 1, blocked: 0 });
  expect(summaryCounts(input).blocked).toBe(0);
});
