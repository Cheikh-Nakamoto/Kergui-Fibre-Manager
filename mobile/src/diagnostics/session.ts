import { ApiError } from '../core/client';
import { boxUnreachable, dialFailed } from '../features/atHome';
import { errorMessage } from '../i18n';
import type { Failure } from './reports';

// The app connected to its box, at home (#175): what the local reads already
// tell (features/queries.ts, readBox; the relay's path never comes here) is
// enough to report a session that broke. No read is added for it.
//
//   - The box refuses the saved password: session, AUTH_FAILED, at once.
//   - The box does not answer UNREACHABLE_IN_A_ROW reads in a row while the
//     phone is on Wi-Fi: session, BOX_UNREACHABLE. On mobile data or with
//     no network the box is not expected to answer, and a read that reaches
//     it starts the count over.
//
// The reports' own rule sends one stage and code once an hour at most.

export const UNREACHABLE_IN_A_ROW = 3;

export type SessionWatchDeps = {
  report: (f: Failure) => Promise<unknown>;
  /** wifi, cellular, none… (environment.ts networkKind). */
  network: () => string;
};

export function createSessionWatch(deps: SessionWatchDeps) {
  let misses = 0;
  const send = (f: Failure) => void deps.report(f).catch(() => undefined);
  return {
    /** A local read reached the box. */
    reached() {
      misses = 0;
    },
    /** A local read failed with `e`. */
    failed(e: unknown) {
      if (e instanceof ApiError && e.authFailed) {
        misses = 0;
        send({ stage: 'session', code: 'AUTH_FAILED', message: errorMessage(e), error: e });
        return;
      }
      if (!boxUnreachable(e)) return;
      if (deps.network() !== 'wifi') {
        misses = 0;
        return;
      }
      misses++;
      if (misses < UNREACHABLE_IN_A_ROW) return;
      misses = 0;
      send({
        stage: 'session',
        code: 'BOX_UNREACHABLE',
        message: errorMessage(e),
        error: e,
        context: { inARow: UNREACHABLE_IN_A_ROW, dial: dialFailed(e) },
      });
    },
  };
}

export type SessionWatch = ReturnType<typeof createSessionWatch>;
