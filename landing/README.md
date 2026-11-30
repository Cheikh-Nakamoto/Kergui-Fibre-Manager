# Kergui website: landing page and back-office

One Next.js app (App Router, `output: 'standalone'`):

- `/`: the landing page (SEO: metadata, Open Graph, sitemap, robots,
  JSON-LD), rendered per request on the server: its header shows « Se
  connecter », or the « Mon compte » icon when the visitor has a customer
  session (the `kg_client` cookie, only read, no call to the hub; issue
  #165). Its offers show the hub's prices (`GET /licensing/v1/passes`,
  `lib/catalogue.ts`), a read cached a minute and dropped at once after an
  edit in « Catalogue ». A hub that does not answer leaves the offers without
  a price, never an old one. The site writes no pass price
  (`lib/catalogue.test.ts` fails on one).
- `/compte`: the customer area. Its session cookie `kg_client` is scoped to
  the whole site (so the header sees it); a session opened before, scoped to
  `/compte`, moves to `/` at its next page view of the area (`proxy.ts`).
- `/admin`: the back-office for the Kergui team (issue #62). It is rendered on
  the server, never indexed, and for platform administrators only. The Next
  server calls the hub's `/api/v1/admin/*` with the admin's session, kept in
  httpOnly cookies (page scripts never see the tokens). Sections: hub health,
  households and members, passes and payments (with a pass granted by hand,
  audited), and the WhatsApp session (link, unlink).
- « Passes et paiements » (`/admin/passes`, issue #97) also lists the passes
  that expire (ending within 7 days, or ended less than 30 days ago; hub
  `GET /api/v1/admin/passes/expiring?status=soon|expired&tier=basic|max&q=`)
  and the renewal figures of a month (hub
  `GET /api/v1/admin/passes/renewals?month=YYYY-MM`): the passes whose end
  date falls in the month, renewed (more days, before or after the end) or
  lost, the rate renewed / (renewed + lost), the Basic and Max passes running,
  the trials converted, and the lost households. Renewals are recorded by the
  hub from the version that ships this page on (a database trigger on the
  subscriptions); before that, only the ends the J-3 WhatsApp reminder
  announced are known, and the page says so for those months. The 12 months
  of revenue come from `GET /api/v1/admin/payments/revenue?by=month`.
- A household's page (`/admin/foyers/{id}`, issue #98) lists the passes of
  the boxes of the number that owns it and acts on them, each gesture with a
  mandatory reason kept in the action log (who, when, what, why) and a push
  to the household's phones, filed in the app's notifications like an
  announcement (and listed in « Messages »' history):
  - `POST /api/v1/admin/households/{tenantId}/passes/renew`
    `{boxId, tier: basic|max, days?: 1..365 (30), reason, amountXof?}`:
    renews or extends a pass by hand, from the current end while it runs
    (Basic time converted when Max is chosen, as a purchase does). With an
    amount it is a `manual` payment (pass code `max_30d`…) counted in the
    revenue; without, a `support` one at 0 F, as the « Geste commercial »
    (`POST /api/v1/admin/passes/grant`, a catalogue pass). The support page's
    « Prolonger » (`…/support/accounts/{id}/extend`) stays the outage
    compensation: days on the tier the box has, no payment row.
  - `POST /api/v1/admin/households/{tenantId}/passes/lifetime`
    `{boxId, tier, reason}`: a pass with no end. The pass running before is
    kept aside, and money paid meanwhile is added to it.
  - `POST /api/v1/admin/households/{tenantId}/passes/lifetime/revoke`
    `{boxId, reason}`: the pass kept aside comes back if it still runs,
    otherwise the box is Free from now.
  - `POST /api/v1/admin/households/{tenantId}/passes/adjust`
    `{boxId, expiresAt? | tier?: basic|max, convert? | stop?: true, reason}`
    (issue #163, « Corriger un pass en cours »): exactly one correction of a
    running pass. `expiresAt` is a new end, earlier or later, ahead of now
    (the page takes a date and an hour in Dakar's time; a past one is
    refused: stop the pass instead); `tier` changes Basic ↔ Max keeping the
    end, or with `convert` turns the time left into the other tier at the
    « 1 mois » prices' ratio (`upgradeRate` on the household's detail, for
    the confirmation); `stop` ends it now, the box Free. No payment is
    written, the renewal ledger skips it (the « Renouvellement » figures do
    not move), and the app's next token says what the pass is now. A
    lifetime pass (its own « Retirer ») and a Google Play subscription
    (Play's to change) answer 409. Each correction is in the action log
    (`PASS_ADJUSTED_BY_ADMIN`: the pass before and after, the reason) and
    pushed to the household. « Passes et paiements » links each running
    pass to it (« Corriger »).

  A lifetime pass gets no expiry reminder, is never in the expiring list nor
  in a month's renewal cohort (the renewal ledger skips the grant), and is
  counted apart among the active passes (`active.lifetime`). Its end date is
  stored as 9999-12-31: the pages and the app show « à vie ». A household
  signed up by e-mail has no number, so no pass: the routes answer 409.
- « Catalogue » (`/admin/catalogue`, issue #162): the six passes (Basic and
  Max, 1, 3 and 12 months) with their price, days and « en vente », edited
  without a redeploy (hub `GET /api/v1/admin/catalogue`,
  `PUT /api/v1/admin/catalogue/{code}` `{priceXof, days, onSale, reason}`:
  100 to 1 000 000 F, 1 to 730 days, a reason of 3 to 500 characters, at
  least one pass of each tier on sale; each edit in the action log). New
  orders take an edit at once, on the site, the customer area and the hub's
  purchase page; an order already opened keeps its price and days, even paid
  later. The Basic → Max conversion follows the « 1 mois » prices. Google
  Play's prices are set in the Play Console, not here.

```sh
npm ci
KERGUI_HUB_URL=http://localhost:8090 npm run dev   # http://localhost:3000
npm run build && npm run lint && npm run typecheck
```

### Phone widths

`npm run check:mobile` loads the pages at 360 and 390 px wide in Chromium
(`playwright-core`) and fails when one scrolls sideways, when a button or a
field is under a 44 px tap target, or when the header does not show « Mon
compte » with a customer session (« Se connecter » without). It runs against
a site already started (`npm run dev`); the public pages need no hub. Use a
local hub and test accounts, never production's:

```sh
npm run check:mobile                     # the public pages, on http://localhost:3000
# BASE_URL=…                              another address of the site
# KG_CLIENT_TOKEN=kgs_…                   adds the customer area, signed in with this session
# KG_ADMIN_EMAIL=… KG_ADMIN_PASSWORD=…    adds the back-office, signed in with this account
# SHOTS=/some/dir                         saves a full-page capture of each page and width
BASE_URL=http://localhost:3165 SHOTS=/tmp/shots npm run check:mobile
```

Chromium is Playwright's (`npx playwright-core install chromium`), or the
one `CHROME=/path/to/chrome` names. The layout's phone rules sit in a
`max-width: 719px` block at the end of `admin.css` and `compte.css`: wider
screens are unchanged.

## Back-office accounts

A back-office account is a hub account with the platform role `ROLE_ADMIN`.
Owners of households never get that role. Create one on the hub's host (it only
writes to the database, so the running hub is not disturbed):

```sh
docker exec -e KERGUI_ADMIN_PASSWORD='at least 12 characters' <hub container> /kergui-hub admin create you@example.org
```

Run it again on an existing account to promote it, or to replace its password.

## Deploy on Dokploy

- Application → source: this repo, **Build type: Dockerfile**, build path `landing/`.
- Container port: **3000**. Domain: the site's domain, HTTPS on.
- **Environment** (runtime): `KERGUI_HUB_URL`, the hub as this container
  reaches it (its internal Dokploy address, or its public URL).
- **Build arguments** (baked into the landing page, so redeploy after changing them):

| Argument | Example | Use |
|---|---|---|
| `NEXT_PUBLIC_SITE_URL` | `https://kergui.sn` | canonical links, sitemap, Open Graph |
| `NEXT_PUBLIC_HUB_URL` | `https://hub.kergui.sn` | the « Prendre un pass » button (`/licensing/v1/buy`) |
| `NEXT_PUBLIC_PLAY_URL` | Play Store link | shows the Google Play button (empty: hidden) |
| `NEXT_PUBLIC_BUY_ENABLED` | `true` | shows « Prendre un pass » (only once the hub's licensing, NabooPay and WhatsApp are on) |
| `NEXT_PUBLIC_APK_URL` | a direct `.apk` link | optional: by default the button hits `/telecharger`, which downloads the newest APK of the GitHub releases |

The content of the landing page (offers, FAQ, links) lives in `lib/site.ts`.
Prices are shown on the web only: the Play app itself shows none (V1 rule).
