import * as SecureStore from 'expo-secure-store';

import { RemoteCommandError, RemoteTrustError, remoteCore, type RemoteRelay, type VerifiedResult } from '../core/remote';
import type { Device, DeviceLabel, Usage, WiFiLockStatus, WiFiSSID, WiFiSSIDChange } from '../core/types';
import { t } from '../i18n';
import { useAccount } from '../licensing/account';
import { HubError, type HubBundle, type HubCommand, type HubRelayStatus } from '../licensing/api';
import { config } from '../licensing/config';
import { hub } from '../licensing/hub';
import { withHousehold } from '../licensing/household';
import { renewDue } from './delegations';

// Remote mode (issue #46, RFC-005 design rule 1). A phone signed in to a
// household whose owner-signed bundle names a relay goes through the hub for
// the device list and for block / unblock. The hub only carries; the Go core
// verifies the relay's signature over every list and every result
// (src/core/remote.ts).
//
// « Proprio prioritaire » (#94): the owner's phone at home, on the box's own
// network, talks to the box directly instead (features/atHome.ts,
// useRemoteMode). The box keeps one admin session; the owner's wins, and the
// relay yields to it without going offline ("paused"), until the owner
// leaves or a command the owner signs reaches it through the hub. A member's
// phone always goes through the relay.
//
// Away from home, when the hub or the relay cannot be reached, the app says
// so. It never falls back to logging in to the box itself: from outside the
// box cannot be reached anyway, and the household is told why.

/** The household this phone reaches through its relay. */
export type RemoteHousehold = {
  tenantId: string;
  /** The hub's bundle, the one the core checked; null when the hub could not be reached. */
  bundle: HubBundle | null;
  relays: RemoteRelay[];
  /**
   * Set on a member's phone (issue #47): its commands are signed with its
   * own key, under the owner's delegation. Absent on the owner's phone.
   */
  member?: { control: boolean; ownerOnly: boolean };
  /** Why there is no bundle. */
  error?: unknown;
};

export { RemoteCommandError };

/** What the Devices tab shows in remote mode. */
export type RemoteDevices = {
  devices: Device[];
  /** When the relay read the box; null before it ever pushed a list. */
  asOf: string | null;
  relay: HubRelayStatus;
  /** The relay that signed the list; null before any relay pushed one. */
  agentId?: string | null;
};

/** A list older than this is shown as possibly out of date (the relay pushes every minute). */
export const STALE_AFTER_S = 180;

/** How old the relay's list is, and whether to warn about it. */
export function freshness(asOf: string | null, nowMs: number): { ageS: number | null; stale: boolean } {
  if (!asOf) return { ageS: null, stale: true };
  const at = Date.parse(asOf);
  if (Number.isNaN(at)) return { ageS: null, stale: true };
  const ageS = Math.max(0, Math.round((nowMs - at) / 1000));
  return { ageS, stale: ageS > STALE_AFTER_S };
}

// Where the household's remote mode is remembered, so a hub that cannot be
// reached at start-up does not turn the phone back into a second session.
const REMEMBER_KEY = 'kergui.remote.tenant';

async function remember(tenantId: string | null) {
  try {
    if (tenantId) await SecureStore.setItemAsync(REMEMBER_KEY, tenantId);
    else await SecureStore.deleteItemAsync(REMEMBER_KEY);
  } catch {
    // A keystore that fails: the next detection decides again.
  }
}

async function remembered(): Promise<string | null> {
  try {
    return await SecureStore.getItemAsync(REMEMBER_KEY);
  } catch {
    return null;
  }
}

/**
 * The household this phone goes through the hub for, or null for local mode:
 * no hub in this build, not signed in, no bundle, a bundle that neither this
 * phone's owner key signed nor delegates its member key (issue #47), or no
 * relay in it. On the owner's phone it also renews the members' delegations
 * that end within a week. A hub that cannot be reached keeps the last answer.
 */
export async function detectRemote(): Promise<RemoteHousehold | null> {
  if (!config.hubUrl || !useAccount.getState().account) return null;
  try {
    const found = await withHousehold(async (tok, tenantId): Promise<RemoteHousehold | null> => {
      let bundle = await hub.trustBundle(tok, tenantId);
      if (!bundle) return null;
      const mine = await remoteCore.relays(tenantId, bundle);
      if (mine.owner) {
        if (mine.delegations.length) bundle = await renewDue(tok, tenantId, bundle);
        return mine.relays.length ? { tenantId, bundle, relays: mine.relays } : null;
      }
      const m = mine.member;
      if (m?.state === 'active' && mine.relays.length) {
        return { tenantId, bundle, relays: mine.relays, member: { control: m.control, ownerOnly: mine.ownerOnly } };
      }
      return null;
    });
    await remember(found?.tenantId ?? null);
    return found;
  } catch (e) {
    // The hub cannot be reached, or answered what the core would not
    // believe: a phone that was in remote mode stays in it and shows why,
    // rather than logging in to the box beside the relay.
    const tenantId = await remembered();
    if (tenantId) return { tenantId, bundle: null, relays: [], error: e };
    if (e instanceof HubError && (e.offline || e.status >= 500)) return null;
    throw e;
  }
}

/** The hub could not be reached when remote mode was decided: nothing can be verified. */
function needBundle(h: RemoteHousehold): HubBundle {
  if (!h.bundle) throw h.error ?? new HubError(0, 'NETWORK', 'the hub could not be reached');
  return h.bundle;
}

/** The device list the relay signed, with its as_of and the relay's state. */
export async function remoteDevices(h: RemoteHousehold): Promise<RemoteDevices> {
  const bundle = needBundle(h);
  return withHousehold(async (tok, tenantId) => {
    const [served, relay] = await Promise.all([hub.routerDevices(tok, tenantId), hub.relayStatus(tok, tenantId)]);
    if (!served) return { devices: [], asOf: null, relay, agentId: null };
    const v = await remoteCore.devices(tenantId, bundle, served.snapshot);
    return { devices: v.devices, asOf: v.asOf, relay, agentId: v.agentId };
  });
}

/** The screens that open on the relay's snapshot through the hub (#151), besides the device list. */
export type SnapshotKind = 'ssids' | 'wifi_lock' | 'wifi_blocked' | 'usage';

/**
 * The relay's last snapshot of one screen, through the hub, once the core
 * has checked the relay's signature over it (#151): body is the box's
 * answer as the relay read it, null when the box cannot serve it. null when
 * there is none to open: none pushed yet, a hub older than #151, or one the
 * core would not believe (the command, verified too, then answers).
 */
export async function remoteSnapshot(h: RemoteHousehold, kind: SnapshotKind): Promise<{ body: unknown; asOf: string } | null> {
  const bundle = needBundle(h);
  return withHousehold(async (tok, tenantId) => {
    const served = await hub.routerSnapshot(tok, tenantId, kind);
    if (!served) return null;
    try {
      const v = await remoteCore.snapshot(tenantId, bundle, kind, served.snapshot);
      return { body: v.body, asOf: v.asOf };
    } catch (e) {
      if (e instanceof RemoteTrustError) return null;
      throw e;
    }
  });
}

export type CommandOptions = {
  /** The box serial the app kept (useEntitlement's boxId): the gate's box. */
  boxId: string;
  pollMs?: number;
  /**
   * Household data, not box work (#95: the names): sent while the relay is
   * paused for the owner at home, by a member too.
   */
  whilePaused?: boolean;
  now?: () => number;
  sleep?: (ms: number) => Promise<void>;
};

const defaultSleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

/**
 * Blocks or unblocks a device through the relay: refused up front when the
 * relay is not heard (nothing is queued for nobody), signed in the core with
 * the owner's key (a member's own key, under its delegation) after its
 * paid-action gate, carried by the hub, followed
 * until the relay answers or the command expires, and believed only once the
 * core has checked the relay's signature over the answer.
 */
export async function remoteSetBlocked(h: RemoteHousehold, mac: string, blocked: boolean, opts: CommandOptions): Promise<VerifiedResult> {
  const bundle = needBundle(h);
  if (h.member && !h.member.control) throw new RemoteCommandError(h.member.ownerOnly ? 'owner_only' : 'not_delegated');
  return withHousehold(async (tok, tenantId) => {
    await requireRelay(tok, tenantId, !!h.member);
    const action = blocked ? 'block' : 'unblock';
    const signed = h.member
      ? await remoteCore.signMember(tenantId, bundle, mac, action, opts.boxId)
      : await remoteCore.sign(tenantId, mac, action, opts.boxId);
    const cmd = await carried(tok, tenantId, signed.cmdId, signed.expiresAt, opts, () =>
      hub.deviceCommand(tok, tenantId, signed.mac, action, { payload: signed.payload, sig: signed.sig }),
    );
    return follow(tok, tenantId, bundle, signed.cmdId, signed.expiresAt, cmd, opts);
  });
}

/**
 * Refuses up front when the hub does not hear the relay: nothing is queued for
 * nobody. A paused relay (#94) runs the owner's command, which takes the box
 * back; a member's waits until the owner has left home.
 */
async function requireRelay(tok: string, tenantId: string, member: boolean, whilePaused = false): Promise<HubRelayStatus> {
  const relay = await hub.relayStatus(tok, tenantId);
  if (relay.state === 'none') throw new RemoteCommandError('relay_none');
  if (relay.state === 'offline') throw new RemoteCommandError('relay_offline', relay.lastSeenAt);
  if (relay.state === 'paused' && member && !whilePaused) throw new RemoteCommandError('relay_paused');
  return relay;
}

/**
 * Posts a signed command once (#157). A POST cut after it left (the network
 * dropped, the phone's own timeout, a gateway's 502 / 504) is no failure:
 * the command may be on the hub, applied even. Its id was signed in the core
 * before it left, and the hub keeps a command under that id (a second POST
 * of it would be the same row), so the app looks for it there, by the long
 * poll, instead of posting it again. A hub that does not have it (404) never
 * got it: the POST's own error stands, nothing was applied.
 */
async function carried(
  tok: string,
  tenantId: string,
  cmdId: string,
  expiresAt: string,
  opts: CommandOptions,
  post: () => Promise<HubCommand>,
): Promise<HubCommand> {
  try {
    return await post();
  } catch (e) {
    if (!(e instanceof HubError && (e.code === 'NETWORK' || e.status === 502 || e.status === 504))) throw e;
    try {
      return await hub.command(tok, tenantId, cmdId, { waitS: longPollWaitS(Date.parse(expiresAt), opts.now ?? Date.now) });
    } catch (again) {
      if (again instanceof HubError && again.status === 404) throw e;
      // A gateway that cuts the long poll: followed by the plain poll, as in
      // answered, never posted again.
      if (again instanceof HubError && (again.status === 502 || again.status === 504)) return { commandId: cmdId, status: 'queued' };
      throw again;
    }
  }
}

/** The long poll's wait: LONG_POLL_S, never longer than the command has left to live. */
function longPollWaitS(deadline: number, now: () => number): number {
  return Math.max(1, Math.min(LONG_POLL_S, Math.ceil((deadline - now()) / 1000)));
}

/**
 * Follows a queued command until the relay answers or it expires, and
 * believes the answer only once the core has checked the relay's signature.
 */
async function follow(
  tok: string,
  tenantId: string,
  bundle: HubBundle,
  cmdId: string,
  expiresAt: string,
  first: HubCommand,
  opts: CommandOptions,
): Promise<VerifiedResult> {
  return judge(await answered(tok, tenantId, bundle, cmdId, expiresAt, first, opts));
}

/**
 * How long the hub is asked to hold GET router/commands/{id} for the relay's
 * answer (#153): the relay's own long poll, which the proxy in front of the
 * hub already lets through.
 */
export const LONG_POLL_S = 25;

/**
 * Waits for the relay's answer to a queued command, believed once its
 * signature checks.
 *
 * The hub is asked to wait for it (#153): one request per command, answered
 * the moment the relay's result is in. A hub that does not say it waited
 * (`waited`, older than #153), or a gateway that cuts the long request, is
 * polled every pollMs instead, as before.
 */
async function answered(
  tok: string,
  tenantId: string,
  bundle: HubBundle,
  cmdId: string,
  expiresAt: string,
  first: HubCommand,
  opts: CommandOptions,
): Promise<VerifiedResult> {
  const now = opts.now ?? Date.now;
  const sleep = opts.sleep ?? defaultSleep;
  const pollMs = opts.pollMs ?? 1500;
  const deadline = Date.parse(expiresAt);
  let longPoll = true;
  let cmd = first;
  while (cmd.status !== 'done') {
    // The hub marks it expired within half a minute; the phone's own clock
    // does not wait for that.
    if (cmd.status === 'expired' || now() > deadline) throw new RemoteCommandError('expired');
    if (longPoll) {
      // Never longer than the command has left to live.
      const waitS = longPollWaitS(deadline, now);
      try {
        cmd = await hub.command(tok, tenantId, cmdId, { waitS });
      } catch (e) {
        // A gateway that gives up on a long request first: poll instead.
        if (!(e instanceof HubError && (e.status === 502 || e.status === 504))) throw e;
        longPoll = false;
        continue;
      }
      if (cmd.waited !== true) longPoll = false;
      continue;
    }
    await sleep(pollMs);
    cmd = await hub.command(tok, tenantId, cmdId);
  }
  return remoteCore.verify(tenantId, cmdId, bundle, cmd.result);
}

/** What the relay's verified answer means: the answer, or why the command did not happen. */
function judge(res: VerifiedResult): VerifiedResult {
  if (res.status === 501) throw new RemoteCommandError('unverified');
  if (res.status === 403) throw new RemoteCommandError('refused');
  // The relay paused for the owner at home in the meantime (#94).
  if (res.status === 503 && (res.body as { code?: unknown } | undefined)?.code === 'owner_at_home') {
    throw new RemoteCommandError('relay_paused');
  }
  // The relay's core refused to cut its own phone off the box (#113).
  const refusal = res.body as { code?: unknown; reason?: unknown } | undefined;
  if (res.status === 409 && refusal?.code === 'self_lockout') {
    throw new RemoteCommandError('self_lockout', undefined, res.status, typeof refusal.reason === 'string' ? refusal.reason : undefined);
  }
  if (res.status >= 400) throw new RemoteCommandError('box', undefined, res.status);
  return res;
}

/**
 * Any request of the relay's allow-list (issue #50): signed in the core
 * after its paid-action gate, carried by POST router/commands, believed once
 * the relay's signature checks. A read needs only a view delegation on a
 * member's phone; a write needs control.
 */
export async function remoteRequest(
  h: RemoteHousehold,
  method: 'GET' | 'POST' | 'PATCH',
  path: string,
  body: unknown,
  opts: CommandOptions,
): Promise<VerifiedResult> {
  if (method === 'GET' && body === undefined && LOT_READS.has(path)) return readInLot(h, path, opts);
  return sendOne(h, method, path, body, opts);
}

/** One signed command for one request. */
async function sendOne(
  h: RemoteHousehold,
  method: 'GET' | 'POST' | 'PATCH',
  path: string,
  body: unknown,
  opts: CommandOptions,
): Promise<VerifiedResult> {
  const bundle = needBundle(h);
  if (method !== 'GET' && h.member && !h.member.control) throw new RemoteCommandError(h.member.ownerOnly ? 'owner_only' : 'not_delegated');
  return withHousehold(async (tok, tenantId) => {
    await requireRelay(tok, tenantId, !!h.member, opts.whilePaused);
    const signed = await remoteCore.request(tenantId, bundle, method, path, body, opts.boxId);
    const cmd = await carried(tok, tenantId, signed.cmdId, signed.expiresAt, opts, () =>
      hub.routerCommand(tok, tenantId, { payload: signed.payload, sig: signed.sig, body: signed.body }),
    );
    return follow(tok, tenantId, bundle, signed.cmdId, signed.expiresAt, cmd, opts);
  });
}

// A lot of reads (#152). Through the relay each read was one signed
// command: it woke the relay's long poll, took the box, and was followed on
// its own (the hub polled every 1.5 s). The reads of one refresh that start
// within READ_LOT_WINDOW_MS of each other now leave as one command, GET
// /api/batch, which the relay runs on its single box session and answers
// in one signed result; the core checks that signature once and hands each
// read its own answer (status, body, servedFrom / asOf), judged as if it had
// been sent alone. Writes are never in a lot. A read alone goes alone. A hub
// or a relay that does not know the lot (older than #152): the lot's reads
// are sent one by one, and the household's next reads too for a while.

/** How long a read waits for the others of its refresh. */
export const READ_LOT_WINDOW_MS = 100;

/** The reads a lot may hold: those the core signs for the relay (mobilecore remoteReads). */
const LOT_READS = new Set(['/api/devices', '/api/wifi/ssids', '/api/wifi/blocked', '/api/usage']);

/** After a hub or a relay that did not know the lot, how long reads go alone before trying again. */
const NO_LOT_FOR_MS = 10 * 60_000;

type LotRead = { path: string; done: Promise<VerifiedResult>; resolve: (r: VerifiedResult) => void; reject: (e: unknown) => void };
type OpenLot = { h: RemoteHousehold; opts: CommandOptions; reads: LotRead[]; timer?: ReturnType<typeof setTimeout> };

// The lot open for each household as remote mode found it: the screens of
// one session share that object, a household found again gets a new one.
const openLots = new Map<RemoteHousehold, OpenLot>();
const noLotUntil = new Map<string, number>();

/** Forgets the lots on their way, unsent, and what was learnt of the hub and the relay (tests). */
export function forgetReadLots() {
  for (const lot of openLots.values()) clearTimeout(lot.timer);
  openLots.clear();
  noLotUntil.clear();
}

/** The hub or the relay does not know the lot: send its reads alone. */
class NoLot extends Error {}

function readInLot(h: RemoteHousehold, path: string, opts: CommandOptions): Promise<VerifiedResult> {
  if ((noLotUntil.get(h.tenantId) ?? 0) > Date.now()) return sendOne(h, 'GET', path, undefined, opts);
  let lot = openLots.get(h);
  if (!lot) {
    const opened: OpenLot = { h, opts, reads: [] };
    lot = opened;
    openLots.set(h, opened);
    opened.timer = setTimeout(() => {
      if (openLots.get(h) === opened) openLots.delete(h);
      void sendLot(opened);
    }, READ_LOT_WINDOW_MS);
  }
  // The same read twice in a window is asked once.
  const same = lot.reads.find((r) => r.path === path);
  if (same) return same.done;
  let resolve!: (r: VerifiedResult) => void;
  let reject!: (e: unknown) => void;
  const done = new Promise<VerifiedResult>((ok, ko) => {
    resolve = ok;
    reject = ko;
  });
  lot.reads.push({ path, done, resolve, reject });
  return done;
}

async function sendLot(lot: OpenLot) {
  const { h, opts, reads } = lot;
  const alone = () => {
    for (const r of reads) sendOne(h, 'GET', r.path, undefined, opts).then(r.resolve, r.reject);
  };
  if (reads.length === 1) return alone();
  let res: VerifiedResult;
  try {
    res = await askLot(h, reads.map((r) => r.path), opts);
  } catch (e) {
    if (e instanceof NoLot) {
      noLotUntil.set(h.tenantId, Date.now() + NO_LOT_FOR_MS);
      return alone();
    }
    for (const r of reads) r.reject(e);
    return;
  }
  for (const r of reads) {
    const one = res.reads?.find((x) => x.path === r.path);
    if (!one) {
      r.reject(new RemoteTrustError(`the relay's lot has no answer for ${r.path}`));
      continue;
    }
    const v: VerifiedResult = { agentId: res.agentId, status: one.status, body: one.body, executedAt: res.executedAt };
    if (one.servedFrom) v.servedFrom = one.servedFrom;
    if (one.asOf) v.asOf = one.asOf;
    try {
      r.resolve(judge(v));
    } catch (e) {
      r.reject(e);
    }
  }
}

/** Sends one lot and returns the relay's verified answer, its reads in it; NoLot when the hub or the relay does not know it. */
async function askLot(h: RemoteHousehold, paths: string[], opts: CommandOptions): Promise<VerifiedResult> {
  const bundle = needBundle(h);
  return withHousehold(async (tok, tenantId) => {
    await requireRelay(tok, tenantId, !!h.member);
    const body = { reads: paths.map((path) => ({ method: 'GET', path })) };
    const signed = await remoteCore.request(tenantId, bundle, 'GET', '/api/batch', body, opts.boxId);
    let cmd: HubCommand;
    try {
      cmd = await carried(tok, tenantId, signed.cmdId, signed.expiresAt, opts, () =>
        hub.routerCommand(tok, tenantId, { payload: signed.payload, sig: signed.sig, body: signed.body }),
      );
    } catch (e) {
      // A hub older than #152 refuses to carry it.
      if (e instanceof HubError && e.status === 403) throw new NoLot();
      throw e;
    }
    const res = await answered(tok, tenantId, bundle, signed.cmdId, signed.expiresAt, cmd, opts);
    if (res.reads) return res;
    // A relay older than #152: the lot is not on its allow-list.
    const refusal = res.body as { error?: unknown; code?: unknown } | undefined;
    if (res.status === 403 && refusal?.code === undefined && typeof refusal?.error === 'string' && refusal.error.includes('/api/batch')) {
      throw new NoLot();
    }
    // A refusal of the whole lot (the owner at home for a member's phone, a
    // revoked key…) is each read's.
    judge(res);
    throw new NoLot();
  });
}

/**
 * Sends names and notes to the relay (#95), signed like any command: the
 * relay keeps each one unless it already has a later edit. Returns the MACs
 * whose label it changed.
 */
export async function remoteLabels(h: RemoteHousehold, labels: DeviceLabel[], opts: CommandOptions): Promise<string[]> {
  const r = await remoteRequest(h, 'POST', '/api/labels', { labels }, { ...opts, whilePaused: true });
  const changed = (r.body as { changed?: unknown } | undefined)?.changed;
  return Array.isArray(changed) ? changed.filter((m): m is string => typeof m === 'string') : [];
}

/** What a remote screen shows: the relay's answer, and when the relay read the box (as_of). */
export type RemoteRead<T> = { data: T; asOf: string };

/** When the relay read what it answered: its last read when it served one (#144), else just now. */
export const readAt = (r: VerifiedResult): string => r.asOf ?? r.executedAt;

/** This month's consumption per device, as the relay measured it just now. */
export async function remoteUsage(h: RemoteHousehold, opts: CommandOptions): Promise<RemoteRead<Usage[]>> {
  const r = await remoteRequest(h, 'GET', '/api/usage', undefined, opts);
  return { data: Array.isArray(r.body) ? (r.body as Usage[]) : [], asOf: readAt(r) };
}

/** The household's Wi-Fi networks, read by the relay. */
export async function remoteSSIDs(h: RemoteHousehold, opts: CommandOptions): Promise<RemoteRead<WiFiSSID[]>> {
  const r = await remoteRequest(h, 'GET', '/api/wifi/ssids', undefined, opts);
  return { data: Array.isArray(r.body) ? (r.body as WiFiSSID[]) : [], asOf: readAt(r) };
}

/**
 * The reserved Wi-Fi as the relay read it (#145), for the card to show it
 * away from home: null when the box cannot reserve its Wi-Fi (501, or a core
 * from before the route, 404). A read only: the relay refuses the writes
 * until the box model's wifi_lock_write is verified (#96).
 */
export async function remoteWiFiLock(h: RemoteHousehold, opts: CommandOptions): Promise<RemoteRead<WiFiLockStatus | null>> {
  let r: VerifiedResult;
  try {
    r = await remoteRequest(h, 'GET', '/api/wifi/lock', undefined, opts);
  } catch (e) {
    // A read is never refused as unverified: a 501 is the box that cannot.
    if (e instanceof RemoteCommandError && (e.reason === 'unverified' || (e.reason === 'box' && e.status === 404))) {
      return { data: null, asOf: new Date().toISOString() };
    }
    throw e;
  }
  const b = r.body as Partial<WiFiLockStatus> | undefined;
  if (!b || typeof b !== 'object' || typeof b.state !== 'string' || !Array.isArray(b.aps)) throw new Error('remote: not a reserved Wi-Fi state');
  return { data: b as WiFiLockStatus, asOf: readAt(r) };
}

/** Turns a network on / off or renames it; a password never goes through the relay. */
export async function remoteUpdateSSID(h: RemoteHousehold, id: string, change: WiFiSSIDChange, opts: CommandOptions): Promise<VerifiedResult> {
  if (change.password !== undefined || change.hidden !== undefined) throw new RemoteCommandError('local_only');
  return remoteRequest(h, 'PATCH', `/api/wifi/ssids/${id}`, change, opts);
}

/**
 * The Wi-Fi deny list the relay read, lower case. null when the relay refuses
 * the read: a relay from before #96 refuses it on a model whose Wi-Fi access
 * control is not validated, and a box without one answers 501.
 */
export async function remoteWiFiDenied(h: RemoteHousehold, opts: CommandOptions): Promise<string[] | null> {
  try {
    const r = await remoteRequest(h, 'GET', '/api/wifi/blocked', undefined, opts);
    return Array.isArray(r.body) ? (r.body as string[]).map((m) => m.toLowerCase()) : [];
  } catch (e) {
    if (e instanceof RemoteCommandError && (e.reason === 'unverified' || (e.reason === 'box' && e.status === 501))) return null;
    throw e;
  }
}

/** Cuts (Basic) or gives back (free) one device's Wi-Fi access through the relay. */
export function remoteSetWiFiCut(h: RemoteHousehold, mac: string, cut: boolean, opts: CommandOptions): Promise<VerifiedResult> {
  return remoteRequest(h, 'POST', `/api/devices/${mac.toLowerCase()}/${cut ? 'wifi-block' : 'wifi-unblock'}`, undefined, opts);
}

/** What a whole-house cut or restore changed. */
export type HouseResult = { cut: string[]; restored: string[]; spared: string[]; failed: string[] };

function houseResult(body: unknown): HouseResult {
  const o = (body && typeof body === 'object' ? body : {}) as Record<string, unknown>;
  const list = (k: string) => (Array.isArray(o[k]) ? (o[k] as unknown[]).filter((m): m is string => typeof m === 'string') : []);
  return { cut: list('cut'), restored: list('restored'), spared: list('spared'), failed: list('failed') };
}

// What the last whole-house cut blocked, so "Rétablir" gives back exactly
// that even after the relay restarted.
const HOUSE_CUT_KEY = 'kergui.remote.houseCut';

/** Cuts Internet for the whole house (Basic); the relay spares itself, the other relays and the protected devices. */
export async function remoteCutInternet(h: RemoteHousehold, opts: CommandOptions): Promise<HouseResult> {
  const r = houseResult((await remoteRequest(h, 'POST', '/api/internet/cut', undefined, opts)).body);
  try {
    const before: string[] = JSON.parse((await SecureStore.getItemAsync(HOUSE_CUT_KEY)) ?? '[]');
    await SecureStore.setItemAsync(HOUSE_CUT_KEY, JSON.stringify([...new Set([...before, ...r.cut])]));
  } catch {
    // The relay remembers too.
  }
  return r;
}

/** Gives Internet back to what the cut took (free). */
export async function remoteRestoreInternet(h: RemoteHousehold, opts: CommandOptions): Promise<HouseResult> {
  let macs: string[] = [];
  try {
    macs = JSON.parse((await SecureStore.getItemAsync(HOUSE_CUT_KEY)) ?? '[]');
  } catch {
    macs = [];
  }
  const r = houseResult((await remoteRequest(h, 'POST', '/api/internet/restore', macs.length ? { macs } : undefined, opts)).body);
  try {
    await SecureStore.deleteItemAsync(HOUSE_CUT_KEY);
  } catch {
    // Next restore names them again: unblocking twice is harmless.
  }
  return r;
}

/** "moins d'une minute", "5 min", "2 h": an age as the banner says it. */
export function ageWords(ageS: number): string {
  if (ageS < 60) return t('remote.age.now');
  const min = Math.floor(ageS / 60);
  if (min < 60) return t('remote.age.min', { n: min });
  const h = Math.floor(min / 60);
  return h < 48 ? t('remote.age.h', { n: h }) : t('remote.age.days', { n: Math.floor(h / 24) });
}
