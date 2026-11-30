// Shapes and helpers of the customer area, safe on both server and client.

// --- shapes of internal/hub/licensing/handler ------------------------------------

export type Subscription = {
  boxId: string;
  tier: string;
  effectiveTier: string;
  active: boolean;
  expiresAt: string;
  channel: 'prepaid' | 'play';
  /** A pass with no end (issue #98): expiresAt is 9999-12-31, nothing to buy. */
  lifetime?: boolean;
};

export type CustomerPayment = {
  id: string;
  provider: string;
  boxId?: string;
  pass: string;
  amountXof: number;
  status: string;
  createdAt: string;
  creditedAt?: string;
  waiting?: boolean;
};

export type Trial = {
  state: 'available' | 'pending' | 'running' | 'used';
  boxId?: string;
  days: number;
  requestedAt?: string;
  startedAt?: string;
  endsAt?: string;
};

export type Pass = { code: string; tier: 'basic' | 'max'; term: '1m' | '3m' | '12m'; days: number; priceXof: number };

/** The Basic → Max ratio: the current monthly prices, Basic 1 month and Max 1 month (issue #162). */
export type UpgradeRate = { basicXof: number; maxXof: number };

/** GET /licensing/v1/passes: the passes on sale now, at the prices edited in the back-office. */
export type Catalogue = { passes: Pass[]; trialDays: number; upgradeRate: UpgradeRate };

export const termLabel: Record<string, string> = { '1m': '1 mois', '3m': '3 mois', '12m': '12 mois' };

/** « Max · 3 mois » for a pass code such as max_3m. */
export function passName(code: string): string {
  const [tier, term] = code.split('_');
  if (code === 'max_trial') return 'Essai Max · 7 jours';
  const t = tier === 'max' ? 'Max' : tier === 'basic' ? 'Basic' : tier;
  return term ? `${t} · ${termLabel[term] ?? term}` : t;
}

/**
 * The Max time a running Basic converts into on an upgrade, as the hub
 * computes it (domain.ConvertBasicToMax): what is left times the Basic
 * monthly price over the Max one, rounded down to the hour. No ratio, no
 * conversion shown.
 */
export function basicToMaxHours(expiresAt: string, rate: UpgradeRate, now = Date.now()): number {
  if (!(rate.basicXof > 0 && rate.maxXof > 0)) return 0;
  const secs = Math.max(0, Math.floor((new Date(expiresAt).getTime() - now) / 1000));
  return Math.floor(Math.floor((secs * rate.basicXof) / rate.maxXof) / 3600);
}

/**
 * The Basic hours a Max pass ending at expiresAt is worth at now, as a
 * correction from the back-office converts it (issue #163,
 * domain.ConvertMaxToBasic): what is left times the Max monthly price over
 * the Basic one, rounded down to the hour.
 */
export function maxToBasicHours(expiresAt: string, rate: UpgradeRate, now = Date.now()): number {
  if (!(rate.basicXof > 0 && rate.maxXof > 0)) return 0;
  const secs = Math.max(0, Math.floor((new Date(expiresAt).getTime() - now) / 1000));
  return Math.floor(Math.floor((secs * rate.maxXof) / rate.basicXof) / 3600);
}

/** A time as a datetime-local field holds it, in Dakar's time (UTC all year): 2026-12-05T18:00. */
export function dakarInput(iso: string): string {
  return new Date(iso).toISOString().slice(0, 16);
}

/** A datetime-local value typed in Dakar's time, as an RFC 3339 time; '' when it is no date. */
export function fromDakarInput(value: string): string {
  const m = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})$/.exec(value.trim());
  if (!m) return '';
  const [y, mo, d, h, mi] = m.slice(1).map(Number);
  const t = new Date(Date.UTC(y, mo - 1, d, h, mi));
  const same = t.getUTCFullYear() === y && t.getUTCMonth() === mo - 1 && t.getUTCDate() === d && t.getUTCHours() === h;
  return same ? t.toISOString().replace('.000Z', 'Z') : '';
}

/**
 * The price an offer card shows for a tier: its 1-month pass when it is on
 * sale, else its cheapest pass on sale; null when the hub listed none (or did
 * not answer), and the card then shows no price.
 */
export function offerPrice(passes: readonly Pass[], tier: 'basic' | 'max'): { priceXof: number; days: number } | null {
  const list = passes.filter((p) => p.tier === tier);
  const pick = list.find((p) => p.term === '1m') ?? [...list].sort((a, b) => a.priceXof - b.priceXof)[0];
  return pick ? { priceXof: pick.priceXof, days: pick.days } : null;
}

// --- complaints, as the customer sees them (internal/hub/complaints, issue #85) ---

export type ComplaintCategory = 'paiement' | 'box' | 'application' | 'autre';

/** In the order the form shows them. */
export const COMPLAINT_CATEGORIES: readonly ComplaintCategory[] = ['paiement', 'box', 'application', 'autre'];

/** A message of the thread, in characters (the hub's MaxMessage). */
export const COMPLAINT_MAX_MESSAGE = 2000;

/** One message of the thread: the customer's, or Kergui's answer. */
export type CustomerComplaintMessage = {
  id: number;
  from: 'customer' | 'admin';
  /** Where it was written: app, web, whatsapp, backoffice. */
  channel: string;
  body: string;
  at: string;
};

/** GET /licensing/v1/complaints: the customer's complaints, newest first, with their thread. */
export type CustomerComplaint = {
  id: string;
  number: number;
  source: 'app' | 'web' | 'whatsapp';
  category: ComplaintCategory;
  status: 'open' | 'answered' | 'closed';
  createdAt: string;
  updatedAt: string;
  closedAt?: string;
  hasJournal: boolean;
  messages?: CustomerComplaintMessage[];
};
