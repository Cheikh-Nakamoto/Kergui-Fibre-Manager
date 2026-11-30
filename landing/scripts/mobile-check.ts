// Phone-width check of the site (issue #165): every page at 360 and 390 px
// must not scroll sideways (document.documentElement.scrollWidth <=
// innerWidth), and the header shows « Mon compte » with a customer session,
// « Se connecter » without one.
//
//   npm run dev                       # the site, on http://localhost:3000
//   npm run check:mobile              # the public pages
//
// Options (environment):
//   BASE_URL=http://localhost:3165    the site (default http://localhost:3000)
//   WIDTHS=360,390                    the widths checked (default 360,390)
//   SHOTS=/some/dir                   also saves a full-page capture per page and width
//   KG_CLIENT_TOKEN=kgs_…             also checks the customer area, signed in with this session
//   KG_ADMIN_EMAIL / KG_ADMIN_PASSWORD  also checks the back-office, signed in with this account
//
// Use a local hub and test accounts only, never production's.
// Chromium: Playwright's (`npx playwright-core install chromium`), or set CHROME=/path/to/chrome.

import { mkdirSync } from 'node:fs';
import { join } from 'node:path';
import { chromium, type Browser, type BrowserContext, type Page } from 'playwright-core';

const base = (process.env.BASE_URL || 'http://localhost:3000').replace(/\/+$/, '');
const widths = (process.env.WIDTHS || '360,390').split(',').map((w) => Number(w.trim())).filter((w) => w > 0);
const shots = process.env.SHOTS || '';
const clientToken = process.env.KG_CLIENT_TOKEN || '';
const adminEmail = process.env.KG_ADMIN_EMAIL || '';
const adminPassword = process.env.KG_ADMIN_PASSWORD || '';

type Measure = { scrollWidth: number; innerWidth: number; cut: string[]; small: string[] };
// cut: text past the screen's edge (reported); small: under 44 px (fails).

const failures: string[] = [];

/**
 * How wide the page is; the elements with text that stick out of the screen
 * (cut by a parent, not inside a scrolling box); and the controls smaller
 * than a 44 px tap target.
 */
async function measure(page: Page): Promise<Measure> {
  return page.evaluate(() => {
    const vw = window.innerWidth;
    const name = (el: Element) => {
      const cls = typeof el.className === 'string' && el.className ? '.' + el.className.trim().split(/\s+/).join('.') : '';
      const text = (el.textContent ?? '').trim().replace(/\s+/g, ' ').slice(0, 24);
      return `${el.tagName.toLowerCase()}${cls}${text ? ` «${text}»` : ''}`;
    };
    const inScroller = (el: Element | null): boolean => {
      for (let p = el; p && p !== document.body; p = p.parentElement) {
        const o = getComputedStyle(p).overflowX;
        if (o === 'auto' || o === 'scroll') return true;
      }
      return false;
    };
    const shown = (el: Element) => {
      const cs = getComputedStyle(el);
      return cs.visibility !== 'hidden' && cs.opacity !== '0' && cs.pointerEvents !== 'none' && !el.closest('[aria-hidden="true"]');
    };
    const cut: string[] = [];
    for (const el of Array.from(document.body.querySelectorAll('h1, h2, h3, p, li, label, a, button, td, th, input, select, textarea'))) {
      const r = el.getBoundingClientRect();
      if (r.width === 0 || r.height === 0 || !shown(el)) continue;
      if ((r.right > vw + 1 || r.left < -1) && !inScroller(el.parentElement)) cut.push(`${name(el)} [${Math.round(r.left)}…${Math.round(r.right)}]`);
    }
    const small: string[] = [];
    const targets =
      'button, select, textarea, input:not([type=hidden]):not([type=radio]):not([type=checkbox]), ' +
      'a.k-btn, a.cl-btn:not(.link), a.bo-btn, .bo-nav a, .k-top-actions a, summary';
    for (const el of Array.from(document.querySelectorAll(targets))) {
      const r = el.getBoundingClientRect();
      if (r.width === 0 || r.height === 0 || !shown(el)) continue;
      if (el.matches('.cl-btn.link')) continue; // styled as a text link
      if (r.height < 43.5 || r.width < 43.5) small.push(`${name(el)} ${Math.round(r.width)}×${Math.round(r.height)}`);
    }
    // Text that runs out of its card (into the next one, or cut by it).
    for (const el of Array.from(document.querySelectorAll('.bo-stat > *, .bo-card strong, .cl-card strong, .cl-box strong'))) {
      const card = el.parentElement?.closest('.bo-stat, .bo-card, .cl-card, .cl-box');
      if (!card || inScroller(el.parentElement)) continue;
      const r = el.getBoundingClientRect();
      const c = card.getBoundingClientRect();
      if (r.width && (r.right > c.right + 1 || r.left < c.left - 1)) cut.unshift(`${name(el)} squeezed out of its card`);
    }
    // A header squeezed: the wordmark's content runs out of its box, under the buttons.
    for (const el of Array.from(document.querySelectorAll('.k-brand, .bo-brand'))) {
      if (el.scrollWidth > el.clientWidth + 1) cut.unshift(`${name(el)} squeezed (${el.scrollWidth} > ${el.clientWidth})`);
    }
    return { scrollWidth: document.documentElement.scrollWidth, innerWidth: vw, cut: cut.slice(0, 6), small };
  });
}

async function check(ctx: BrowserContext, path: string, width: number, name: string): Promise<Page> {
  const page = await ctx.newPage();
  await page.setViewportSize({ width, height: 800 });
  const res = await page.goto(base + path, { waitUntil: 'networkidle' });
  // The home page reveals its sections as they scroll into view: go down the
  // whole page, then back up, and let the entrance animations end.
  await page.evaluate(async () => {
    for (let y = 0; y < document.documentElement.scrollHeight; y += 500) {
      window.scrollTo({ top: y, behavior: 'instant' });
      await new Promise((r) => setTimeout(r, 120));
    }
    window.scrollTo({ top: 0, behavior: 'instant' });
  });
  await page.waitForTimeout(1200);
  const status = res?.status() ?? 0;
  const m = await measure(page);
  const label = `${String(width).padStart(3)} px  ${path}`;
  const problems: string[] = [];
  if (status >= 500 && path !== '/telecharger') problems.push(`HTTP ${status}`);
  if (m.scrollWidth > m.innerWidth) problems.push(`scrolls sideways (${m.scrollWidth} > ${m.innerWidth})`);
  if (m.small.length) problems.push(`tap targets under 44 px: ${m.small.join(', ')}`);
  const squeezed = m.cut.filter((c) => c.includes(' squeezed '));
  if (squeezed.length) problems.push(`overlaps: ${squeezed.join(', ')}`);
  for (const p of problems) failures.push(`${label}: ${p}`);
  console.log(`${problems.length ? 'FAIL' : 'ok  '} ${label}${problems.length ? `  ${problems.join('; ')}` : ''}`);
  if (m.cut.length) console.log(`       cut at the screen's edge: ${m.cut.join(', ')}`);
  if (shots) {
    mkdirSync(shots, { recursive: true });
    await page.screenshot({ path: join(shots, `${width}-${name}.png`), fullPage: true });
  }
  return page;
}

/** The first link of a list page that matches, for the detail pages (a household, a complaint…). */
async function firstLink(ctx: BrowserContext, path: string, pattern: RegExp): Promise<string | null> {
  const page = await ctx.newPage();
  await page.goto(base + path, { waitUntil: 'networkidle' });
  const hrefs = await page.$$eval('a[href]', (as) => as.map((a) => a.getAttribute('href') ?? ''));
  await page.close();
  return hrefs.find((h) => pattern.test(h)) ?? null;
}

async function header(browser: Browser) {
  const host = new URL(base).hostname;
  const anon = await browser.newContext();
  const p1 = await anon.newPage();
  await p1.goto(base + '/', { waitUntil: 'domcontentloaded' });
  const signIn = await p1.locator('header.k-top a[href="/compte"]', { hasText: 'Se connecter' }).count();
  const icon1 = await p1.locator('header.k-top a[aria-label="Mon compte"]').count();
  if (signIn !== 1 || icon1 !== 0) failures.push('header without a session: « Se connecter » expected, no « Mon compte » icon');
  await anon.close();

  const signed = await browser.newContext();
  await signed.addCookies([{ name: 'kg_client', value: clientToken || 'kgs_test', domain: host, path: '/' }]);
  const p2 = await signed.newPage();
  await p2.goto(base + '/', { waitUntil: 'domcontentloaded' });
  const icon2 = await p2.locator('header.k-top a[href="/compte"][aria-label="Mon compte"]').count();
  const signIn2 = await p2.locator('header.k-top', { hasText: 'Se connecter' }).count();
  if (icon2 !== 1 || signIn2 !== 0) failures.push('header with a session: the « Mon compte » icon expected, no « Se connecter »');
  await signed.close();
  console.log(`header: ${failures.some((f) => f.startsWith('header')) ? 'FAIL' : 'ok'}`);
}

async function main() {
  const browser = await chromium.launch({ executablePath: process.env.CHROME || undefined });
  try {
    await header(browser);

    const pub = await browser.newContext();
    const publicPages: [string, string][] = [
      ['/', 'accueil'],
      ['/telecharger', 'telecharger'],
      ['/compte/connexion', 'compte-connexion'],
      ['/compte/retour', 'compte-retour'],
      ['/compte/retour?status=error', 'compte-retour-erreur'],
      ['/admin/login', 'admin-login'],
    ];
    for (const w of widths) for (const [path, name] of publicPages) await (await check(pub, path, w, name)).close();
    await pub.close();

    if (clientToken) {
      const host = new URL(base).hostname;
      const ctx = await browser.newContext();
      await ctx.addCookies([
        { name: 'kg_client', value: clientToken, domain: host, path: '/' },
        { name: 'kg_client_phone', value: '+221771234567', domain: host, path: '/compte' },
      ]);
      const pages: [string, string][] = [
        ['/', 'accueil-connecte'],
        ['/compte', 'compte'],
        ['/compte/acheter', 'compte-acheter'],
        ['/compte/probleme', 'compte-probleme'],
      ];
      for (const w of widths) for (const [path, name] of pages) await (await check(ctx, path, w, name)).close();
      await ctx.close();
    }

    if (adminEmail && adminPassword) {
      const ctx = await browser.newContext();
      const login = await ctx.newPage();
      await login.goto(base + '/admin/login');
      await login.fill('input[name=email]', adminEmail);
      await login.fill('input[name=password]', adminPassword);
      await Promise.all([login.waitForURL((u) => !u.pathname.startsWith('/admin/login')), login.click('button[type=submit]')]);
      await login.close();
      const pages: [string, string][] = [
        ['/admin', 'admin'],
        ['/admin/foyers', 'admin-foyers'],
        ['/admin/passes', 'admin-passes'],
        ['/admin/catalogue', 'admin-catalogue'],
        ['/admin/paiements', 'admin-paiements'],
        ['/admin/plaintes', 'admin-plaintes'],
        ['/admin/support', 'admin-support'],
        ['/admin/versions', 'admin-versions'],
        ['/admin/whatsapp', 'admin-whatsapp'],
        ['/admin/journal', 'admin-journal'],
        ['/admin/messages', 'admin-messages'],
      ];
      // The detail pages, reached from a list (or from a page found before).
      const details: [string, RegExp, string][] = [
        ['/admin/foyers', /^\/admin\/foyers\/[^/?]+$/, 'admin-foyer'],
        ['/admin/plaintes', /^\/admin\/plaintes\/[^/?]+$/, 'admin-plainte'],
        ['admin-plainte', /^\/admin\/support\/[^/?]+$/, 'admin-support-compte'],
      ];
      for (const [from, re, name] of details) {
        const source = from.startsWith('/') ? from : pages.find(([, n]) => n === from)?.[0];
        const href = source ? await firstLink(ctx, source, re) : null;
        if (href) pages.push([href, name]);
        else console.log(`--   no ${name} page to check (${from} links to none)`);
      }
      for (const w of widths) for (const [path, name] of pages) await (await check(ctx, path, w, name)).close();
      await ctx.close();
    }
  } finally {
    await browser.close();
  }

  if (failures.length) {
    console.error(`\n${failures.length} problem(s):\n- ${failures.join('\n- ')}`);
    process.exit(1);
  }
  console.log('\nNo page scrolls sideways.');
}

await main();
