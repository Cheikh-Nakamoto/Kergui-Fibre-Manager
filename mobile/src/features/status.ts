import { useEffect, useRef } from 'react';
import { create } from 'zustand';

import { t } from '../i18n';
import type { HubRelayState } from '../licensing/api';
import { ageWords, freshness } from './remote';

// The state of the house in the top bar (#147): one rounded pill in each
// tab's header — « À la maison », « Relais actif · il y a 1 min », « Relais
// en pause · lu il y a 3 min », « Hors ligne · lu il y a 5 min » — instead of
// the banners that filled up to 40 % of the screen in remote mode. Each tab
// says what it shows (where it was read, when, and a read failing while its
// data stays on screen); the header draws the one pill of the tab shown.
// Touched, it opens the detail (ui/StatusPill.tsx).

export type TabName = 'devices' | 'usage' | 'wifi' | 'settings';

/** The relay, as the Devices tab last heard of it. */
export type PillRelay = { state: HubRelayState; name?: string; lastSeenAt?: string; ageSeconds?: number };

/** What a tab tells its pill. */
export type StatusSource = {
  /** home: the box itself; relay: through the household's relay; demoRelay: the demo's simulated relay. */
  where: 'home' | 'relay' | 'demoRelay';
  /** When what is shown was read (ISO, or ms); null when nothing was read yet. */
  readAt: string | number | null;
  /** At home: what is shown is older than this moment's answer (a switch, a refresh failing). */
  held?: boolean;
  /** Through the relay: its state, when the tab knows it. */
  relay?: PillRelay | null;
  /** A read that failed for good while the tab's data stays on screen (#136): said by the pill, not a banner. */
  error?: unknown;
  /** « Réessayer » in the pill's detail. */
  retry?: () => void;
};

export type StatusKey =
  | 'home'
  | 'offline'
  | 'demo-relay'
  | 'relay'
  | 'relay-active'
  | 'relay-paused'
  | 'relay-standby'
  | 'relay-offline'
  | 'relay-none';

/** What the pill shows: its words, its meaning (colour and icon: never the colour alone). */
export type PillStatus = {
  key: StatusKey;
  label: string;
  /** green: all is well; attention: worth a look. */
  role: 'connected' | 'attention';
  icon: string;
  /** Seconds since the read; null when unknown. */
  ageS: number | null;
  /** Through the relay, read more than three minutes ago. */
  stale: boolean;
};

/** « à l'instant », « il y a 1 min », « il y a 2 h »: the pill's short age. */
export function pillAgo(ageS: number): string {
  return ageS < 60 ? t('pill.now') : t('pill.ago', { age: ageWords(ageS) });
}

/** The seconds since `readAt`, or null. */
function ageOf(readAt: string | number | null, nowMs: number): { ageS: number | null; stale: boolean } {
  if (readAt === null) return { ageS: null, stale: false };
  if (typeof readAt === 'number') {
    if (!readAt) return { ageS: null, stale: false };
    return freshness(new Date(readAt).toISOString(), nowMs);
  }
  return freshness(readAt, nowMs);
}

const RELAY: Record<HubRelayState, { key: StatusKey; label: 'pill.relayActive' | 'pill.relayPaused' | 'pill.relayStandby' | 'pill.relayOffline' | 'pill.relayNone'; icon: string }> = {
  active: { key: 'relay-active', label: 'pill.relayActive', icon: 'access-point-network' },
  paused: { key: 'relay-paused', label: 'pill.relayPaused', icon: 'pause-circle-outline' },
  standby: { key: 'relay-standby', label: 'pill.relayStandby', icon: 'timer-sand' },
  offline: { key: 'relay-offline', label: 'pill.relayOffline', icon: 'access-point-network-off' },
  none: { key: 'relay-none', label: 'pill.relayNone', icon: 'help-circle-outline' },
};

/**
 * The one pill for a tab, the most important first: a read failing for
 * good, then the relay's state, then where the phone is. Its words follow
 * the time of the read (asOf through the relay), not the time of the answer.
 */
export function statusOf(s: StatusSource, nowMs: number): PillStatus {
  const { ageS, stale: old } = ageOf(s.readAt, nowMs);
  const ago = ageS === null ? null : pillAgo(ageS);
  const read = ago === null ? '' : ` · ${t('pill.read', { ago })}`;
  if (s.error) {
    return { key: 'offline', label: `${t('pill.offline')}${read}`, role: 'attention', icon: 'cloud-off-outline', ageS, stale: false };
  }
  if (s.where === 'demoRelay') {
    return { key: 'demo-relay', label: `${t('pill.demoRelay')}${ago === null ? '' : ` · ${ago}`}`, role: 'connected', icon: 'access-point-network', ageS, stale: false };
  }
  if (s.where === 'relay') {
    const stale = ageS === null || old;
    const state = s.relay?.state;
    if (!state || state === 'active') {
      const base = state ? RELAY.active : { key: 'relay' as const, label: 'pill.relay' as const, icon: 'access-point-network' };
      return {
        key: base.key,
        label: `${t(base.label)}${ago === null ? '' : ` · ${ago}`}`,
        role: stale ? 'attention' : 'connected',
        icon: stale ? 'clock-alert-outline' : base.icon,
        ageS,
        stale,
      };
    }
    const r = RELAY[state];
    return { key: r.key, label: `${t(r.label)}${read}`, role: 'attention', icon: r.icon, ageS, stale };
  }
  return { key: 'home', label: `${t('pill.home')}${s.held ? read : ''}`, role: 'connected', icon: 'home-outline', ageS, stale: false };
}

type Store = {
  byTab: Partial<Record<TabName, StatusSource>>;
  set: (tab: TabName, s: StatusSource | null) => void;
};

export const useStatus = create<Store>((set) => ({
  byTab: {},
  set: (tab, s) =>
    set((st) => {
      if (!s && !st.byTab[tab]) return st;
      const byTab = { ...st.byTab };
      if (s) byTab[tab] = s;
      else delete byTab[tab];
      return { byTab };
    }),
}));

/**
 * What the header shows for a tab: its own, else the Devices tab's (the
 * Réglages tab reads nothing of the box); the relay's state from the
 * Devices tab when the tab does not know it.
 */
export function sourceFor(byTab: Store['byTab'], tab: TabName): StatusSource | null {
  const own = byTab[tab] ?? (tab === 'settings' ? byTab.devices : undefined);
  if (!own) return null;
  if (own.where === 'relay' && own.relay === undefined) return { ...own, relay: byTab.devices?.relay };
  return own;
}

/**
 * A tab tells the header what it shows; null: nothing to say yet (where the
 * phone is not decided). Forgotten when the tab goes.
 */
export function usePublishStatus(tab: TabName, s: StatusSource | null): void {
  const put = useStatus((st) => st.set);
  // « Réessayer » calls the tab's latest refresh, whatever render made it.
  const retryRef = useRef(s?.retry);
  useEffect(() => {
    retryRef.current = s?.retry;
  });
  const where = s?.where;
  const readAt = s?.readAt ?? null;
  const held = !!s?.held;
  const relay = s?.relay;
  // The relay as a string: the effect's dependency, not a new object each render.
  const relaySig = relay === undefined ? '' : JSON.stringify(relay);
  const error = s?.error;
  const canRetry = !!s?.retry;
  useEffect(() => {
    if (!where) return put(tab, null);
    put(tab, {
      where,
      readAt,
      held,
      relay: relaySig === '' ? undefined : (JSON.parse(relaySig) as PillRelay | null),
      error,
      retry: canRetry ? () => retryRef.current?.() : undefined,
    });
  }, [put, tab, where, readAt, held, relaySig, error, canRetry]);
  useEffect(() => () => put(tab, null), [put, tab]);
}
