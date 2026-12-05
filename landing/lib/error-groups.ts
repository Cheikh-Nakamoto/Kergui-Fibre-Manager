// The app's error reports as the back-office's « Erreurs » pages read them
// (issue #176): the groups the hub makes of them (#174), their reports, and
// what an admin decides. Safe on both server and client. Everything in a
// report was sent by an anonymous phone: the pages show it as text only.

// --- shapes of internal/hub/diagnostics ----------------------------------------------

export type ErrorGroupStatus = 'new' | 'fixing' | 'fixed' | 'ignored';

/** One platform, stage and code (GET /api/v1/admin/diagnostics/groups). */
export type ErrorGroup = {
  id: string;
  /** « android/reach/LOCAL_NETWORK_DENIED ». */
  fingerprint: string;
  platform: string;
  stage: string;
  code: string;
  /** « stage · code » until an admin renames it. */
  title: string;
  status: ErrorGroupStatus | string;
  /** The build an admin said fixes it; 0 for none. Kept when the group comes back. */
  fixedInBuild: number;
  note: string;
  firstSeen: string;
  lastSeen: string;
  minBuild: number;
  maxBuild: number;
  /** Every report ever received, the purged ones included. */
  reports: number;
  /** Counted on the reports kept: the last 24 hours, and the distinct installations. */
  reports24h: number;
  phones: number;
};

/** One report, scrubbed by the app and again by the hub. */
export type ErrorReport = {
  id: string;
  groupId: string;
  installationId: string;
  accountId?: string;
  stage: string;
  code: string;
  message: string;
  app: { version: string; build: number; channel: string };
  device: { platform: string; os: string; manufacturer: string; model: string; locale: string };
  /** A JSON object; the app puts the network's kind in it, among others. */
  context: Record<string, unknown>;
  journal: string;
  occurredAt: string;
  createdAt: string;
};

export type ErrorGroups = { groups: ErrorGroup[] };

/** GET /api/v1/admin/diagnostics/groups/{id}: the group and its last 50 reports, newest first. */
export type ErrorGroupDetail = { group: ErrorGroup; reports: ErrorReport[] };

/** POST /api/v1/admin/diagnostics/groups/{id}/status. */
export type ErrorGroupChange = { status: ErrorGroupStatus; fixedInBuild?: number; title?: string; note?: string };

/** What a form gives: the hub's body, or why not. */
export type Checked = { body: ErrorGroupChange } | { error: string };

// --- the words ------------------------------------------------------------------------

export const errorStatusLabel: Record<string, string> = {
  new: 'Nouveau',
  fixing: 'En cours',
  fixed: 'Corrigé',
  ignored: 'Ignoré',
};

/** The pill's tone of a group's status. */
export const errorStatusTone: Record<string, string> = { new: 'warn', fixing: '', fixed: 'ok', ignored: 'off' };

/** The app's steps where a failure is reported (internal/hub/diagnostics Stages). */
export const stageLabel: Record<string, string> = {
  permission: 'Autorisation du téléphone',
  reach: 'Accès à la box',
  tls: 'Connexion sécurisée',
  login: 'Connexion à la box',
  first_password: 'Premier mot de passe',
  setup: 'Configuration',
  session: 'Session',
  boot: 'Démarrage',
  crash_js: 'Plantage (JavaScript)',
  crash_native: 'Plantage (natif)',
};

/** How the reporting build reached the phone. */
export const channelLabel: Record<string, string> = { play: 'Play Store', website: 'Site (APK)', dev: 'Développement' };

/** The app's network kinds (mobile/src/diagnostics/environment.ts networkKind). */
const networkKinds: Record<string, string> = {
  wifi: 'Wi-Fi',
  cellular: 'Données mobiles',
  ethernet: 'Ethernet',
  other: 'Autre',
  none: 'Aucun réseau',
  unknown: 'non déterminé',
};

/** The list's filter, in its order; « all » asks the hub for every status. */
export const errorFilters: { value: string; label: string }[] = [
  { value: 'new', label: 'Nouveaux' },
  { value: 'fixing', label: 'En cours' },
  { value: 'fixed', label: 'Corrigés' },
  { value: 'ignored', label: 'Ignorés' },
  { value: 'all', label: 'Tous' },
];

/** The filter a query string asks for (« Nouveaux » by default), and the hub's status for it. */
export function errorFilter(status?: string): { value: string; query: string } {
  const f = errorFilters.find((x) => x.value === status) ?? errorFilters[0];
  return { value: f.value, query: f.value === 'all' ? '' : f.value };
}

// --- a group --------------------------------------------------------------------------

/** « 38 », « 38 → 41 », « — » before any build. */
export function buildRange(min: number, max: number): string {
  if (!min && !max) return '—';
  return min === max ? String(min) : `${min} → ${max}`;
}

/**
 * A group fixed in a build and reported again from it or a later one is new
 * again, and the hub keeps the build it was fixed in (#174): new with a
 * fixed build is a regression nobody has taken yet.
 */
export function isRegression(g: Pick<ErrorGroup, 'status' | 'fixedInBuild'>): boolean {
  return g.status === 'new' && g.fixedInBuild > 0;
}

/** A group as a line of the list reads it. */
export function groupView(g: ErrorGroup) {
  return {
    title: g.title.trim() || `${g.stage} · ${g.code}`,
    stage: stageLabel[g.stage] ?? g.stage,
    code: g.code,
    builds: buildRange(g.minBuild, g.maxBuild),
    status: g.status === 'fixed' ? `Corrigé dans le build ${g.fixedInBuild}` : (errorStatusLabel[g.status] ?? g.status),
    tone: errorStatusTone[g.status] ?? '',
    regression: isRegression(g),
  };
}

// --- what an admin decides --------------------------------------------------------------

/** The hub's bounds (internal/hub/diagnostics): MaxTitle, MaxNote, releases' MaxBuild. */
export const MAX_TITLE = 120;
export const MAX_NOTE = 2000;
const MAX_BUILD = 2_100_000_000;

/** « En cours », « Corrigé dans le build N » (the build required) or « Ignorer ». */
export function statusChange(op: string, build: string): Checked {
  if (op === 'fixing' || op === 'ignored') return { body: { status: op } };
  if (op !== 'fixed') return { error: 'Statut invalide.' };
  const b = build.trim();
  const n = Number(b);
  if (!/^\d+$/.test(b) || n < 1 || n > MAX_BUILD) return { error: 'Indiquez le build qui corrige cette erreur (un nombre, 1 ou plus).' };
  return { body: { status: 'fixed', fixedInBuild: n } };
}

/**
 * The title and the note, the group's status kept: the hub wants a status
 * with every change, and the build with « fixed ». An empty title goes back
 * to « stage · code ».
 */
export function detailsChange(g: Pick<ErrorGroup, 'status' | 'fixedInBuild'>, title: string, note: string): Checked {
  const t = title.trim();
  const n = note.trim();
  if ([...t].length > MAX_TITLE) return { error: `Le titre fait ${MAX_TITLE} caractères au plus.` };
  if ([...n].length > MAX_NOTE) return { error: `La note fait ${MAX_NOTE} caractères au plus.` };
  const status = g.status as ErrorGroupStatus;
  return {
    body: status === 'fixed' ? { status, fixedInBuild: g.fixedInBuild, title: t, note: n } : { status, title: t, note: n },
  };
}

// --- a report ---------------------------------------------------------------------------

/** « OPPO CPH2307 »: the maker, unless the model already starts with it, then the model. */
export function phoneLabel(d: ErrorReport['device']): string {
  const maker = d.manufacturer.trim();
  const model = d.model.trim();
  const name = maker && model.toLowerCase().startsWith(maker.toLowerCase()) ? model : `${maker} ${model}`.trim();
  return name || '—';
}

/** « Android 14 », « iOS 18.1 ». */
export function osLabel(d: ErrorReport['device']): string {
  const system = d.platform === 'ios' ? 'iOS' : d.platform === 'android' ? 'Android' : d.platform;
  return `${system} ${d.os.trim()}`.trim();
}

/** The network's kind the app sent in the context, in words. */
export function networkLabel(context: Record<string, unknown>): string {
  const n = context?.network;
  if (typeof n !== 'string' || !n) return '—';
  return networkKinds[n] ?? n;
}

/** The context as indented JSON, to read in a monospace block. */
export function prettyContext(context: Record<string, unknown>): string {
  return JSON.stringify(context ?? {}, null, 2);
}

/** « kergui-journal-reach-local_network_denied-build38-20261203-101507.txt »: letters, digits, - and _ only. */
export function journalFileName(r: Pick<ErrorReport, 'id' | 'stage' | 'code' | 'app' | 'occurredAt'>): string {
  const safe = (s: string) =>
    s
      .toLowerCase()
      .replace(/[^a-z0-9_]+/g, '-')
      .replace(/^-+|-+$/g, '');
  const at = new Date(r.occurredAt);
  const when = Number.isNaN(at.getTime())
    ? safe(r.id.slice(0, 8))
    : at.toISOString().slice(0, 19).replace(/-/g, '').replace('T', '-').replace(/:/g, '');
  return `kergui-journal-${safe(r.stage)}-${safe(r.code)}-build${r.app.build}-${when}.txt`;
}
