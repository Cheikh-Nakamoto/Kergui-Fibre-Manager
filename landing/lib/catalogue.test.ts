// The site takes the passes' prices from the hub (issue #162): the public
// catalogue, the Basic → Max ratio, and no price written in the code.
// Run: node --test lib/catalogue.test.ts
import assert from 'node:assert/strict';
import { readdirSync, readFileSync } from 'node:fs';
import { join, relative, sep } from 'node:path';
import { test } from 'node:test';

import { CATALOGUE_REVALIDATE, CATALOGUE_TAG, publicCatalogue } from './catalogue.ts';
import { basicToMaxHours, offerPrice, type Pass } from './passes.ts';

const hub = 'https://hub.example';
const json =
  (body: unknown, status = 200) =>
  async () =>
    new Response(JSON.stringify(body), { status });

const pass = (code: string, priceXof: number, days = 30): Pass => {
  const [tier, term] = code.split('_') as [Pass['tier'], Pass['term']];
  return { code, tier, term, days, priceXof };
};

test('the catalogue is the hub’s, asked with a short revalidation', async () => {
  let asked = '';
  let init: RequestInit | undefined;
  const cat = await publicCatalogue(hub, async (url, i) => {
    asked = String(url);
    init = i;
    return json({
      passes: [pass('basic_1m', 650), pass('max_1m', 100), { code: 'bogus' }],
      trialDays: 7,
      upgradeRate: { basicXof: 650, maxXof: 100 },
    })();
  });
  assert.equal(asked, 'https://hub.example/licensing/v1/passes');
  assert.equal(init?.next?.revalidate, CATALOGUE_REVALIDATE);
  assert.deepEqual(init?.next?.tags, [CATALOGUE_TAG]);
  assert.ok(CATALOGUE_REVALIDATE > 0 && CATALOGUE_REVALIDATE <= 300);
  assert.deepEqual(
    cat?.passes.map((p) => [p.code, p.priceXof]),
    [
      ['basic_1m', 650],
      ['max_1m', 100],
    ],
  );
  assert.deepEqual(cat?.upgradeRate, { basicXof: 650, maxXof: 100 });
});

test('the hub down, or answering nonsense: no catalogue, so no price shown', async () => {
  assert.equal(
    await publicCatalogue(hub, async () => {
      throw new Error('ECONNREFUSED');
    }),
    null,
  );
  assert.equal(await publicCatalogue(hub, json({ error: {} }, 503)), null);
  assert.equal(await publicCatalogue(hub, async () => new Response('<html>', { status: 200 })), null);
  assert.equal(await publicCatalogue(hub, json({ passes: 'no' })), null);
});

test('the Basic → Max conversion follows the current monthly prices', () => {
  const now = Date.parse('2026-11-30T10:00:00Z');
  const in20Days = new Date(now + 20 * 86400_000).toISOString();
  // 480 h at 650/2000 = 156 h, as the hub's domain test.
  assert.equal(basicToMaxHours(in20Days, { basicXof: 650, maxXof: 2000 }, now), 156);
  // Half: 240 h.
  assert.equal(basicToMaxHours(in20Days, { basicXof: 1000, maxXof: 2000 }, now), 240);
  // No ratio known, or nothing left: nothing.
  assert.equal(basicToMaxHours(in20Days, { basicXof: 0, maxXof: 0 }, now), 0);
  assert.equal(basicToMaxHours(new Date(now - 1000).toISOString(), { basicXof: 650, maxXof: 2000 }, now), 0);
});

test('an offer card shows its 1-month pass, else the cheapest on sale, else nothing', () => {
  const all = [
    pass('basic_1m', 650),
    pass('basic_3m', 1850, 90),
    pass('max_3m', 5700, 90),
    pass('max_12m', 20000, 365),
  ];
  assert.deepEqual(offerPrice(all, 'basic'), { priceXof: 650, days: 30 });
  assert.deepEqual(offerPrice(all, 'max'), { priceXof: 5700, days: 90 });
  assert.equal(offerPrice([], 'max'), null);
});

// No pass price is written in the site's code any more: every one comes from
// the hub. The numbers below are the RFC-006 prices; the few lines that use
// one of them for something else are listed with why.
const root = join(import.meta.dirname, '..');
function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((e) => {
    const p = join(dir, e.name);
    if (e.isDirectory()) return ['node_modules', '.next', 'out'].includes(e.name) ? [] : sources(p);
    return /\.(ts|tsx)$/.test(e.name) && !e.name.endsWith('.test.ts') ? [p] : [];
  });
}
const PRICE =
  /(?<!\d|\d[.,]|\d[\s\u00a0\u202f])(650|1[\s\u00a0\u202f]?850|6[\s\u00a0\u202f]?500|2[\s\u00a0\u202f]?000|5[\s\u00a0\u202f]?700|20[\s\u00a0\u202f]?000)(?!\d|[.,]\d|[\s\u00a0\u202f]\d)/;
const allowed: { path: string; line: string; why: string }[] = [
  { path: 'lib/passes.ts', line: 'COMPLAINT_MAX_MESSAGE = 2000', why: 'a message length' },
  { path: 'app/admin/actions.ts', line: '2 000 caractères', why: 'a message length' },
  { path: 'lib/error-groups.ts', line: 'MAX_NOTE = 2000', why: 'an error group’s note length (#176)' },
  { path: 'app/_components/Motion.tsx', line: 'vh > 2000', why: 'a screen height' },
  {
    path: 'app/admin/(app)/foyers/[id]/passes.tsx',
    line: 'ex. 2000 ; vide si offert',
    why: 'an example amount received by hand',
  },
];

test('no pass price is written in the site', () => {
  const used = new Set<string>();
  const out: string[] = [];
  for (const file of ['app', 'lib'].flatMap((d) => sources(join(root, d)))) {
    const path = relative(root, file).split(sep).join('/');
    readFileSync(file, 'utf8')
      .split('\n')
      .forEach((l, i) => {
        if (!PRICE.test(l)) return;
        const ok = allowed.find((a) => a.path === path && l.includes(a.line));
        if (ok) used.add(ok.line);
        else out.push(`${path}:${i + 1}: ${l.trim()}`);
      });
  }
  assert.deepEqual(out, [], 'prices written in the code');
  assert.deepEqual(
    allowed.filter((a) => !used.has(a.line)).map((a) => a.line),
    [],
    'an exception no line uses any more',
  );
});
