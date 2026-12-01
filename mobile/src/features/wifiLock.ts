import { keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import * as SecureStore from 'expo-secure-store';
import { useEffect } from 'react';
import { create } from 'zustand';

import { useArrivals } from '../alerts/arrivals';
import { ApiError, api } from '../core/client';
import type { Device, WiFiLockCloseRequest, WiFiLockStatus } from '../core/types';
import { useEntitlement } from '../licensing/entitlement';
import { useSession } from '../session/store';
import { lockView, reservedNetworks, type Trust } from '../lib/trust';
import { approvals } from './approvals';
import { EVERY, useCatchUp } from './cadence';
import { hubBackup } from './hubBackup';
import { keys, readBox, sameMac, useRemoteMode, useWiFiDenied, type DevicesView } from './queries';
import { syncRelayPolicy } from './relayPolicy';
import { openOnSnapshot, refreshFromBox } from './relaySnapshot';
import { remoteSetBlocked, remoteSetWiFiCut, remoteWiFiLock, type RemoteHousehold } from './remote';
import { useScreenVisible } from './visible';

// The closed Wi-Fi in the app (#108, RFC-007 D12), « Réservé à la maison »
// (#111). The box is the truth for display: every write rereads it.
//
// The relay serves the same routes since #109, but refuses their writes until
// the box model's are validated on a live box (#96, #101): the writes stay
// local until then. Through the relay the card shows the state it read,
// read-only (#145, useLockCard).

export const lockKeys = {
  status: ['wifi', 'lock'] as const,
  preview: ['wifi', 'lock', 'preview'] as const,
  /** As the relay read it (#145). */
  remote: ['wifi', 'lock', 'remote'] as const,
  relays: ['wifi', 'relays'] as const,
};

/** A core whose box cannot reserve its Wi-Fi (501), or one from before the routes (404). */
const unsupported = (e: unknown) => e instanceof ApiError && (e.status === 501 || e.status === 404);

// Whether each box can reserve its Wi-Fi, as last read from it (#136): a
// box model does not change when the phone leaves home, so the list through
// the relay shows « Autorisé » and the « Autorisés » tab as at home.
// Beside the app's query client, like what it read (each test has its own).
const capableOf = new WeakMap<object, Map<string, boolean>>();
function capableByBox(qc: object): Map<string, boolean> {
  let m = capableOf.get(qc);
  if (!m) {
    m = new Map();
    capableOf.set(qc, m);
  }
  return m;
}

/** The reserved Wi-Fi as last read at home, and when (#145): what the card shows away when the relay cannot say. */
type LastRead = { status: WiFiLockStatus; at: string };
const lastReadOf = new WeakMap<object, Map<string, LastRead>>();
function lastReadByBox(qc: object): Map<string, LastRead> {
  let m = lastReadOf.get(qc);
  if (!m) {
    m = new Map();
    lastReadOf.set(qc, m);
  }
  return m;
}

/** How often the reserved Wi-Fi is read at home, by what it was last (#155). */
function lockEvery(status: WiFiLockStatus | null | undefined): number {
  return status?.state === 'window' || status?.state === 'busy' ? EVERY.lockWindow : EVERY.lock;
}

/**
 * The box's closed-Wi-Fi state, read at home; null when it cannot do it
 * (D11: then its writes are hidden), or in remote mode (#109; the card reads
 * it through the relay itself, useLockCard). capable is
 * whether the box can reserve its Wi-Fi: in remote mode, as last read at
 * home — the « Autorisé » state and tab need nothing else.
 */
export function useWiFiLock() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  const local = mode.decided && !mode.data;
  const box = useSession((s) => (s.session?.mode === 'router' ? s.session.routerUrl : (s.session?.mode ?? '')));
  const visible = useScreenVisible();
  const q = useQuery({
    queryKey: lockKeys.status,
    enabled: local,
    queryFn: async (): Promise<WiFiLockStatus | null> => {
      try {
        return await readBox(qc, () => api.wifiLock());
      } catch (e) {
        if (unsupported(e)) return null;
        throw e;
      }
    },
    // Once a minute (#155). An add window counts down, a change is under
    // way (« En cours »): read the box more often meanwhile. Only while a
    // screen that shows it is visible.
    refetchInterval: visible ? (query) => lockEvery(query.state.data) : false,
    refetchOnWindowFocus: visible,
  });
  useCatchUp(visible, q, lockEvery(q.data), local);
  const answered = local && q.isSuccess;
  const can = !!q.data;
  const read = local ? (q.data ?? null) : null;
  const readAt = q.dataUpdatedAt;
  useEffect(() => {
    if (answered && box) capableByBox(qc).set(box, can);
    if (answered && box && read) lastReadByBox(qc).set(box, { status: read, at: new Date(readAt).toISOString() });
  }, [qc, answered, box, can, read, readAt]);
  const capable = local ? can : (capableByBox(qc).get(box) ?? false);
  return { ...q, data: read, remote: !!mode.data, capable };
}

/**
 * What the reserved Wi-Fi's card shows (#145): it is always there.
 *   - home: the box's state, read at home, with what can be done;
 *   - relay: the state the relay read (its last read of the box, #144), else
 *     the last one read at home, with when (asOf); read-only. status null:
 *     neither could say yet;
 *   - unable: the box cannot reserve its Wi-Fi (D11);
 *   - pending: not read yet (a skeleton).
 */
export type LockCard =
  | { kind: 'pending' }
  | { kind: 'unable' }
  | { kind: 'home'; status: WiFiLockStatus }
  | { kind: 'relay'; status: WiFiLockStatus | null; asOf: string | null };

export function useLockCard(): LockCard & { refetch: () => void } {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  const lock = useWiFiLock();
  const box = useSession((s) => (s.session?.mode === 'router' ? s.session.routerUrl : (s.session?.mode ?? '')));
  const h = mode.data ?? null;
  const known = capableByBox(qc).get(box);
  const relayKey = [...lockKeys.remote, h?.tenantId ?? ''];
  const visible = useScreenVisible();
  const relay = useQuery({
    queryKey: relayKey,
    // A box known unable at home is not asked about through the relay.
    enabled: !!h && known !== false,
    // It opens on the relay's signed snapshot (#151); the command only
    // refreshes it. An empty snapshot: the box cannot reserve its Wi-Fi.
    queryFn: () =>
      openOnSnapshot(qc, relayKey, h!, 'wifi_lock', {
        open: (body, asOf) => (body === null ? { data: null, asOf } : isLockStatus(body) ? { data: body, asOf } : undefined),
        command: () => remoteWiFiLock(h!, { boxId: useEntitlement.getState().boxId ?? '' }),
        dateOf: (v) => v.asOf,
      }),
    refetchInterval: visible && 60_000,
    refetchOnWindowFocus: visible,
  });
  useCatchUp(visible, relay, 60_000, !!h && known !== false);
  const refetch = () => {
    if (h) refreshFromBox(qc, 'wifi_lock');
    void (h ? relay.refetch() : lock.refetch());
  };
  if (!mode.decided) return { kind: 'pending', refetch };
  if (!h) {
    if (lock.data) return { kind: 'home', status: lock.data, refetch };
    if (lock.isSuccess) return { kind: 'unable', refetch };
    return { kind: 'pending', refetch };
  }
  if (known === false) return { kind: 'unable', refetch };
  const last = lastReadByBox(qc).get(box) ?? null;
  const got = relay.data;
  if (got?.data) {
    // The later of the relay's read and the one at home.
    const newer = last && Date.parse(last.at) > Date.parse(got.asOf);
    return newer ? { kind: 'relay', status: last.status, asOf: last.at, refetch } : { kind: 'relay', status: got.data, asOf: got.asOf, refetch };
  }
  if (last) return { kind: 'relay', status: last.status, asOf: last.at, refetch };
  // The relay says this box cannot do it, and home never said otherwise.
  if (got && !got.data) return known ? { kind: 'relay', status: null, asOf: null, refetch } : { kind: 'unable', refetch };
  if (relay.isError) return { kind: 'relay', status: null, asOf: null, refetch };
  return { kind: 'pending', refetch };
}

/** A reserved Wi-Fi's state as the box answers it (GET /api/wifi/lock). */
function isLockStatus(v: unknown): v is WiFiLockStatus {
  const b = v as Partial<WiFiLockStatus> | null;
  return !!b && typeof b === 'object' && typeof b.state === 'string' && Array.isArray(b.aps);
}

/** The household's relays the core knows on this box (always admitted). */
export function useRelayDevices(enabled = true) {
  return useQuery({
    queryKey: lockKeys.relays,
    enabled,
    queryFn: () => api.relayDevices().catch(() => [] as string[]),
    staleTime: 60_000,
  });
}

/** What a reservation would write (free, writes nothing). */
export function useReservePreview(req: WiFiLockCloseRequest, enabled: boolean) {
  return useQuery({
    queryKey: [...lockKeys.preview, req],
    enabled,
    queryFn: () => api.wifiLockPreview(req),
    retry: false,
    // A network ticked or unticked asks again (#167): the panel keeps the
    // last answer meanwhile, rather than its lists vanishing.
    placeholderData: keepPreviousData,
  });
}

/** Everything a closed-Wi-Fi write changes, read again from the box. */
function rereadAll(qc: QueryClient) {
  return Promise.all([
    qc.invalidateQueries({ queryKey: lockKeys.status }),
    qc.invalidateQueries({ queryKey: lockKeys.preview }),
    qc.invalidateQueries({ queryKey: keys.devices }),
    qc.invalidateQueries({ queryKey: keys.wifiDenied }),
    qc.invalidateQueries({ queryKey: keys.blocked }),
    qc.invalidateQueries({ queryKey: keys.autoReject }),
  ]);
}

export type LockAction =
  | { kind: 'reserve'; req: WiFiLockCloseRequest }
  | { kind: 'reopen' }
  | { kind: 'window'; action: 'open' | 'extend' | 'close' };

/** « Réserver », « Rouvrir », and the add window's three buttons. */
export function useLockAction() {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: async (a: LockAction): Promise<unknown> => {
      if (a.kind === 'reserve') return api.wifiLockClose(a.req);
      if (a.kind === 'reopen') return api.wifiLockOpen();
      return api.wifiLockWindow(a.action);
    },
    // The owner's phone signs the add window for the household's relay, and
    // again for « Encore 5 min » (#109, RFC-007 D9): the relay closes it at
    // its deadline and lets WhatsApp « OK » in only during it. « Refermer
    // maintenant » and « Rouvrir » withdraw it. It signs the household's
    // wish too, « Réserver » and « Rouvrir » (#132): the relay then tells a
    // Wi-Fi opened outside Kergui. The core signs nothing on another phone
    // than the owner's, or when the hub already has it.
    onSuccess: () => {
      void syncRelayPolicy({ force: true, demo: useSession.getState().session?.mode === 'demo' });
    },
    onSettled: () => rereadAll(qc),
  });
}

// --- A device's state: Autorisé, À vérifier, Bloqué (D1, D5) ---------------

/** Where a device stands before a change: what « Annuler » puts back (R6). */
export type TrustFrom = {
  trust: Trust;
  /** « Ne peut plus se connecter »: refused at the Wi-Fi too. */
  cut: boolean;
  /** Refused at the Wi-Fi by an old « Couper l'accès » the core does not track. */
  legacyCut: boolean;
};

export type TrustChange = {
  mac: string;
  name: string;
  to: Trust;
  cutWiFi: boolean;
  from: TrustFrom;
  reserved: boolean;
  /** Authorised while the Wi-Fi is reserved: the reserved networks it is added to (#160); none, every one. */
  aps?: string[];
};

type TrustState = {
  /** The devices whose change waits for the box to be read again (« En cours… »). */
  pending: Record<string, true>;
  /** The last change « Annuler » can undo; it stays until the next one (R6). */
  last: (TrustChange & { n: number }) | null;
  dismiss: () => void;
};

export const useTrustState = create<TrustState>((set) => ({
  pending: {},
  last: null,
  dismiss: () => set({ last: null }),
}));

const opts = () => ({ boxId: useEntitlement.getState().boxId ?? '' });

/** The writes for one change, at home (the core) or through the relay. */
async function applyTrust(c: TrustChange, h: RemoteHousehold | null): Promise<void> {
  const { mac, to, cutWiFi, from } = c;
  if (h) {
    if (to === 'blocked') {
      if (from.trust !== 'blocked') await remoteSetBlocked(h, mac, true, opts());
      if (cutWiFi !== from.cut) await remoteSetWiFiCut(h, mac, cutWiFi, opts());
      return;
    }
    if (from.trust === 'blocked') {
      await remoteSetBlocked(h, mac, false, opts());
      if (from.cut) await remoteSetWiFiCut(h, mac, false, opts());
    }
    if (to === 'authorised') await approvals.approve(mac, { remote: true });
    else if (from.trust === 'authorised') await approvals.withdraw(mac, { remote: true });
    return;
  }
  if (to === 'blocked') {
    // The core withdraws the authorisation with the block (D1); the hub's
    // copy is withdrawn here.
    if (from.trust !== 'blocked' || cutWiFi !== from.cut) {
      await (from.cut || cutWiFi ? api.block(mac, { cutWiFi }) : api.block(mac));
    }
    if (!cutWiFi && from.legacyCut) await api.wifiUnblock(mac);
    if (from.trust === 'authorised') await approvals.forgetOnHub(mac).catch(() => undefined);
    return;
  }
  if (from.trust === 'blocked') {
    // Débloquer: the firewall rule and the tracked refusal (D5), and an old
    // refusal the core does not track.
    await api.unblock(mac);
    if (from.legacyCut) await api.wifiUnblock(mac);
  }
  if (to === 'authorised') {
    await (c.aps?.length ? approvals.approve(mac, { aps: c.aps }) : approvals.approve(mac));
    useArrivals.getState().dismiss(mac);
    // Under auto-reject, accepted too.
    await api.acceptDevice(mac).catch(() => undefined);
  } else if (from.trust === 'authorised') {
    await approvals.withdraw(mac);
  }
}

/** The device list with one device's authorisation changed, before the box is read again. */
function markApproval(qc: QueryClient, mac: string, approved: boolean) {
  qc.setQueriesData<DevicesView>({ queryKey: keys.devices }, (v) =>
    v && Array.isArray(v.devices) && 'remote' in v
      ? { ...v, devices: v.devices.map((d: Device) => (sameMac(d.MAC, mac) ? { ...d, Approved: approved } : d)) }
      : v,
  );
}

/**
 * Sets a device's state (D5). Open, « Autoriser » and « À vérifier » write
 * nothing on the box and show at once; anything else shows « En cours… »
 * until the box is read again (D12). A block or « À vérifier » is offered
 * an « Annuler » that stays until the next action (R6); an undo sets the
 * state back, it is not a second blind write.
 */
export function useSetTrust() {
  const qc = useQueryClient();
  const mode = useRemoteMode();
  return useMutation({
    mutationFn: async (c: TrustChange & { undo?: boolean }): Promise<{ remote: boolean }> => {
      await applyTrust(c, mode.data ?? null);
      hubBackup.changed();
      return { remote: !!mode.data };
    },
    onMutate: (c) => {
      const instant = !c.reserved && c.from.trust !== 'blocked' && c.to !== 'blocked' && !mode.data;
      if (instant) markApproval(qc, c.mac, c.to === 'authorised');
      else useTrustState.setState((s) => ({ pending: { ...s.pending, [c.mac.toLowerCase()]: true } }));
      // A new action ends the last one's « Annuler » (R6).
      useTrustState.setState((s) => ({ last: !c.undo && c.to !== 'authorised' ? { ...c, n: (s.last?.n ?? 0) + 1 } : null }));
    },
    onError: (_e, c) => {
      useTrustState.setState((s) => (s.last?.mac === c.mac ? { last: null } : s));
    },
    onSettled: async (_r, _e, c) => {
      await rereadAll(qc);
      useTrustState.setState((s) => {
        const pending = { ...s.pending };
        delete pending[c.mac.toLowerCase()];
        return { pending };
      });
    },
  });
}

/** Where a device stands (D1), and what its choices depend on. */
export function useTrustContext() {
  const lock = useWiFiLock();
  const denied = useWiFiDenied();
  const view = lockView(lock.data);
  const tracked = lock.data?.cut ?? [];
  const onBox = denied.data ?? [];
  return {
    /** The box can reserve its Wi-Fi (D11); in remote mode, as last read at home (#136). */
    capable: lock.capable,
    reserved: !!view?.reserved,
    /** The reserved networks (#160): « Autoriser » asks on which ones when there are several. */
    networks: view?.reserved ? reservedNetworks(lock.data) : [],
    /** The box can refuse a device at the Wi-Fi: the switch is offered (D11). */
    wifiControl: Array.isArray(denied.data),
    from: (d: Pick<Device, 'MAC' | 'Blocked' | 'Approved'>): TrustFrom => {
      const legacyCut = onBox.some((m) => sameMac(m, d.MAC)) && !tracked.some((m) => sameMac(m, d.MAC));
      const cut = legacyCut || tracked.some((m) => sameMac(m, d.MAC)) || onBox.some((m) => sameMac(m, d.MAC));
      const trust: Trust = d.Blocked || cut ? 'blocked' : d.Approved ? 'authorised' : 'check';
      return { trust, cut, legacyCut };
    },
  };
}

// --- What the app remembers of the household's answers ---------------------

/** A visitors' question's answer (D2, R9): « Je ne sais pas » keeps it open and asks again. */
export type VisitorAnswer = 'yes' | 'no' | 'unsure';

type BoxPrefs = {
  /** « Voici les appareils de la maison » was done once (R5). */
  reviewed?: boolean;
  /** By network name: the answer to « Ce réseau est-il pour vos visiteurs ? ». */
  visitors?: Record<string, VisitorAnswer>;
};

export const LOCK_PREFS_KEY = 'kergui.wifiLock.prefs';

type PrefsState = {
  loaded: boolean;
  byBox: Record<string, BoxPrefs>;
  load: () => Promise<void>;
  update: (box: string, patch: BoxPrefs) => Promise<void>;
};

/** Kept in SecureStore, the only store the app has, keyed by box. */
export const useLockPrefs = create<PrefsState>((set, get) => ({
  loaded: false,
  byBox: {},
  load: async () => {
    if (get().loaded) return;
    try {
      const raw = await SecureStore.getItemAsync(LOCK_PREFS_KEY);
      const byBox = raw ? (JSON.parse(raw) as Record<string, BoxPrefs>) : {};
      set({ loaded: true, byBox: byBox && typeof byBox === 'object' ? byBox : {} });
    } catch {
      set({ loaded: true });
    }
  },
  update: async (box, patch) => {
    const cur = get().byBox[box] ?? {};
    const next = { ...get().byBox, [box]: { ...cur, ...patch, visitors: { ...cur.visitors, ...patch.visitors } } };
    set({ byBox: next });
    await SecureStore.setItemAsync(LOCK_PREFS_KEY, JSON.stringify(next)).catch(() => undefined);
  },
}));

/** The box these answers are for: the demo's own, or the box's address. */
export function useBoxKey(): string {
  return useSession((s) => (s.session?.mode === 'router' ? s.session.routerUrl : s.session?.mode === 'demo' ? 'demo' : ''));
}

// The bottom panel of the card (« Gérer »): in its own light module, so
// ActionError can close it without loading the rest of this one (#134).
export { fromPanel, useBackToPanel, useLockPanel } from './lockPanel';
