import { useQueryClient } from '@tanstack/react-query';
import { useEffect } from 'react';

import { useAccount } from '../licensing/account';
import { useSession } from '../session/store';

// What a screen last showed stays on it (#136): through a switch between
// the box and the relay, and through a refresh that fails, the last list
// read — from either side — is shown with its time, never an empty screen.
// Kept per screen in memory, beside the app's query client (each test has
// its own), for the box and the account it was read for: another box, the
// demo or another account starts from nothing.

type Kept = { scope: string; data: unknown; at: number };
export type HeldStore = Map<string, Kept>;
const stores = new WeakMap<object, HeldStore>();

/** What the screens of this query client kept. */
export function heldStore(qc: object): HeldStore {
  let s = stores.get(qc);
  if (!s) {
    s = new Map();
    stores.set(qc, s);
  }
  return s;
}

/** The query fields held() looks at. */
export type HeldSource<T> = { data: T | undefined; isPlaceholderData: boolean; dataUpdatedAt: number };

/** What to show: the data, when it was read, and whether it is older than what is being asked. */
export type Held<T> = {
  data: T | undefined;
  /** When the data shown was read (ms); 0 when none. */
  at: number;
  /** The data is not this query's own answer (the other side's, or one from before a switch). */
  carried: boolean;
};

/** Whose data it is: the box and the account; the demo is its own. */
export function useHeldScope(): string {
  const session = useSession((s) => s.session);
  const account = useAccount((s) => s.account?.accountId ?? '');
  if (!session) return '';
  return session.mode === 'router' ? `router|${session.routerUrl}|${account}` : `${session.mode}|${account}`;
}

/** The newer of the query's own answer and what this screen kept. */
export function pickHeld<T>(kept: HeldStore, name: string, scope: string, q: HeldSource<T>): Held<T> {
  const own = q.data !== undefined && !q.isPlaceholderData ? { data: q.data, at: q.dataUpdatedAt } : null;
  const k = kept.get(name);
  const last = k && k.scope === scope ? { data: k.data as T, at: k.at } : null;
  if (own && (!last || own.at >= last.at)) return { data: own.data, at: own.at, carried: false };
  if (last) return { data: last.data, at: last.at, carried: true };
  // A placeholder (keepPreviousData): the previous key's, of no known time.
  return { data: q.data, at: 0, carried: q.data !== undefined };
}

/** Keeps a query's answer for when it fails or switches. */
export function keep(kept: HeldStore, name: string, scope: string, data: unknown, at: number): void {
  const k = kept.get(name);
  if (k && k.scope === scope && k.at >= at) return;
  kept.set(name, { scope, data, at });
}

/**
 * The query's data, or the last this screen showed when the query has none
 * or an older one: a list never goes blank between two answers.
 */
export function useHeld<T>(name: string, q: HeldSource<T>): Held<T> {
  const kept = heldStore(useQueryClient());
  const scope = useHeldScope();
  const own = q.data !== undefined && !q.isPlaceholderData ? q.data : undefined;
  const at = q.dataUpdatedAt;
  useEffect(() => {
    if (own !== undefined && scope) keep(kept, name, scope, own, at);
  }, [kept, name, scope, own, at]);
  return scope ? pickHeld(kept, name, scope, q) : { data: q.data, at: q.dataUpdatedAt, carried: false };
}
