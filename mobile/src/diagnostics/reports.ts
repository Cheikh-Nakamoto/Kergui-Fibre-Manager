import { HubError } from '../licensing/api';
import { scrub, scrubValue } from './scrub';

// The app's error reports (#175, parent #173). A household that cannot
// connect its box cannot say why; each blocking failure now reports itself
// to the hub (POST /diagnostics/v1/reports, #174), with no question asked
// and no account needed. What happened, on which phone and app, the end of
// the core's journal; never the password typed, a full MAC or a phone
// number: the report is cleaned before it is even written to the queue.
//
//   - Nothing at all without a hub (CI, Maestro), in the demo, or with
//     « Envoyer les rapports d'erreur » off: nothing collected nor kept.
//   - The queue is one file in the app's folder, REPORT_QUEUE_MAX reports at
//     most (the oldest goes); flushed after each report, at launch and on
//     return to the front. A 400 or the installation's 429 drop a report;
//     no Internet, a 5xx or the per-address 429 keep it for later.
//   - One stage and code go once per REPORT_ONCE_EVERY_MS: the next tries
//     send nothing more.
//   - The hub's group of each report sent is kept with its date, for « corrigé
//     dans cette mise à jour » (#177): groups().
//
// This file holds the rules, with its world passed in (deps): the hub, the
// clock, the file, the phone's description. index.ts wires the app's.

export const REPORT_STAGES = [
  'permission',
  'reach',
  'tls',
  'login',
  'first_password',
  'setup',
  'session',
  'boot',
  'crash_js',
  'crash_native',
] as const;
export type ReportStage = (typeof REPORT_STAGES)[number];

/** What the hub knows of this build (the release workflow's version and build number). */
export type ReportApp = { version: string; build: number; channel: 'play' | 'website' | 'dev' };
/** The phone, from Platform.constants; only the platform is required. */
export type ReportDevice = { platform: 'android' | 'ios'; os?: string; manufacturer?: string; model?: string; locale?: string };

/** The body of POST /diagnostics/v1/reports. */
export type ReportBody = {
  installationId: string;
  occurredAt: string;
  stage: ReportStage;
  code: string;
  message: string;
  app: ReportApp;
  device: ReportDevice;
  context?: Record<string, unknown>;
  journal?: string;
};

/** A blocking failure, as the screen that met it says it. */
export type Failure = {
  stage: ReportStage;
  /** Stable, e.g. BOX_UNREACHABLE; made upper case and cut to what the hub takes. */
  code: string;
  /** What the screen showed. */
  message: string;
  /** The error behind it: its raw text (and its stack, for a crash) goes in the context. */
  error?: unknown;
  context?: Record<string, unknown>;
  /** Removed from everything before the report is written: the password typed. */
  secrets?: readonly string[];
};

/** sent: the hub has it; queued: it goes as soon as Internet is back. */
export type ReportOutcome = 'sent' | 'queued';

/**
 * A report the hub took, by its group (#177): the build that met the error
 * and when it was sent, to tell a group « corrigé dans cette mise à jour ».
 */
export type ReportedGroup = { group: string; id: string; stage: ReportStage; code: string; build: number; at: string };

/** One report waiting in the file; `installationId` is added when it is sent. */
type Queued = { id: string; key: string; body: Omit<ReportBody, 'installationId'> };

type Saved = {
  v: 1;
  /** « Envoyer les rapports d'erreur » turned off. */
  off?: boolean;
  queue: Queued[];
  /** stage:code → when it was last reported (ms). */
  recent: Record<string, number>;
  groups: ReportedGroup[];
};

/** The global error handler of React Native (ErrorUtils). */
export type ErrorUtilsLike = {
  getGlobalHandler: () => ((error: unknown, isFatal?: boolean) => void) | undefined;
  setGlobalHandler: (handler: (error: unknown, isFatal?: boolean) => void) => void;
};

export type DiagnosticsDeps = {
  now: () => number;
  /** The queue's file: its text, null when there is none. */
  storage: { read: () => string | null; write: (text: string) => void };
  /** POST /diagnostics/v1/reports; throws a HubError. */
  send: (body: ReportBody) => Promise<{ id: string; group: string }>;
  installationId: () => Promise<string>;
  /** No hub in this build, or the demo. */
  blocked: () => boolean;
  environment: () => { app: ReportApp; device: ReportDevice };
  /** wifi, cellular, none…, read at once (a crash cannot wait). */
  network: () => string;
  /** The rest of the phone's state at the failure: the permissions. */
  extras: () => Promise<Record<string, unknown>>;
  /** The end of the core's journal. */
  journal: () => Promise<string>;
};

export const REPORT_QUEUE_MAX = 10;
export const REPORT_ONCE_EVERY_MS = 60 * 60 * 1000;
/** The hub's caps (internal/hub/diagnostics/report.go), with a margin for the body. */
const MAX_MESSAGE = 300;
const MAX_CONTEXT = 8 << 10;
const MAX_JOURNAL = 64 << 10;
const MAX_BODY = 90 << 10;
const MAX_STACK = 4000;
const MAX_GROUPS = 50;

const empty = (): Saved => ({ v: 1, queue: [], recent: {}, groups: [] });

function bytes(s: string): number {
  let n = 0;
  for (const ch of s) {
    const c = ch.codePointAt(0)!;
    n += c < 0x80 ? 1 : c < 0x800 ? 2 : c < 0x10000 ? 3 : 4;
  }
  return n;
}

/** What the hub takes as a code: 1 to 64 of A-Z 0-9 _ . : - */
export function reportCode(code: string): string {
  const c = code.toUpperCase().replace(/[^A-Z0-9_.:-]/g, '_').slice(0, 64);
  return c || 'UNKNOWN';
}

/** The raw text of an error, for the context: the core's status and code when it has one. */
function describe(e: unknown): string {
  if (e instanceof Error) {
    const x = e as Error & { status?: unknown; code?: unknown };
    const status = typeof x.status === 'number' ? `${x.status}${typeof x.code === 'string' && x.code ? ` ${x.code}` : ''}: ` : '';
    return `${status}${e.message}`.slice(0, 500);
  }
  return String(e).slice(0, 500);
}

/** The most recent end of the journal, whole lines, within `max` bytes. */
function tail(text: string, max: number): string {
  if (bytes(text) <= max) return text;
  const lines = text.split('\n');
  const kept: string[] = [];
  let n = 0;
  for (let i = lines.length - 1; i >= 0; i--) {
    const b = bytes(lines[i]) + 1;
    if (n + b > max) break;
    kept.push(lines[i]);
    n += b;
  }
  return kept.reverse().join('\n');
}

/** Whether the hub's answer means this report will never be taken. */
function refused(e: unknown): boolean {
  if (!(e instanceof HubError)) return false;
  if (e.status === 429) return e.code === 'REPORT_RATE_LIMITED';
  return e.status >= 400 && e.status < 500 && e.status !== 408;
}

export function createDiagnostics(deps: DiagnosticsDeps) {
  let saved: Saved | null = null;
  let seq = 0;
  let running: Promise<void> = Promise.resolve();
  /** What became of the reports sent or dropped since launch, by id. */
  const results = new Map<string, 'sent' | 'dropped'>();

  function state(): Saved {
    if (saved) return saved;
    try {
      const raw = deps.storage.read();
      const v = raw ? (JSON.parse(raw) as Partial<Saved>) : null;
      saved = {
        v: 1,
        ...(v?.off ? { off: true } : {}),
        queue: Array.isArray(v?.queue) ? v.queue : [],
        recent: v?.recent && typeof v.recent === 'object' ? v.recent : {},
        groups: Array.isArray(v?.groups) ? v.groups : [],
      };
    } catch {
      saved = empty();
    }
    return saved;
  }

  function save() {
    const s = state();
    const now = deps.now();
    for (const [k, at] of Object.entries(s.recent)) if (now - at >= REPORT_ONCE_EVERY_MS) delete s.recent[k];
    try {
      deps.storage.write(JSON.stringify(s));
    } catch {
      // A report that cannot be kept is not worth an error of its own.
    }
  }

  const allowed = () => !deps.blocked() && !state().off;
  const keyOf = (f: Failure) => `${f.stage}:${reportCode(f.code)}`;

  /** Within the hour of the same report: what the screen says, and nothing sent. */
  function repeat(key: string): ReportOutcome | null {
    const at = state().recent[key];
    if (at === undefined || deps.now() - at >= REPORT_ONCE_EVERY_MS) return null;
    return state().queue.some((e) => e.key === key) ? 'queued' : 'sent';
  }

  /** The report, cleaned: nothing of `secrets` is left in it. */
  function build(f: Failure, journal: string, extras: Record<string, unknown>): Queued {
    const secrets = (f.secrets ?? []).filter(Boolean);
    const { app, device } = deps.environment();
    const context: Record<string, unknown> = { network: deps.network(), ...extras, ...(f.context ?? {}) };
    if (f.error !== undefined) context.error = describe(f.error);
    if (f.stage === 'crash_js' && f.error instanceof Error && f.error.stack) context.stack = f.error.stack.slice(0, MAX_STACK);
    let clean = scrubValue(context, secrets) as Record<string, unknown>;
    if (bytes(JSON.stringify(clean)) > MAX_CONTEXT) {
      const { stack: _stack, ...rest } = clean;
      clean = bytes(JSON.stringify(rest)) > MAX_CONTEXT ? { truncated: true } : { ...rest, truncated: true };
    }
    const body: Queued['body'] = {
      occurredAt: new Date(deps.now()).toISOString(),
      stage: f.stage,
      code: reportCode(f.code),
      message: [...scrub(f.message, secrets)].slice(0, MAX_MESSAGE).join(''),
      app,
      device,
      context: clean,
      ...(journal ? { journal: tail(scrub(journal, secrets), MAX_JOURNAL) } : {}),
    };
    // The hub refuses a body over 96 KiB: the journal's oldest lines go first.
    const over = bytes(JSON.stringify(body)) - MAX_BODY;
    if (over > 0 && body.journal) body.journal = tail(body.journal, Math.max(0, bytes(body.journal) - over - 1024));
    return { id: `${deps.now().toString(36)}-${(seq++).toString(36)}`, key: keyOf(f), body };
  }

  /** Written to the file at once, before anything is sent. */
  function enqueue(entry: Queued) {
    const s = state();
    s.queue.push(entry);
    while (s.queue.length > REPORT_QUEUE_MAX) s.queue.shift();
    s.recent[entry.key] = deps.now();
    save();
  }

  async function flushOnce() {
    if (!allowed()) return;
    const s = state();
    while (s.queue.length > 0 && allowed()) {
      const entry = s.queue[0];
      let answer: { id: string; group: string };
      try {
        answer = await deps.send({ installationId: await deps.installationId(), ...entry.body });
      } catch (e) {
        if (!refused(e)) return; // no Internet, a 5xx, the per-address limit: later
        results.set(entry.id, 'dropped');
        s.queue = s.queue.filter((q) => q.id !== entry.id);
        save();
        continue;
      }
      results.set(entry.id, 'sent');
      s.queue = s.queue.filter((q) => q.id !== entry.id);
      if (answer?.group) {
        const g: ReportedGroup = {
          group: answer.group,
          id: answer.id,
          stage: entry.body.stage,
          code: entry.body.code,
          build: entry.body.app.build,
          at: new Date(deps.now()).toISOString(),
        };
        s.groups = [...s.groups.filter((x) => x.group !== g.group), g].slice(-MAX_GROUPS);
      }
      save();
    }
  }

  /** Sends what waits, one flush at a time. */
  function flush(): Promise<void> {
    running = running.then(flushOnce, flushOnce);
    return running;
  }

  async function settle(id: string): Promise<ReportOutcome | null> {
    await flush();
    if (state().queue.some((e) => e.id === id)) return 'queued';
    return results.get(id) === 'sent' ? 'sent' : null;
  }

  async function report(f: Failure): Promise<ReportOutcome | null> {
    if (!allowed()) return null;
    const key = keyOf(f);
    const again = repeat(key);
    if (again) return again;
    // Taken now, so a second failure meanwhile is a repeat.
    state().recent[key] = deps.now();
    const [journal, extras] = await Promise.all([
      deps.journal().catch(() => ''),
      deps.extras().catch(() => ({})),
    ]);
    if (!allowed()) return null; // turned off meanwhile
    const entry = build(f, journal, extras);
    enqueue(entry);
    return settle(entry.id);
  }

  /**
   * A crash: the report is on disk before this returns, for the next launch
   * to send if the app dies now. The journal is added after, when it comes
   * in time; then it is sent.
   */
  function crash(f: Failure): Promise<ReportOutcome | null> {
    try {
      if (!allowed()) return Promise.resolve(null);
      const key = keyOf(f);
      const again = repeat(key);
      if (again) return Promise.resolve(again);
      const entry = build(f, '', {});
      enqueue(entry);
      return (async () => {
        const journal = await deps.journal().catch(() => '');
        const queued = state().queue.find((e) => e.id === entry.id);
        if (journal && queued) {
          queued.body.journal = tail(scrub(journal, f.secrets ?? []), MAX_JOURNAL);
          save();
        }
        return settle(entry.id);
      })();
    } catch {
      return Promise.resolve(null);
    }
  }

  let installed = false;

  return {
    report,
    crash,
    flush,
    /** « Envoyer les rapports d'erreur »: on unless turned off. */
    enabled: () => !state().off,
    /** Off empties the queue and collects nothing more. */
    setEnabled(on: boolean) {
      const s = state();
      if (on) {
        delete s.off;
      } else {
        s.off = true;
        s.queue = [];
        s.recent = {};
      }
      save();
    },
    /** The hub's groups of the reports sent, oldest first (#177). */
    groups: (): ReportedGroup[] => [...state().groups],
    /**
     * A fatal JavaScript error is queued (crash_js, JS_FATAL, with its
     * stack) before React Native's own handler, which still runs.
     */
    installCrashHandler(utils: ErrorUtilsLike | undefined) {
      if (installed || !utils) return;
      installed = true;
      const previous = utils.getGlobalHandler();
      utils.setGlobalHandler((error, isFatal) => {
        if (isFatal) {
          void crash({
            stage: 'crash_js',
            code: 'JS_FATAL',
            message: error instanceof Error ? error.message : String(error),
            error,
          });
        }
        previous?.(error, isFatal);
      });
    },
  };
}

export type Diagnostics = ReturnType<typeof createDiagnostics>;
