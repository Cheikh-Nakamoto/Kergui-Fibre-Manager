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
//
// A probe that misses is not believed at once (#143). On Android every
// AsyncFunction of every Expo module used to wait on one native thread, so
// the probe waited behind the box reads (1.5 to 8 s each), missed its 2.5 s
// and the phone, at home, went through the relay every 30 s or so. The probe
// now has its own threads (KerguiCoreModule), and still: one miss alone asks
// again, two in a row are away; and a read of the box that succeeded less
// than 20 s ago outweighs a miss, the box answered.

/** How long after a read found the box gone the next local reads skip it. */
export const SKIP_AFTER_GONE_MS = 5000;
/** How long the probe's « away » holds without another answer. */
export const AWAY_HOLDS_MS = 30_000;
/** How long a read that reached the box says the phone is at home, whatever a probe says. */
export const READ_PROVES_HOME_MS = 20_000;
/** Probes that miss in a row before the phone counts as away. */
export const AWAY_AFTER_MISSES = 2;
/** The least time between the start of a probe that missed and the next one. */
export const RECHECK_MS = 1000;

// The Android watch (WatchService) reads the box every 30 s, app open or
// closed. Away, each of its reads waited 3 s for a box that is not there
// (#150: `GET /api/devices -> 502` every 33 s, the whole time away): the
// probe's word reaches it, and until then the watch leaves the box alone.
// Renewed by every probe that finds the phone away (every 20 s while the app
// is open); once it runs out (the app closed or asleep), the watch looks for
// the box with the same probe before it reads it again.

/** How long one « away » from the probe keeps the Android watch off the box. */
export const WATCH_AWAY_MS = 60_000;

/** Where one probe leaves the phone. */
export type Verdict = {
  /** true at home, false away, null not sure yet: probe again. */
  home: boolean | null;
  /** The box is back after it was gone or away: read it again at once. */
  back: boolean;
  /** At home although the probe missed: a read of the box just succeeded. */
  excused: boolean;
};

/** The phone's link to the box, as the local reads and the probe found it. */
export type BoxLink = {
  /** A local read found the box gone. */
  gone(): void;
  /** A local read reached the box. Returns true when the phone counted as away: ask the probe again. */
  reached(): boolean;
  /** One probe's answer. */
  probed(atHome: boolean): Verdict;
  /** Whether a local read of the box should not be tried now. */
  skip(): boolean;
  /** The error a skipped read fails with: the box is not there, as the read before found. */
  skipped(): ApiError;
};

export function createBoxLink(now: () => number = Date.now): BoxLink {
  let goneAt: number | null = null;
  let awayAt: number | null = null;
  let okAt: number | null = null;
  let misses = 0;
  return {
    gone() {
      goneAt = now();
      okAt = null;
    },
    reached() {
      okAt = now();
      goneAt = null;
      misses = 0;
      return awayAt !== null;
    },
    probed(atHome) {
      const t = now();
      const fresh = okAt !== null && t - okAt < READ_PROVES_HOME_MS;
      if (!atHome && !fresh) {
        misses++;
        if (misses < AWAY_AFTER_MISSES) return { home: null, back: false, excused: false };
        awayAt = t;
        return { home: false, back: false, excused: false };
      }
      const back = goneAt !== null || awayAt !== null;
      goneAt = awayAt = null;
      misses = 0;
      return { home: true, back, excused: !atHome };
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

/** Where locate found the phone. */
export type Located = { home: boolean; back: boolean; excused: boolean };

export type LocateOptions = {
  probe?: () => Promise<boolean>;
  now?: () => number;
  sleep?: (ms: number) => Promise<void>;
  /** The query's: a probe that answers after it was cancelled is not counted. */
  signal?: AbortSignal;
};

const defaultSleep = (ms: number) => new Promise<void>((ok) => setTimeout(ok, ms));

/**
 * Where the phone is: the probe, asked again after a miss, until the link
 * decides. At most two probes: a second miss is away.
 */
export async function locate(link: BoxLink, opts: LocateOptions = {}): Promise<Located> {
  const probe = opts.probe ?? (() => probeAtHome());
  const now = opts.now ?? Date.now;
  const sleep = opts.sleep ?? defaultSleep;
  let back = false;
  for (;;) {
    const started = now();
    const at = await probe();
    if (opts.signal?.aborted) throw opts.signal.reason ?? new Error('probe cancelled');
    const v = link.probed(at);
    back ||= v.back;
    if (v.home !== null) return { home: v.home, back, excused: v.excused };
    const wait = RECHECK_MS - (now() - started);
    if (wait > 0) await sleep(wait);
    if (opts.signal?.aborted) throw opts.signal.reason ?? new Error('probe cancelled');
  }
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
