import type { BlockedDevice, Device, DeviceLabel } from '../core/types';
import { isHidden, matchesDevice, sortDevices } from '../lib/format';

// The groups of the Appareils tab, and what its line and its filter tabs
// count (#148): both from the same groups, so the line never says
// « 0 bloqué » above « Bloqués (12) ».

const sameMac = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

/** A device the Wi-Fi refuses that the box no longer lists: its MAC alone. */
export function cutOnly(mac: string, name = ''): Device {
  return {
    ID: mac,
    MAC: mac,
    IP: '',
    Hostname: '',
    CustomName: name,
    Vendor: '',
    SSID: '',
    FirstSeen: '',
    LastSeen: '',
    Connected: false,
    Blocked: false,
    NewlySeen: false,
  };
}

export type GroupInput = {
  /** The devices shown: the box's list without this phone and the owner's phones. */
  devices: Device[];
  /** The box's list as read, the hidden ones included. */
  listed: Device[] | undefined;
  /** The Wi-Fi deny list. */
  deny: string[];
  /** Everything the box's lists hold (« Bloqués » away from the network). */
  held: BlockedDevice[];
  /** The authorised devices, switched off or away included. */
  approvedMacs: string[];
  /** The names the household gave, kept by MAC (#161): what an absent device is called. */
  names?: DeviceLabel[];
  /** The search. */
  query: string;
};

export type DeviceGroups = {
  /** « Appareils »: on the network, not blocked. */
  list: Device[];
  /** Blocked by the box's filter, present. */
  blocked: Device[];
  /** Refused at the Wi-Fi. */
  cut: Device[];
  /** « Autorisés » (#108). */
  allowed: Device[];
  /** Blocked, and neither on the network nor in the list (RFC-007 D6). */
  absent: BlockedDevice[];
};

export function groupDevices({ devices: all, listed, deny, held, approvedMacs, names, query }: GroupInput): DeviceGroups {
  // The name kept for a MAC, the latest one, '' when none was ever given (#161).
  const kept = (m: string) =>
    (names ?? [])
      .filter((l) => sameMac(l.mac, m) && l.name)
      .sort((a, b) => Date.parse(b.at) - Date.parse(a.at))[0]?.name ?? '';
  const matches = (d: Device) => matchesDevice(d, query);
  const isCut = (d: Device) => deny.some((m) => sameMac(m, d.MAC));
  // A cut device leaves the main list for the "Accès coupé" section, known
  // ones by name, the others (the box stopped listing them) by MAC, so it
  // can always be given back.
  const hidden = (m: string) => !!listed?.some((d) => isHidden(d) && sameMac(d.MAC, m));
  // Blocked, and not on the network nor in the list: the box holds their
  // rules all the same, internet cut or refused at the Wi-Fi. Freed from
  // here, both lists at once (« liste pleine », RFC-007 D6).
  const known = (m: string) => all.some((d) => sameMac(d.MAC, m));
  const absent = held
    .filter((b) => (b.firewall || b.wifi) && !b.present && !known(b.mac) && !hidden(b.mac))
    .filter((b) => !query || matchesDevice({ CustomName: b.name, Hostname: '', MAC: b.mac, IP: '', Vendor: '' }, query));
  const isAbsent = (m: string) => absent.some((b) => sameMac(b.mac, m));
  const cutDevices = deny
    .filter((m) => !hidden(m) && !isAbsent(m))
    .map((m) => all.find((d) => sameMac(d.MAC, m)) ?? cutOnly(m, kept(m)));
  // Three groups, so it is clear at a glance who is on the network: the
  // devices whose Wi-Fi access is cut, those the box's MAC filter blocks,
  // and those with access.
  const rest = all.filter((d) => !isCut(d) && matches(d));
  // « Autorisés » (#108): switched off or away included.
  const away = approvedMacs
    .filter((m) => !listed?.some((d) => sameMac(d.MAC, m)))
    .map((m) => ({ ...cutOnly(m, kept(m)), Approved: true }));
  const allowed = [...rest.filter((d) => d.Approved && !d.Blocked), ...away.filter(matches)];
  return {
    list: sortDevices(rest.filter((d) => !d.Blocked)),
    blocked: sortDevices(rest.filter((d) => d.Blocked)),
    cut: sortDevices(cutDevices.filter(matches)),
    allowed: sortDevices(allowed),
    absent,
  };
}

/** What each filter tab counts: « Appareils (n) », « Autorisés (n) », « Bloqués (n) ». */
export function filterCounts(g: DeviceGroups): { connected: number; allowed: number; blocked: number } {
  return { connected: g.list.length, allowed: g.allowed.length, blocked: g.blocked.length + g.cut.length + g.absent.length };
}

/**
 * The line above the tabs: the whole box, whatever the search. Its blocked
 * devices are the « Bloqués » tab's, the cut ones and those away included.
 */
export function summaryCounts(input: GroupInput): { connected: number; blocked: number; new: number } {
  return {
    connected: input.devices.filter((d) => d.Connected).length,
    blocked: filterCounts(groupDevices({ ...input, query: '' })).blocked,
    new: input.devices.filter((d) => d.NewlySeen).length,
  };
}
