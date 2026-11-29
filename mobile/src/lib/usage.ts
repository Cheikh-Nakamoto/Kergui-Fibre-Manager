import type { Device, Usage } from '../core/types';
import { displayName, isHidden, matchesDevice } from './format';

/**
 * What the app knows of a device the box no longer lists (#133): the
 * household's name (CustomName), the name the box's lists last gave it
 * (Hostname, as the blocked list holds it).
 */
export type KnownDevice = { mac: string; CustomName?: string; Hostname?: string };

/** One line of the Conso tab. */
export type UsageRow = {
  mac: string;
  name: string;
  /** The device as the box lists it, when it still does. */
  device?: Device;
  bytes: number;
  sent: number;
  received: number;
  /** Part of the busiest device's consumption, 0..1: the length of its bar. */
  share: number;
  /** Unlisted and nothing names it (#133): « Appareil sans nom », its MAC under it. */
  bare: boolean;
  /** The first day sent / received cover, when they cover less than bytes (#149). */
  splitSince?: string;
};

const norm = (m: string) => m.toLowerCase();

/**
 * The month's consumption per device, most first. Every device the box lists
 * is there (at 0 when nothing was measured), plus the ones that consumed and
 * are no longer listed. These are named like everywhere else (#121, #133):
 * by what `known` says of them (the household's names, the blocked list),
 * else « Appareil sans nom », never by their MAC. query is the device list's
 * search; the bars stay relative to the whole house.
 *
 * This phone and the owner's phones are left out, as in the device list
 * (isHidden): their sheet is not one to block from (#113).
 */
export function usageRows(devices: Device[], usage: Usage[], query: string, known: KnownDevice[] = []): UsageRow[] {
  const hidden = new Set(devices.filter(isHidden).map((d) => norm(d.MAC)));
  // The first that gives a name wins, per field: the household's name may
  // come from one source and the box's from another.
  const others = new Map<string, Device>();
  for (const k of known) {
    const cur = others.get(norm(k.mac)) ?? unlisted(k.mac);
    others.set(norm(k.mac), {
      ...cur,
      CustomName: cur.CustomName || k.CustomName?.trim() || '',
      Hostname: cur.Hostname || k.Hostname?.trim() || '',
    });
  }
  const byMac = new Map<string, UsageRow>();
  for (const d of devices) {
    if (hidden.has(norm(d.MAC))) continue;
    byMac.set(norm(d.MAC), { mac: d.MAC, name: displayName(d), device: d, bytes: 0, sent: 0, received: 0, share: 0, bare: false });
  }
  const away = new Map<string, Device>();
  for (const u of usage) {
    if (hidden.has(norm(u.mac))) continue;
    let row = byMac.get(norm(u.mac));
    if (!row) {
      const d = others.get(norm(u.mac)) ?? unlisted(u.mac);
      away.set(norm(u.mac), d);
      const name = displayName(d);
      // Only its MAC tells it apart: the title says « Appareil sans nom ».
      const bare = name === displayName(unlisted(u.mac));
      row = { mac: u.mac, name, bytes: 0, sent: 0, received: 0, share: 0, bare };
    }
    row.bytes += u.bytes;
    row.sent += u.sent ?? 0;
    row.received += u.received ?? 0;
    if (u.split_since && (!row.splitSince || u.split_since > row.splitSince)) row.splitSince = u.split_since;
    byMac.set(norm(u.mac), row);
  }
  const rows = [...byMac.values()];
  const top = Math.max(0, ...rows.map((r) => r.bytes));
  for (const r of rows) r.share = top > 0 ? r.bytes / top : 0;
  const match = (r: UsageRow) => matchesDevice(r.device ?? away.get(norm(r.mac)) ?? unlisted(r.mac), query);
  return rows.filter(match).sort((a, b) => b.bytes - a.bytes || a.name.localeCompare(b.name, 'fr'));
}

/** A device known by its MAC alone, and what `known` adds to it. */
function unlisted(mac: string): Device {
  return {
    ID: mac,
    MAC: mac,
    IP: '',
    Hostname: '',
    CustomName: '',
    Vendor: '',
    SSID: '',
    FirstSeen: '',
    LastSeen: '',
    Connected: false,
    Blocked: false,
    NewlySeen: false,
  };
}

/**
 * What the line under a device says of its direction (#149): sent and
 * received alone when they cover its whole figure; else what they cover,
 * « dont … depuis le 22/11 » (the direction is only kept since then, and
 * figures from older backups have none); nothing when none is known.
 */
export type SplitLine =
  | { kind: 'all'; sent: number; received: number }
  | { kind: 'part'; sent: number; received: number; since?: string }
  | { kind: 'none' };

export function splitLine(r: Pick<UsageRow, 'bytes' | 'sent' | 'received' | 'splitSince'>): SplitLine {
  if (r.bytes <= 0 || r.sent + r.received <= 0) return { kind: 'none' };
  if (r.sent + r.received >= r.bytes) return { kind: 'all', sent: r.sent, received: r.received };
  return { kind: 'part', sent: r.sent, received: r.received, since: r.splitSince ? dayMonth(r.splitSince) : undefined };
}

/** "2026-11-22" → "22/11". */
export function dayMonth(day: string): string {
  const [, m, d] = day.split('-');
  return d && m ? `${d}/${m}` : day;
}

/**
 * Who measured the figures shown (#149), for « Compté quand Kergui tourne »:
 * this phone alone, this phone and the relay (another Kergui's figures
 * count: the relay's, the hub's backup), or the relay alone (its answer, not
 * merged with this phone's).
 */
export type MeasuredBy = 'phone' | 'both' | 'relay';

export function measuredBy(usage: Usage[], relayOnly = false): MeasuredBy {
  if (relayOnly) return 'relay';
  return usage.some((u) => u.others && u.bytes > 0) ? 'both' : 'phone';
}

/** The house's total for the month. */
export function totalBytes(usage: Usage[]): number {
  return usage.reduce((n, u) => n + u.bytes, 0);
}

/**
 * Wraps a sampling call so that it reaches the box at most once per gap (the
 * device list and the Conso tab both refresh, and the box keeps one admin
 * session). Resolves true when a sample was recorded; a failure resolves
 * false and does not hold the next attempt back.
 */
export function createSampler(sample: () => Promise<unknown>, gapMs: number, now: () => number = () => Date.now()) {
  let last = Number.NEGATIVE_INFINITY;
  return async (): Promise<boolean> => {
    const t = now();
    if (t - last < gapMs) return false;
    last = t;
    try {
      await sample();
      return true;
    } catch {
      last = Number.NEGATIVE_INFINITY;
      return false;
    }
  };
}

/**
 * How far back the month selector goes: the core keeps the daily figures 13
 * months, this one and the 12 before it (domain.UsageRetentionMonths).
 */
export const OLDEST_MONTHS_BACK = 12;

/** How many months the device sheet's curve shows. */
export const CURVE_MONTHS = 6;

/** The month of a date, "YYYY-MM", in the phone's time zone. */
export function periodOf(d: Date): string {
  return `${d.getFullYear()}-${String(d.getMonth() + 1).padStart(2, '0')}`;
}

/** The month `delta` months after `period` (before, when negative). */
export function shiftPeriod(period: string, delta: number): string {
  const [y, m] = period.split('-').map(Number);
  return periodOf(new Date(y, m - 1 + delta, 1));
}

const MONTHS = ['janvier', 'février', 'mars', 'avril', 'mai', 'juin', 'juillet', 'août', 'septembre', 'octobre', 'novembre', 'décembre'];
const SHORT = ['janv.', 'févr.', 'mars', 'avr.', 'mai', 'juin', 'juil.', 'août', 'sept.', 'oct.', 'nov.', 'déc.'];

const monthIndex = (period: string) => Number(period.split('-')[1]) - 1;

/** "octobre 2026". */
export function monthLabel(period: string): string {
  return `${MONTHS[monthIndex(period)] ?? period} ${period.split('-')[0]}`;
}

/** "oct.", under a bar of the curve. */
export function shortMonth(period: string): string {
  return SHORT[monthIndex(period)] ?? period;
}

/** One month of a device's curve. share is its height, 0..1. */
export type CurveBar = { period: string; bytes: number; share: number };

/** The device's months as bars, relative to its busiest month. */
export function curveBars(history: Usage[]): CurveBar[] {
  const top = Math.max(0, ...history.map((u) => u.bytes));
  return history.map((u) => ({ period: u.period, bytes: u.bytes, share: top > 0 ? u.bytes / top : 0 }));
}
