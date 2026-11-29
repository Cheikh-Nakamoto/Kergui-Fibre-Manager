import type { QueryClient, QueryKey } from '@tanstack/react-query';

import { remoteSnapshot, type RemoteHousehold, type SnapshotKind } from './remote';

// Every screen opens on the relay's signed snapshot through the hub (#151):
// a read by command takes 3.5 to 24 s through the relay (about 11 s, measured
// 2026-11-29), the hub's snapshot well under a second. The command only
// refreshes: when the snapshot is older than its kind's freshness, in the
// background while the snapshot is on screen, or at once on a
// pull-to-refresh. Without a snapshot (none pushed yet, a hub or a relay
// older than #151) the screen is read by command as before.

/**
 * How old a snapshot may be before a command refreshes it, by kind: the
 * relay's cadence (internal/agent DefaultTimings) and half a minute more.
 */
export const FRESH_FOR_S: Record<SnapshotKind, number> = {
  ssids: 5 * 60 + 30,
  wifi_lock: 90,
  wifi_blocked: 90,
  usage: 2 * 60 + 30,
};

// What a pull-to-refresh asked to read from the box, beside the app's query
// client (each test has its own), and the refreshes on their way.
const forcedOf = new WeakMap<QueryClient, Set<SnapshotKind>>();
const runningOf = new WeakMap<QueryClient, Set<string>>();

function forced(qc: QueryClient): Set<SnapshotKind> {
  let s = forcedOf.get(qc);
  if (!s) {
    s = new Set();
    forcedOf.set(qc, s);
  }
  return s;
}

function running(qc: QueryClient): Set<string> {
  let s = runningOf.get(qc);
  if (!s) {
    s = new Set();
    runningOf.set(qc, s);
  }
  return s;
}

/** A pull-to-refresh: the next read of this screen asks the relay, not the hub's snapshot. */
export function refreshFromBox(qc: QueryClient, kind: SnapshotKind) {
  forced(qc).add(kind);
}

export type SnapshotSteps<V> = {
  /** The screen's view from the snapshot's body; undefined when it is not one (the command then answers). */
  open: (body: unknown, asOf: string) => V | undefined | Promise<V | undefined>;
  /** The same view read by command through the relay. */
  command: () => Promise<V>;
  /** When a view was read, to keep a later one on screen; none: the command's always replaces. */
  dateOf?: (v: V) => string | null | undefined;
  now?: () => number;
};

/**
 * One screen's read through the relay (#151): the snapshot if there is one,
 * a command refreshing it in the background when it is older than
 * FRESH_FOR_S; a command alone when there is none, or after a
 * pull-to-refresh (refreshFromBox).
 */
export async function openOnSnapshot<V>(
  qc: QueryClient,
  queryKey: QueryKey,
  h: RemoteHousehold,
  kind: SnapshotKind,
  steps: SnapshotSteps<V>,
): Promise<V> {
  if (forced(qc).delete(kind)) return steps.command();
  const snap = await remoteSnapshot(h, kind);
  const view = snap ? await steps.open(snap.body, snap.asOf) : undefined;
  if (!snap || view === undefined) return steps.command();
  const ageS = ((steps.now ?? Date.now)() - Date.parse(snap.asOf)) / 1000;
  if (!(ageS <= FRESH_FOR_S[kind])) refreshInBackground(qc, queryKey, kind, steps);
  return view;
}

/** One command at a time per screen; its answer replaces the view unless a later one is there. */
function refreshInBackground<V>(qc: QueryClient, queryKey: QueryKey, kind: SnapshotKind, steps: SnapshotSteps<V>) {
  const key = `${kind}:${JSON.stringify(queryKey)}`;
  const on = running(qc);
  if (on.has(key)) return;
  on.add(key);
  void steps
    .command()
    .then((fresh) => {
      const shown = qc.getQueryData<V>(queryKey);
      const at = (v: V | undefined) => (v === undefined || !steps.dateOf ? NaN : Date.parse(steps.dateOf(v) ?? ''));
      // The snapshot shown is never replaced by an older read.
      if (at(fresh) < at(shown)) return;
      qc.setQueryData(queryKey, fresh);
    })
    // The snapshot stays on screen, with its age: the next round tries again.
    .catch(() => undefined)
    .finally(() => on.delete(key));
}
