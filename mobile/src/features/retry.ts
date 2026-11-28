import { ApiError } from '../core/client';
import { RemoteCommandError } from '../core/remote';
import { HubError } from '../licensing/api';

// Reads that fail for a moment are tried again (#136): 1 s, 2 s, 4 s, then
// every 8 s, a few times, before the screen says so. Walking out of the
// Wi-Fi or back in, the box, the hub or the relay miss an answer or two;
// the list on screen stays meanwhile (features/held.ts) and nothing is said
// until the failures last. Only what can answer differently a moment later
// is tried again: a refused password, a lock or a box model that cannot do
// it answer the same.

/** The first wait, doubled after each failure up to RETRY_CAP_MS. */
export const RETRY_FIRST_MS = 1000;
export const RETRY_CAP_MS = 8000;
/** Tries after the first, before the error is shown with « Réessayer ». */
export const RETRIES = 5;

/** The wait before try n + 2, n being the failures so far less one (react-query's count). */
export function retryDelay(failures: number): number {
  return Math.min(RETRY_FIRST_MS * 2 ** Math.max(0, failures), RETRY_CAP_MS);
}

/** Whether a read that failed so may answer a moment later. */
export function retryable(e: unknown): boolean {
  if (e instanceof ApiError) {
    if (e.pinMismatch) return false;
    return e.status === 0 || e.status === 502 || e.status === 503 || e.status === 504;
  }
  if (e instanceof HubError) return e.offline || e.status >= 500;
  if (e instanceof RemoteCommandError) {
    // Not picked up in time, or the box busy behind the relay.
    return e.reason === 'expired' || (e.reason === 'box' && (e.status ?? 0) >= 500);
  }
  return false;
}

/** react-query's retry: a few times, for what may answer a moment later. */
export function retry(failures: number, e: unknown): boolean {
  return failures < RETRIES && retryable(e);
}

/** The app's query defaults (app/_layout.tsx). */
export const queryRetry = { retry, retryDelay } as const;
