import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { useEffect } from "react";

import { checkNewDevices, enforceAutoReject } from "../alerts/alerts";
import { useArrivals } from "../alerts/arrivals";
import { approvals } from "./approvals";
import { hubBackup } from "./hubBackup";
import { labelSync, onLabelsChange } from "./labels";
import { ownerDevices } from "./ownerDevices";
import { ApiError, api, core, home } from "../core/client";
import type { BlockedDevice, Device, Usage, WiFiSSID, WiFiSSIDChange } from "../core/types";
import { demoHouseTargets } from "./demoHouse";
import { sessionWatch } from "../diagnostics";
import { useAccount } from "../licensing/account";
import { config } from "../licensing/config";
import { useEntitlement } from "../licensing/entitlement";
import { createSampler, CURVE_MONTHS } from "../lib/usage";
import { useSession } from "../session/store";
import { AT_HOME_EVERY_MS, boxLinkOf, boxUnreachable, dialFailed, locate, WATCH_AWAY_MS } from "./atHome";
import { EVERY, useCatchUp } from "./cadence";
import { useHeld } from "./held";
import { useDemoRemote } from "./demoRemote";
import { lastList } from "./lastList";
import { syncRelayPolicy } from "./relayPolicy";
import { useScreenVisible } from "./visible";
import { openOnSnapshot, refreshFromBox } from "./relaySnapshot";
import {
  detectRemote,
  remoteCutInternet,
  remoteRequest,
  remoteDevices,
  remoteRestoreInternet,
  remoteSetBlocked,
  remoteSetWiFiCut,
  remoteSSIDs,
  remoteUpdateSSID,
  remoteUsage,
  remoteWiFiDenied,
  type HouseResult,
  type RemoteDevices,
  type RemoteHousehold,
  type SnapshotKind,
} from "./remote";

/** The gate's box for a command the core signs for the relay. */
const remoteOpts = () => ({ boxId: useEntitlement.getState().boxId ?? "" });

// Router writes are never optimistic: the core rereads the box after each
// write, so the lists are refetched from it.

export const keys = {
  devices: ["devices"] as const,
  ssids: ["wifi", "ssids"] as const,
  wifiDenied: ["wifi", "denied"] as const,
  blocked: ["blocked"] as const,
  labels: ["labels"] as const,
  journal: ["journal"] as const,
  autoReject: ["autoReject"] as const,
  usage: ["usage", "current"] as const,
  usageMonth: (period: string) => ["usage", "month", period] as const,
  deviceUsage: (mac: string) => ["usage", "device", mac.toLowerCase()] as const,
  remote: ["remote", "mode"] as const,
  atHome: ["remote", "atHome"] as const,
  demoListFull: ["demo", "listFull"] as const,
};

// Remote mode (#46): set once the household's relay is known, so what still
// reads the box on its own (the usage sampler, auto-reject) leaves it to the
// relay rather than opening a second admin session.
let remoteActive = false;

// Names taken from the relay (#95) belong in this phone's backup too.
onLabelsChange(() => hubBackup.changed());

/** What useRemoteMode answers. */
export type RemoteMode = {
  /** The household to go through the relay for now; null: talk to the box directly. */
  data: RemoteHousehold | null;
  decided: boolean;
  error: unknown;
  /** The household's relay, at home too (the whole-house cut goes through it). */
  household: RemoteHousehold | null;
  /** The owner's phone is at home, on the box's network: it talks to the box itself (#94). */
  atHome: boolean;
};

/**
 * The household this phone reaches through its relay, or null for local
 * mode (no hub, not signed in, no relay, the demo). Decided by the core from
 * the bundle the owner's key signed, and, on the owner's phone, by where the
 * phone is (#94, « proprio prioritaire »): at home it talks to the box
 * directly and the relay yields; away it goes through the relay. A member's
 * phone has no box password: it always goes through the relay.
 */
export function useRemoteMode(): RemoteMode {
  const qc = useQueryClient();
  const demo = useSession((s) => s.session?.mode === "demo");
  const routerUrl = useSession((s) => (s.session?.mode === "router" ? s.session.routerUrl : ""));
  const accountId = useAccount((s) => s.account?.accountId ?? "");
  // Without a hub, an account or with the demo there is nothing to ask:
  // local mode at once, and the local screens lose no time to it.
  const possible = !demo && !!config.hubUrl && !!accountId;
  const q = useQuery({
    queryKey: [...keys.remote, accountId],
    queryFn: detectRemote,
    enabled: possible,
    staleTime: 60_000,
    refetchInterval: 5 * 60_000,
  });
  const household = possible ? (q.data ?? null) : null;
  const canGoDirect = !!household && !household.member && !!routerUrl;
  // Asked again every 5 s and on every return to the app: walking out of
  // the Wi-Fi or back in switches the mode within a refresh or two. A probe
  // that has not answered yet keeps the last answer, so the screens do not
  // flicker between the two. Back home after the box was gone, everything
  // is read again from it at once (#136), not at the next refresh. One miss
  // alone asks again, and a read of the box under 20 s old outweighs a miss
  // (#143): the list is read again then, so a phone that did leave finds out
  // from the box.
  const home = useQuery({
    queryKey: [...keys.atHome, routerUrl],
    queryFn: async ({ signal }) => {
      const at = await locate(boxLinkOf(qc), { signal });
      // The Android watch leaves the box alone while the phone is away (#150).
      core.watchAway(at.home ? 0 : Date.now() + WATCH_AWAY_MS);
      if (at.back) void rereadBox(qc);
      else if (at.excused) void qc.invalidateQueries({ queryKey: keys.devices }, { cancelRefetch: false });
      return at.home;
    },
    enabled: canGoDirect,
    staleTime: AT_HOME_EVERY_MS - 1000,
    refetchInterval: AT_HOME_EVERY_MS,
    retry: false,
  });
  const atHome = canGoDirect && home.data === true;
  const data = atHome ? null : household;
  useEffect(() => {
    remoteActive = !!data;
  }, [data]);
  if (!possible) return { data: null, decided: true, error: null, household: null, atHome: false };
  const decided = (q.isSuccess || q.isError) && (!canGoDirect || home.isFetched);
  return { data, decided, error: q.error, household, atHome };
}

/**
 * A local read that cannot reach the box may mean the phone just left home:
 * ask again where it is at once, so the next refresh goes through the relay
 * instead of showing the error again; meanwhile the other local reads are
 * not even tried (features/atHome.ts, BoxLink), each would wait as long.
 * One that reached the box says the phone is at home, whatever a late probe
 * says (#143). `reachesBox` false: what it answers may come from the core
 * alone, it proves nothing.
 */
export async function readBox<T>(qc: QueryClient, read: () => Promise<T>, reachesBox = true): Promise<T> {
  const link = boxLinkOf(qc);
  if (link.skip()) throw link.skipped();
  // A probe already on its way is not started over (#143 exit): each read
  // that failed used to cancel it, and leaving waited for the last of them.
  const ask = () => void qc.invalidateQueries({ queryKey: keys.atHome }, { cancelRefetch: false });
  try {
    const got = await read();
    if (reachesBox) {
      // The error reports (#175): the session at home holds.
      sessionWatch.reached();
      if (link.reached()) ask();
    }
    return got;
  } catch (e) {
    if (boxUnreachable(e)) {
      link.gone(dialFailed(e));
      ask();
    }
    // A saved password refused, or the box gone three reads in a row on
    // Wi-Fi, is reported (#175); the relay's path never comes here.
    sessionWatch.failed(e);
    throw e;
  }
}
const local = readBox;

/** Everything read from the box, read again now: the phone is back home (#136). */
function rereadBox(qc: QueryClient) {
  // In one call to the core (#154).
  home.arm();
  // A read already on its way is not started over.
  const now = { cancelRefetch: false };
  return Promise.all(
    [keys.devices, keys.usage, ["wifi"] as const, keys.blocked].map((queryKey) => qc.invalidateQueries({ queryKey }, now)),
  );
}

// When the owner's phone leaves home, the relay may still be paused for it
// (#94): a command it signs takes the box back at once, rather than leaving
// the relay's list as old as the moment the owner came home. A read, at most
// once a minute.
let lastNudge = 0;
function nudgePausedRelay(h: RemoteHousehold, relayState: string) {
  if (relayState !== "paused" || h.member || Date.now() - lastNudge < 60_000) return;
  lastNudge = Date.now();
  void remoteRequest(h, "GET", "/api/devices", undefined, remoteOpts()).catch(() => undefined);
}

/** The Devices tab's data: the list, and in remote mode its as_of and the relay's state. */
export type DevicesView = { devices: Device[]; remote: Omit<RemoteDevices, "devices"> | null };

// Consumption is measured by the phone itself (#155): the Android watch
// samples the box's counters at each of its rounds; the open app, where the
// watch does not, on one timer (features/usageSampling.ts), and a
// pull-to-refresh of Conso. Never with a refresh of a list: on 2026-11-29 it
// left 7 times in one minute with the device list. At most every 10 s since
// the box keeps one admin session.
// false once the box answered that it has no counters (501); null until a
// sample says (the timer takes one at the start for it, watch or not).
let usageMeasurable: boolean | null = null;

/** Whether the box has byte counters, as the last sample said; null: no sample yet. */
export function usageMeasurability(): boolean | null {
  return usageMeasurable;
}

// When the relay last sampled the box, as its answer for the month says
// (its asOf): a phone back home within the minute leaves it (#139). At home
// the relay yields the box to the owner (#94) and samples nothing.
let relaySampledAt = 0;

/** The relay sampled the box at asOf (its usage snapshot or command, #151). */
export function noteRelaySampled(asOf: string | null | undefined) {
  const at = Date.parse(asOf ?? "");
  if (Number.isFinite(at) && at > relaySampledAt) relaySampledAt = at;
}

/** Whether the relay sampled the box less than ms ago. */
export function relaySampledWithin(ms: number): boolean {
  return Date.now() - relaySampledAt < ms;
}

export const sampleUsage = createSampler(async () => {
  if (remoteActive) return;
  try {
    await api.sampleUsage();
    usageMeasurable = true;
  } catch (e) {
    if (e instanceof ApiError && e.notSupported) usageMeasurable = false;
    throw e;
  }
}, 10_000);

/**
 * Marks the approved devices (#58) with the household's list: the core marks
 * its own, a list from the relay has none.
 */
function markApproved(devices: Device[], approved: Set<string> | null): Device[] {
  if (!approved) return devices;
  return devices.map((d) => ({ ...d, Approved: approved.has(d.MAC.toLowerCase()) || !!d.Approved }));
}

async function localDevices(): Promise<DevicesView> {
  const demo = useSession.getState().session?.mode === "demo";
  // The household's approvals first (the hub's, when signed in), so the
  // list and the alerts agree with the other phones. Best effort.
  const approved = await approvals.sync().catch(() => null);
  // The owner's phones (#87), so the core marks them Owner. Best effort.
  await ownerDevices.sync().catch(() => undefined);
  const devices = markApproved(await api.devices(), approved);
  // Reading the list may have approved devices (the owner rule: the ones
  // already there, the ones there for 15 min): they go to the hub now, not at
  // the next read, which may come only once the phone is away (#141).
  // Cheap when there is nothing to send.
  void approvals.sync().catch(() => undefined);
  // On the owner's phone, the MAC the core found it under goes to the hub.
  void ownerDevices.declare(devices);
  // Best effort: an alert that cannot be raised must not hide the list,
  // nor a sample that could not be taken.
  await checkNewDevices(devices, { demo }).catch(() => 0);
  // Where the Android watch service does not run the rule (the demo,
  // iOS, alerts off), the open app does.
  await enforceAutoReject({ demo }).catch(() => 0);
  // The relay's copy of the rule (#36): an accepted device, a rule turned on
  // elsewhere in the app, a launch after a failed upload. Cheap when nothing
  // changed; never in the way of the list.
  void syncRelayPolicy({ demo });
  // The household's backup on the hub (#89): the hub's after a sign-in or
  // on an empty phone, this phone's once a day. Never in the way of the list.
  void hubBackup.tick();
  // The list for when the phone is away and has no relay (#124): names and
  // states, dated. The demo's box is not the household's.
  if (!demo) void lastList.save(devices);
  // No consumption sample here (#155): it has its own timer.
  return { devices, remote: null };
}

/**
 * The device list. In remote mode it is the list the relay signed, through
 * the hub, with its as_of; the box itself is never asked, even on its Wi-Fi.
 */
export function useDevicesView() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  const h = mode.data ?? null;
  const visible = useScreenVisible();
  const q = useQuery({
    queryKey: [...keys.devices, h ? `remote:${h.tenantId}` : "local"],
    queryFn: async (): Promise<DevicesView> => {
      if (!h) {
        const view = await local(qc, localDevices);
        // At home the owner's names still go to the relay (#95), for when
        // this phone is away and for the members. Never in the way of the list.
        void labelSync.tick(mode.household);
        return view;
      }
      // The owner's phones on the relay's list (#87): the core marks them.
      await ownerDevices.sync({ tenantId: h.tenantId }).catch(() => undefined);
      const r = await remoteDevices(h);
      nudgePausedRelay(h, r.relay.state);
      // The household's names (#95): the relay's list may not have this
      // phone's yet, nor this phone the ones given through the relay.
      const named = await labelSync
        .view(h, { agentId: r.relay.agentId ?? r.agentId ?? null, asOf: r.asOf, devices: r.devices })
        .catch(() => r.devices);
      // The owner's phone first sends what its core approved at home and
      // did not send yet (#141): the same authorisations as at home.
      const devices = markApproved(named, await approvals.sync({ remote: true, push: !h.member }).catch(() => null));
      await checkNewDevices(devices).catch(() => 0);
      return { devices, remote: { asOf: r.asOf, relay: r.relay } };
    },
    enabled: mode.decided,
    // While a screen that shows it is visible (#155), at home and through
    // the relay alike.
    refetchInterval: visible && EVERY.devices,
    refetchOnWindowFocus: visible,
    // Switching between home and away keeps the list on screen until the
    // other side answers: no blank screen, nothing lost.
    placeholderData: keepPreviousData,
  });
  useCatchUp(visible, q, EVERY.devices, mode.decided);
  const held = useHeld("devices", q);
  return {
    ...q,
    ...shownState(q, held),
    data: held.data,
    isFetching: q.isFetching || !mode.decided,
    error: shownError(q, held.data !== undefined) ?? mode.error,
    remote: h,
    household: mode.household,
  };
}

/**
 * The error a screen shows (#136). With a list on screen, only once the
 * read failed its tries again (features/retry.ts): until then the list
 * stays, and nothing is said. With nothing to show, at once: the phone is
 * away with no relay, or the box refused.
 */
function shownError(q: { error: unknown; failureReason: unknown }, shown: boolean): unknown {
  return shown ? q.error : (q.error ?? q.failureReason ?? null);
}

/**
 * heldAt: when the list shown was read, while it is not this moment's
 * answer (a switch, a refresh failing); null otherwise. pending is false as
 * soon as there is something to show.
 */
function shownState(q: { isPending: boolean; isError: boolean; failureCount: number }, held: { data: unknown; at: number; carried: boolean }) {
  const stale = held.data !== undefined && (held.carried || q.isError || q.failureCount > 0);
  return { heldAt: stale && held.at ? held.at : null, isPending: q.isPending && held.data === undefined };
}

/**
 * The box does not answer on its address (#124): the phone is not on its
 * Wi-Fi. A changed certificate is another problem, with its own words.
 */
export function boxNotThere(e: unknown): boolean {
  return e instanceof ApiError && e.status === 502 && !e.pinMismatch;
}

export function useDevices() {
  const v = useDevicesView();
  return { ...v, data: v.data?.devices };
}

/** The Conso tab's figures (#149: relayOnly when the relay's could not be merged here). */
export type UsageView = { usage: Usage[]; measurable: boolean; asOf?: string; relayOnly?: boolean };

/**
 * The current month's consumption per device (free). At home it is read
 * from the phone's core, which the sampling timer feeds (#155); a
 * pull-to-refresh samples first, so it shows what was used up to now.
 * measurable is false when the box model has no byte counters.
 */
export function useUsage() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  const h = mode.data ?? null;
  const visible = useScreenVisible();
  const usageKey = [...keys.usage, h ? `remote:${h.tenantId}` : "local"];
  const q = useQuery({
    queryKey: usageKey,
    // In remote mode (#50) the relay samples and reads the box: asOf is when.
    // Its answer goes to this phone's core, which merges it with what this
    // phone measured, day by day (#149): the same month as at home, never
    // only what the relay counted since it started. A core that cannot
    // merge it leaves the relay's figures alone on screen (relayOnly).
    // It opens on the relay's signed snapshot of the month (#151), merged
    // the same way; the command only refreshes it.
    queryFn: async (): Promise<UsageView> => {
      if (h) {
        const merged = async (usage: Usage[], asOf: string): Promise<UsageView> => {
          // The relay sampled before it read (internal/agent buildUsage).
          noteRelaySampled(asOf);
          try {
            await api.usageOthers({ usage });
            return { usage: await api.usage(), measurable: true, asOf };
          } catch {
            return { usage, measurable: true, asOf, relayOnly: true };
          }
        };
        return openOnSnapshot(qc, usageKey, h, "usage", {
          // An empty body (no counters on this box): the command says why.
          open: (body, asOf) => (Array.isArray(body) ? merged(body as Usage[], asOf) : undefined),
          command: async () => {
            const r = await remoteUsage(h, remoteOpts());
            return merged(r.data, r.asOf);
          },
          dateOf: (v) => v.asOf,
        });
      }
      // The core's figures, no box (#155): the sample has its own timer.
      // Not a proof of home.
      return local(qc, async () => ({ usage: await api.usage(), measurable: usageMeasurable ?? true }), false);
    },
    enabled: mode.decided,
    refetchInterval: visible && (h ? 60_000 : EVERY.usageRead),
    refetchOnWindowFocus: visible,
    placeholderData: keepPreviousData,
  });
  useCatchUp(visible, q, h ? 60_000 : EVERY.usageRead, mode.decided);
  // The month's figures stay on screen through a switch (#136).
  const held = useHeld("usage", q);
  // A pull-to-refresh at home samples the box first. The sampler may skip
  // it (once every 10 s): the month is read all the same.
  const sampleThenRead = async () => {
    if (!boxLinkOf(qc).skip()) await sampleUsage();
    return q.refetch();
  };
  return {
    ...q,
    ...shownState(q, held),
    data: held.data,
    error: shownError(q, held.data !== undefined),
    refetch: h ? fromBox(qc, h, "usage", q.refetch) : sampleThenRead,
  };
}

/**
 * A screen's refetch that asks the relay itself, not the hub's snapshot
 * (#151): a pull-to-refresh, a « Réessayer ». The periodic reads open the
 * snapshot.
 */
function fromBox<R>(qc: QueryClient, h: RemoteHousehold | null, kind: SnapshotKind, refetch: () => Promise<R>) {
  return () => {
    if (h) refreshFromBox(qc, kind);
    return refetch();
  };
}

/**
 * A past month's consumption per device (Max: the monthly filter). Nothing is
 * sampled for it, and it does not refresh: that month is over. Only asked
 * when enabled, so a locked screen never reaches the core.
 */
export function useUsageMonth(period: string, enabled: boolean) {
  // Past months are not on the relay's allow-list (#50): local mode only.
  const remote = !!useRemoteMode().data;
  return useQuery({
    queryKey: keys.usageMonth(period),
    queryFn: async (): Promise<UsageView> => ({
      usage: await api.usage(period),
      measurable: usageMeasurable ?? true,
    }),
    enabled: enabled && !remote,
  });
}

/** One device's last CURVE_MONTHS months, oldest first (Max: the history). */
export function useDeviceUsage(mac: string, enabled: boolean) {
  // The history is not on the relay's allow-list (#50): local mode only.
  const remote = !!useRemoteMode().data;
  return useQuery({
    queryKey: keys.deviceUsage(mac),
    queryFn: () => api.deviceUsage(mac, CURVE_MONTHS),
    enabled: enabled && !remote,
    refetchInterval: 60_000,
  });
}

/**
 * Blocks (Basic) or unblocks (free) a device. In remote mode the core signs
 * it with the owner's key, the relay runs it, and the mutation resolves only
 * once the core has checked the relay's signature over the answer: that is
 * the ✅. A relay that is not there fails it with a sentence, never with a
 * login to the box from this phone.
 */
export function useSetBlocked() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  return useMutation({
    mutationFn: async ({ mac, blocked }: { mac: string; blocked: boolean }): Promise<{ remote: boolean }> => {
      const h = mode.data;
      if (h) {
        await remoteSetBlocked(h, mac, blocked, { boxId: useEntitlement.getState().boxId ?? "" });
        return { remote: true };
      }
      await (blocked ? api.block(mac) : api.unblock(mac));
      return { remote: false };
    },
    onSettled: () =>
      Promise.all([qc.invalidateQueries({ queryKey: keys.devices }), qc.invalidateQueries({ queryKey: keys.blocked })]),
  });
}

/**
 * « Débloquer » on a blocked device that is away (RFC-007 D6, #103): frees
 * every rule the box holds for it, the firewall one and the Wi-Fi refusals,
 * known to the app or not. Local only: the away list is read from the box.
 */
export function useFreeBlocked() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (b: Pick<BlockedDevice, "mac" | "firewall" | "wifi">) => {
      if (b.firewall) await api.unblock(b.mac);
      if (b.wifi) await api.wifiUnblock(b.mac);
    },
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: keys.devices }),
        qc.invalidateQueries({ queryKey: keys.blocked }),
        qc.invalidateQueries({ queryKey: keys.wifiDenied }),
        // Given back: accepted under auto-reject.
        qc.invalidateQueries({ queryKey: keys.autoReject }),
      ]),
  });
}

/**
 * « Débloquer tous les appareils bloqués » (#115, free): frees each device
 * given, its firewall rule and its Wi-Fi refusals, one after the other. The
 * caller passes only devices whose every rule kergui wrote: the Wi-Fi
 * unblock removes every rule of a MAC, the household's too. One that fails
 * does not stop the others; the first error is thrown once all were tried.
 * Local only, like the list it comes from.
 */
export function useUnblockAll() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (targets: Pick<BlockedDevice, "mac" | "firewall" | "wifi">[]): Promise<{ done: number }> => {
      let done = 0;
      let first: unknown = null;
      for (const b of targets) {
        try {
          if (b.firewall) await api.unblock(b.mac);
          if (b.wifi) await api.wifiUnblock(b.mac);
          done++;
        } catch (e) {
          first ??= e;
        }
      }
      if (first) throw first;
      return { done };
    },
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: keys.devices }),
        qc.invalidateQueries({ queryKey: keys.blocked }),
        qc.invalidateQueries({ queryKey: keys.wifiDenied }),
        // Given back: accepted under auto-reject.
        qc.invalidateQueries({ queryKey: keys.autoReject }),
      ]),
  });
}

/**
 * Every device the box's lists hold, away ones included (RFC-007 D6): the
 * « Bloqués » screen offers the away ones to free when a list is full. Read
 * from the box itself: null in remote mode, or when the core cannot say.
 */
export function useBlockedDevices() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  const visible = useScreenVisible();
  const enabled = mode.decided && !mode.data;
  const q = useQuery({
    queryKey: keys.blocked,
    enabled,
    queryFn: async () => {
      try {
        return await local(qc, () => api.blocked());
      } catch (e) {
        if (e instanceof ApiError && e.notSupported) return null;
        throw e;
      }
    },
    // While a screen that shows it is visible (#155).
    refetchInterval: visible && EVERY.blocked,
    refetchOnWindowFocus: visible,
  });
  useCatchUp(visible, q, EVERY.blocked, enabled);
  return q;
}

/**
 * The household's names kept by this phone's core (#95), devices the box no
 * longer lists included: Conso names those with them (#133). Read from the
 * core, never the box; [] when it cannot say, the names then come from
 * elsewhere.
 */
export function useHouseholdLabels() {
  return useQuery({
    queryKey: keys.labels,
    queryFn: async () => (await api.labels().catch(() => [])) ?? [],
  });
}

/** MACs compare in the core's canonical form: lower case. */
export const sameMac = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

/**
 * The box's Wi-Fi deny list ("Accès coupé"), lower case. null when the box
 * model has no Wi-Fi access control (the core answers 501): the screens then
 * hide "Couper l'accès" rather than show an error.
 */
export function useWiFiDenied() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  const h = mode.data ?? null;
  const deniedKey = [...keys.wifiDenied, h ? "remote" : "local"];
  const visible = useScreenVisible();
  const q = useQuery({
    // Through the relay (#50): null when this box model keeps Wi-Fi access
    // disabled from afar (not validated on hardware).
    queryKey: deniedKey,
    enabled: mode.decided,
    queryFn: async (): Promise<string[] | null> => {
      // It opens on the relay's signed snapshot (#151): an empty one is a
      // box that cannot cut Wi-Fi access.
      if (h) {
        return openOnSnapshot(qc, deniedKey, h, "wifi_blocked", {
          open: (body) =>
            body === null ? null : Array.isArray(body) ? body.filter((m): m is string => typeof m === "string").map((m) => m.toLowerCase()) : undefined,
          command: () => remoteWiFiDenied(h, remoteOpts()),
        });
      }
      try {
        return (await local(qc, () => api.wifiBlocked())).map((m) => m.toLowerCase());
      } catch (e) {
        if (e instanceof ApiError && e.notSupported) return null;
        throw e;
      }
    },
    // Like « Bloqués », while a screen that shows it is visible (#155).
    refetchInterval: visible && EVERY.blocked,
    refetchOnWindowFocus: visible,
  });
  useCatchUp(visible, q, EVERY.blocked, mode.decided);
  return { ...q, refetch: fromBox(qc, h, "wifi_blocked", q.refetch) };
}

/** Cuts (Basic) or gives back (free) a device's access to the Wi-Fi. */
export function useSetWiFiCut() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  return useMutation({
    mutationFn: async ({ mac, cut }: { mac: string; cut: boolean }): Promise<unknown> => {
      const h = mode.data;
      if (h) return remoteSetWiFiCut(h, mac, cut, remoteOpts());
      return cut ? api.wifiBlock(mac) : api.wifiUnblock(mac);
    },
    onSettled: () => {
      // Read again from the box, not from a snapshot the relay may not
      // have pushed again yet (#151).
      if (mode.data) refreshFromBox(qc, "wifi_blocked");
      return Promise.all([
        qc.invalidateQueries({ queryKey: keys.wifiDenied }),
        qc.invalidateQueries({ queryKey: keys.devices }),
        // Given back: accepted under auto-reject.
        qc.invalidateQueries({ queryKey: keys.autoReject }),
      ]);
    },
  });
}

/**
 * « Renommer » (#95): the same name at home and through the relay. The
 * owner's phone renames in its core and sends its names to the relay (at
 * home too); a member's phone renames through the relay.
 */
export function useRename() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  return useMutation({
    mutationFn: async ({ mac, name }: { mac: string; name: string }) => {
      const demo = useSession.getState().session?.mode === "demo";
      await labelSync.rename(demo ? null : mode.household, mac, name);
      // Giving it a name approves it (#58): it is not signalled again, on
      // any phone of the household.
      if (name.trim()) {
        await approvals.approve(mac, { remote: !!mode.household?.member }).catch((e) => {
          // A member the hub does not let approve: the name stands.
          if (!mode.household?.member) throw e;
        });
        useArrivals.getState().dismiss(mac);
      }
      hubBackup.changed();
    },
    // A renamed device is accepted under auto-reject.
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: keys.devices }),
        qc.invalidateQueries({ queryKey: keys.autoReject }),
        qc.invalidateQueries({ queryKey: keys.labels }),
      ]),
  });
}

/**
 * Auto-reject's setting (Max), kept in the core: the watch service reads
 * the same one. null when the box model has no Wi-Fi access control (501):
 * the setting is then hidden.
 */
export function useAutoReject() {
  return useQuery({
    queryKey: keys.autoReject,
    queryFn: readAutoReject,
    refetchInterval: 30_000,
  });
}

async function readAutoReject() {
  try {
    return await api.autoReject();
  } catch (e) {
    if (e instanceof ApiError && e.notSupported) return null;
    throw e;
  }
}

/**
 * Whether the box can refuse a device at the Wi-Fi (D11, the auto-reject
 * setting answers 501 otherwise), for what only names it (Réglages' tile,
 * #156). The same answer as useAutoReject, read once: a box model does not
 * change, and a tab kept behind another reads nothing (#155). Not known yet,
 * or no answer, counts as able, as « Plus de fonctionnalités » does.
 */
export function useAutoRejectSupported(): boolean {
  const q = useQuery({ queryKey: keys.autoReject, queryFn: readAutoReject, staleTime: Infinity, refetchOnWindowFocus: false });
  return q.data !== null;
}

/** Turns auto-reject on (Max, accepting every device present) or off (free). */
export function useSetAutoReject() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (enabled: boolean) => api.setAutoReject(enabled),
    onSuccess: (status) => {
      qc.setQueryData(keys.autoReject, status);
      // The household's relay gets the new rule at once (#36). Best effort:
      // the setting on this phone stands whatever the hub answers.
      void syncRelayPolicy({ demo: useSession.getState().session?.mode === "demo" });
    },
    onSettled: () => qc.invalidateQueries({ queryKey: keys.autoReject }),
  });
}

/**
 * « Autoriser » (#58, free): the device is never signalled again, on any
 * phone of the household. Under auto-reject it is accepted too.
 */
export function useApprove() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (mac: string) => {
      await approvals.approve(mac, { remote: remoteActive });
      useArrivals.getState().dismiss(mac);
      // Under auto-reject, accepted too; the relay enforces it remotely.
      if (!remoteActive) await api.acceptDevice(mac).catch(() => undefined);
      hubBackup.changed();
    },
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: keys.devices }),
        qc.invalidateQueries({ queryKey: keys.autoReject }),
      ]),
  });
}

/** « Retirer l'approbation »: signalled again on its next arrival. */
export function useWithdrawApproval() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (mac: string) => {
      await approvals.withdraw(mac, { remote: remoteActive });
      hubBackup.changed();
    },
    onSettled: () => qc.invalidateQueries({ queryKey: keys.devices }),
  });
}

/** The demo's visitor joins or leaves its box (#58), to show an arrival. */
export function useDemoVisitor() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (present: boolean) => api.demoVisitor(present),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.devices }),
  });
}

/**
 * The demo only: whether its box's list is full. The demo core keeps it, so
 * every screen that mounts the button reads the box's truth (#129).
 */
export function useDemoListFullState() {
  const demo = useSession((s) => s.session?.mode === "demo");
  return useQuery({ queryKey: keys.demoListFull, queryFn: api.demoListFullState, enabled: demo });
}

/** The demo only: fills its box's list, or frees it, to show « liste pleine ». */
export function useDemoListFull() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (full: boolean) => api.demoListFull(full),
    onSuccess: (state) => qc.setQueryData(keys.demoListFull, state),
    // Filling it also refuses an address on the Wi-Fi (#103).
    onSettled: () =>
      Promise.all([
        qc.invalidateQueries({ queryKey: keys.demoListFull }),
        qc.invalidateQueries({ queryKey: keys.blocked }),
        qc.invalidateQueries({ queryKey: keys.wifiDenied }),
      ]),
  });
}

/** Accepts a device under auto-reject (free). */
export function useAcceptDevice() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: (mac: string) => api.acceptDevice(mac),
    onSettled: () => qc.invalidateQueries({ queryKey: keys.autoReject }),
  });
}

/** The Wi-Fi networks; in remote mode (#50) as the relay read them, with when (asOf). */
export function useSSIDsView() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  const h = mode.data ?? null;
  const ssidsKey = [...keys.ssids, h ? `remote:${h.tenantId}` : "local"];
  const visible = useScreenVisible();
  const every = h ? 30_000 : EVERY.ssids;
  const q = useQuery({
    queryKey: ssidsKey,
    queryFn: async (): Promise<{ ssids: WiFiSSID[]; asOf: string | null }> => {
      // Through the relay it opens on the relay's signed snapshot (#151).
      if (h) {
        return openOnSnapshot(qc, ssidsKey, h, "ssids", {
          open: (body, asOf) => {
            const list = body && typeof body === "object" ? (body as { ssids?: unknown }).ssids : undefined;
            return Array.isArray(list) ? { ssids: list as WiFiSSID[], asOf } : undefined;
          },
          command: async () => {
            const r = await remoteSSIDs(h, remoteOpts());
            return { ssids: r.data, asOf: r.asOf };
          },
          dateOf: (v) => v.asOf,
        });
      }
      return { ssids: await local(qc, () => api.ssids()), asOf: null };
    },
    enabled: mode.decided,
    // Through the relay, read again like the device list (#150): they were
    // read once, and « lu il y a 3 min » only grew. At home every 5 min
    // (#155), and after a change (useUpdateSSID). Only while visible.
    refetchInterval: visible && every,
    refetchOnWindowFocus: visible,
    placeholderData: keepPreviousData,
  });
  useCatchUp(visible, q, every, mode.decided);
  // The networks stay on screen through a switch (#136).
  const held = useHeld("ssids", q);
  return {
    ...q,
    ...shownState(q, held),
    data: held.data,
    error: shownError(q, held.data !== undefined),
    refetch: fromBox(qc, h, "ssids", q.refetch),
  };
}

export function useSSIDs() {
  const v = useSSIDsView();
  return { ...v, data: v.data?.ssids };
}

export function useUpdateSSID() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  return useMutation({
    mutationFn: async ({ id, change }: { id: string; change: WiFiSSIDChange }): Promise<unknown> => {
      const h = mode.data;
      if (h) return remoteUpdateSSID(h, id, change, remoteOpts());
      return api.updateSSID(id, change);
    },
    onSettled: () => {
      // Read again from the box, not from a snapshot the relay may not
      // have pushed again yet (#151).
      if (mode.data) refreshFromBox(qc, "ssids");
      return qc.invalidateQueries({ queryKey: keys.ssids });
    },
  });
}

/**
 * Cut / restore Internet for the whole house (#50): through the relay, which
 * spares itself, the household's other relays and the protected devices.
 * Cutting is Basic, restoring free. In the demo (no hub), once the demo
 * relay is paired, the demo box's devices are blocked one by one, simulated.
 */
export function useHouseInternet() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  const demo = useSession((s) => s.session?.mode === "demo");
  const demoRelay = useDemoRemote((s) => s.relay);
  // At home too (#94): only the relay cuts the whole house, and the owner's
  // command takes the box back from the owner's own session for it.
  const available = !!mode.household || (demo && !!demoRelay);
  const run = useMutation({
    mutationFn: async (cut: boolean): Promise<HouseResult & { action: "cut" | "restore" }> => {
      const action = cut ? "cut" : "restore";
      const h = mode.household;
      if (h) return { ...(await (cut ? remoteCutInternet(h, remoteOpts()) : remoteRestoreInternet(h, remoteOpts()))), action };
      return { ...(await demoHouse(cut)), action };
    },
    onSettled: () => qc.invalidateQueries({ queryKey: keys.devices }),
  });
  return { available, run };
}

// What the demo's whole-house cut blocked, in memory.
let demoHouseCut: string[] = [];

async function demoHouse(cut: boolean): Promise<HouseResult> {
  if (!cut) {
    const macs = demoHouseCut;
    demoHouseCut = [];
    for (const m of macs) await api.unblock(m);
    return { cut: [], restored: macs, spared: [], failed: [] };
  }
  const targets = demoHouseTargets(await api.devices());
  const out: HouseResult = { cut: [], restored: [], spared: targets.spared, failed: [] };
  for (const mac of targets.cut) {
    await api.block(mac);
    out.cut.push(mac);
  }
  demoHouseCut = [...demoHouseCut, ...out.cut];
  return out;
}

/**
 * The core's journal. It goes through the native module rather than the API,
 * so the screen still has something to show when the core is not pointed at
 * a box — which is exactly when someone opens it.
 */
export function useJournal() {
  return useQuery({
    queryKey: keys.journal,
    queryFn: () => core.journal(),
    refetchInterval: 5_000,
    // Nothing here is worth keeping between visits: the ring buffer is the
    // truth, and it moves.
    gcTime: 0,
  });
}
