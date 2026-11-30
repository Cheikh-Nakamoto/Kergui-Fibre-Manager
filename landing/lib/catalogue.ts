// The passes' public catalogue, as the hub sells them now (issue #162): the
// prices are edited in the back-office, so the site writes none. The home
// page's offers and the customer area's purchase read it here, revalidated
// every CATALOGUE_REVALIDATE seconds, and at once after an edit from the
// back-office (CATALOGUE_TAG). When the hub does not answer, null: the pages
// then show no price rather than a stale one.

import type { Catalogue, Pass } from './passes.ts';

/** How long a catalogue read is reused, in seconds. */
export const CATALOGUE_REVALIDATE = 60;

/** The cache tag of the catalogue read: the back-office's edit expires it. */
export const CATALOGUE_TAG = 'catalogue';

type Fetch = (url: string, init?: RequestInit) => Promise<Response>;

const TIERS = new Set(['basic', 'max']);
const TERMS = new Set(['1m', '3m', '12m']);

function isPass(p: unknown): p is Pass {
  const v = p as Partial<Pass> | null;
  return (
    !!v &&
    typeof v.code === 'string' &&
    TIERS.has(String(v.tier)) &&
    TERMS.has(String(v.term)) &&
    Number.isInteger(v.days) &&
    Number.isInteger(v.priceXof) &&
    (v.priceXof as number) > 0
  );
}

export async function publicCatalogue(hub: string, get: Fetch = fetch): Promise<Catalogue | null> {
  let res: Response;
  try {
    res = await get(`${hub}/licensing/v1/passes`, {
      next: { revalidate: CATALOGUE_REVALIDATE, tags: [CATALOGUE_TAG] },
    });
  } catch {
    return null;
  }
  if (!res.ok) return null;
  let body: { passes?: unknown; trialDays?: unknown; upgradeRate?: { basicXof?: unknown; maxXof?: unknown } };
  try {
    body = (await res.json()) as typeof body;
  } catch {
    return null;
  }
  if (!Array.isArray(body.passes)) return null;
  const rate = body.upgradeRate ?? {};
  return {
    passes: body.passes.filter(isPass),
    trialDays: typeof body.trialDays === 'number' ? body.trialDays : 7,
    upgradeRate: {
      basicXof: typeof rate.basicXof === 'number' ? rate.basicXof : 0,
      maxXof: typeof rate.maxXof === 'number' ? rate.maxXof : 0,
    },
  };
}
