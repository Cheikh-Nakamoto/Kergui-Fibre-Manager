import { ApiError, core } from '../core/client';
import { useSession } from '../session/store';

// « Proprio prioritaire » (issue #94). The box keeps one admin session. At
// home the owner's phone talks to the box directly and its session wins: the
// household's relay sees it, yields and pauses (internal/agent/yield.go).
// Away, the phone goes through the relay, and a command it signs there takes
// the box back from whatever the owner left open.
//
// "At home" is the box itself answering, at the address this phone signed in
// to, with the certificate it pinned then: the box's identity, the same proof
// the relay accepts when it cannot read the Wi-Fi's name (Android wants the
// location permission for that, the owner's phone does not ask for it). Away,
// on mobile data or another Wi-Fi, the address does not answer, or answers
// with another certificate.

/** How long the box gets to answer before the phone counts as away. */
export const AT_HOME_TIMEOUT_MS = 2500;

const norm = (fp: string) => fp.replace(/[^0-9a-f]/gi, '').toLowerCase();

/**
 * Whether this phone is at home, on the box's own network. False without a
 * signed-in box, without a pinned certificate (nothing to recognise it by),
 * or when the box does not answer in time: away is the safe answer, it only
 * means going through the relay.
 */
export async function probeAtHome(timeoutMs = AT_HOME_TIMEOUT_MS): Promise<boolean> {
  const s = useSession.getState().session;
  if (s?.mode !== 'router' || !s.pin) return false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  const late = new Promise<string>((resolve) => {
    timer = setTimeout(() => resolve(''), timeoutMs);
  });
  try {
    const got = await Promise.race([core.fingerprint(s.routerUrl), late]);
    return typeof got === 'string' && got !== '' && norm(got) === norm(s.pin);
  } catch {
    return false;
  } finally {
    if (timer) clearTimeout(timer);
  }
}

// Walking out of the Wi-Fi (#136). One call at a time reaches the box, and a
// read of a box that is gone waits for its timeout: one read that finds it
// gone is enough. The others are not even tried — they fail at once, with
// the same « router unreachable » — while the probe decides where the phone
// is: until it finds the box again, while its last answer (every 20 s) says
// the phone is away, and for a few seconds anyway when there is no probe to
// ask (no relay).

/** How long after a read found the box gone the next local reads skip it. */
export const SKIP_AFTER_GONE_MS = 5000;
/** How long the probe's « away » holds without another answer. */
export const AWAY_HOLDS_MS = 30_000;

/** The phone's link to the box, as the local reads and the probe found it. */
export type BoxLink = {
  /** A local read found the box gone. */
  gone(): void;
  /** The probe's answer. Returns true when the box is back after it was gone: read it again at once. */
  probed(atHome: boolean): boolean;
  /** Whether a local read of the box should not be tried now. */
  skip(): boolean;
  /** The error a skipped read fails with: the box is not there, as the read before found. */
  skipped(): ApiError;
};

export function createBoxLink(now: () => number = Date.now): BoxLink {
  let goneAt: number | null = null;
  let awayAt: number | null = null;
  return {
    gone() {
      goneAt = now();
    },
    probed(atHome) {
      if (!atHome) {
        awayAt = now();
        return false;
      }
      const back = goneAt !== null || awayAt !== null;
      goneAt = awayAt = null;
      return back;
    },
    skip() {
      const t = now();
      return (awayAt !== null && t - awayAt < AWAY_HOLDS_MS) || (goneAt !== null && t - goneAt < SKIP_AFTER_GONE_MS);
    },
    skipped() {
      return new ApiError(502, 'router unreachable (not tried: the box did not answer just before)');
    },
  };
}

// One per query client: the app has one; each test its own.
const links = new WeakMap<object, BoxLink>();

/** The box link of the app's query client. */
export function boxLinkOf(qc: object): BoxLink {
  let l = links.get(qc);
  if (!l) {
    l = createBoxLink();
    links.set(qc, l);
  }
  return l;
}

/** A local read that did not reach the box: not on its Wi-Fi, or the box gone. */
export function boxUnreachable(e: unknown): boolean {
  return e instanceof ApiError && !e.pinMismatch && (e.status === 502 || e.status === 504 || e.status === 0);
}
