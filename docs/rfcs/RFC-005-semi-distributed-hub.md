# RFC-005 — Semi-distributed hub (v2)

- Status: **Accepted** — H0, H1 and H2 implemented (`cmd/kergui-hub`, `internal/hub`,
  `internal/trust`, `internal/agent`)
- Supersedes: [RFC-003](RFC-003-mobile-app.md) for the v2 hub. RFC-003's server-on-the-LAN design is
  replaced by a central hub plus relays.
- Builds on: [RFC-004](RFC-004-standalone-mobile-app.md). The v1 stand-alone app keeps working unchanged
  without a hub account.
- Kernel: [github.com/agile-factory/kernel](https://github.com/agile-factory/kernel)
  (docs: https://kernel-docs.cheikhmodiouf.org/)

## Context

The v1 app only reaches the router from the home Wi-Fi. v2 adds remote use, centred on the
household's owner:

- see the connected devices;
- a **WhatsApp alert** when a new device joins;
- block it;
- cut the Internet;
- turn another SSID on;
- see the consumption.

All of this works from anywhere, as long as **one phone of the household stays on the home
Wi-Fi** with the app connected to the hub. The owner can keep router access to themself; the
other phones then only act as **relays** when the owner is away.

Constraints:

| # | Constraint |
|---|---|
| C1 | **Nothing can reach the box from outside.** The F6600P is on DS-Lite (no public IPv4, no VPN server), so relays dial out. |
| C2 | **The box allows one admin session.** A new login evicts the previous one. |
| C3 | **The audience** (Senegal) is mostly non-technical and often has no PC at home. Everything is set up from the app; the default relay is a phone. |
| C4 | **The app is complete on Android and iOS.** Only *background* relaying differs (see Relays). |
| C5 | **Keep the core's rules:** credentials never returned to a UI nor logged, writes confirmed and read back, endpoints `UNVERIFIED` until proven. |
| C6 | **The ZTE F6600P is the reference box**, and the whole app already runs on it. The hub and the relay stay adapter-agnostic: they speak the `httpapi` JSON API. |
| C7 | **The hub is included in the app price.** No in-app purchase; the kernel's billing module is out of scope. |

## Decision

```
 Owner on 4G (app)              WhatsApp (alert + reply "1" = block)
        │ HTTPS + kernel JWT              ▲│
        ▼                                 │▼
 ┌──────────── Hub (VPS, Postgres) ──────────────────────┐
 │ kernel: auth · tenant · membership · audit · events  │
 │ hub: agents · relay · inventory · alerts · routerapi │
 └────────────▲──────────────────────────────────────────┘
              │ outbound HTTPS long-poll (the relay calls the hub)
   ┌──────────┴───────────┐   one active relay per household (lease)
   │ Active relay on LAN  │   Android: foreground service + mobilecore
   │                      │   iPhone: app open; background via Local Push Connectivity
   │                      │   optional: dedicated phone, or PC (kergui serve --hub)
   └──────────┬───────────┘
              │ HTTPS on the LAN, pinned certificate (v1)
         ZTE F6600P
```

A relay runs commands through the **same in-memory `httpapi` handler** as
`mobilecore.Core.Request`. A remote command is therefore `{method, path, body}` → `{status, body}`;
no new RPC surface.

### Hub = kernel + hub modules, Postgres only

`cmd/kergui-hub` composes the kernel modules (`internal/hub/app`) and, from H1, the hub modules.

- **Kernel modules used:**

  | Module | Role in the hub |
  |---|---|
  | `auth` | rotating refresh and the token signer; the app signs in with a WhatsApp-verified number instead of its e-mail signup (see "Hub identity as built") |
  | `tenant` | a household = a tenant, with JSONB settings |
  | `membership` | e-mail invites; roles `ROLE_OWNER/ADMIN/VIEWER` |
  | `audit` | who blocked what |
  | `events` | transactional outbox, at least once |
  | `notification` | e-mail |
  | `ratelimit`, `health`, middlewares | HTTP plumbing |

- **Not in the kernel, built in the hub:**
  - device tokens (`platform/apikey` is an empty README);
  - WhatsApp (the kernel only has e-mail, and an SMS port for B2B2C);
  - relaying;
  - device inventory;
  - `router:*` permissions (the kernel's role map is unexported).
- **The kernel needs Postgres (pgx).** It is linked only into `cmd/kergui-hub` and `internal/hub/...`;
  `tests/architecture_test.go` fails if the CLI, the LAN server, `mobilecore` or any other internal
  package pulls it in.

### Relays

- **Android:** relays continuously from a foreground service. `dataSync` is capped at 6 h / 24 h from
  Android 15, so the service uses `connectedDevice`.
- **iPhone:** relays while the app is open. iOS suspends apps a few seconds after they leave the
  screen and has no foreground-service equivalent.
- **iPhone in the background:** `NEAppPushProvider` (Local Push Connectivity), an extension iOS starts
  only on the configured SSIDs. Its entitlement must be granted by Apple; a spike is planned for H3.
- **Rejected for iPhone background relaying:**
  - a VPN extension: Apple reserves VPN apps for organisation accounts (guideline 5.4), and the VPN icon
    would show permanently;
  - silent pushes and `BGAppRefreshTask`: too throttled for alerts.
- **Optional:** a dedicated phone left plugged in at home, or `kergui serve --hub` on a PC. The PC
  relay is also the integration test bench.

### Design rules

1. **One router session per household.**
   - The hub grants a 60 s lease, renewed by a heartbeat every 20 s, to one eligible relay.
   - Priority: dedicated relay, then the owner's phone, then the others.
   - Standby relays never log in to the box.
   - The relay bounds every box operation (login, command, snapshot, auto-reject, cut / restore,
     SSID change) to its own lease deadline: the time it sent the granting heartbeat plus the
     heartbeat's `ttl` (`ttlMs`, else `ttlSeconds`). None starts once it has passed, and one still
     running is cancelled when it comes (503 `{code: "lease_expired"}` for a command). The hub's
     epoch fencing protects results and snapshots, not the box session: without this, a relay that
     stalled past its lease (Doze, a slow box, bad Wi-Fi) would log in over the new holder. A gap
     between two holders is correct; an overlap never is (#55).
   - The long poll judges the lease at the start of the wait: a lease that lapses or moves during
     the wait ends it with "nothing to do" (204), not "not holder", so the relay heartbeats next
     instead of standing down for a full beat (#55).
   - With a hub account, the app goes through the hub — except the owner's phone at home, which
     talks to the box directly and whose session wins (#94, « proprio prioritaire », below). The
     relay yields to it without going offline.
2. **The relay must be on the right network.**
   - The Wi-Fi signature (SSID + BSSIDs) registered by the owner must match the relay's current
     connection.
   - Second check: the box identity, i.e. the TLS pin or, failing that, `RouterInfo` serial/MAC.
   - The relay binds its process to that Wi-Fi (`bindProcessToNetwork`).
   - On Android, reading SSID/BSSID requires the location permission. If it is refused, only the box
     identity is checked, and the app says so.
3. **The hub transports, the owner decides** (see Trust model).
4. **Relay-side allow-list.**
   - Only `devices`, `block`/`unblock`, `wifi-block`/`wifi-unblock`, `ssids` (read, on / off, rename), `filter`, `usage` and `internet/cut`/`restore` are reachable (#50).
   - Never `POST /api/login` or `/api/discover` (SSRF on the LAN).
   - Commands expire within 60 s and their ids are never replayed.
5. **Never cut the relay.**
   - The relay finds its own MAC by matching its LAN IP in the device list.
   - "Cut Internet" and SSID changes always exclude relays and protected devices.
   - The SSID the active relay is on cannot be turned off.
6. **The hub owns the reference inventory.** The "new device" diff runs on the hub, after
   `domain.Recognise` has had a chance to recognise a phone with a rotated MAC. Alerts are grouped
   (15 s window since #140; 2 min before).

### Trust model: owner ↔ relay keys

- **The owner is the root of trust.**
  - Keys are generated in Go: `crypto/ed25519` for signing, `golang.org/x/crypto/nacl/box` (X25519)
    for encryption.
  - They are stored in the existing AES-GCM vault and never cross into JS.
  - Who holds which keys:

    | Party | Keys |
    |---|---|
    | Owner | Ed25519 + X25519 |
    | Each relay | Ed25519 + X25519 |
    | Each member allowed to control | Ed25519 |

- **Pairing does not trust the hub:**
  1. The owner's QR carries the pairing code and the owner's key fingerprint.
  2. The relay pins that key and sends its own key through the hub.
  3. Both screens show the same 6-digit code, derived from both keys.
  4. The owner confirms and signs the relay in.

  A hub that swapped a key would make the two codes differ.
- **Trust bundle.** Signed by the owner, monotonic version. It lists:
  - the owner key;
  - the relays;
  - delegations (member key, `view`/`control`, 30-day expiry renewed by the owner's app);
  - revocations.

  With `owner_only`, no `control` delegation exists, so relays refuse members' commands even if the hub
  lets them through.
- **Signed commands.**
  - The signed payload is `{tenant_id, cmd_id, method, path, sha256(body), issued_at, expires_at, key_id}`.
  - The relay checks, in order: signature, delegation, expiry, replay, then the allow-list.
  - Results and snapshots are signed by the relay, so the hub cannot fake "blocked ✅" or a device list.
- **The box password.**
  - The owner types it once.
  - The owner's app seals it with `nacl/box` (owner → relay X25519) inside Go.
  - The relay checks that it came from the owner. The hub only ever stores ciphertext.
- **WhatsApp "1 = block".** The hub key holds a narrow delegation: `block` only, rate-limited, never on
  a relay or a protected device. It can be switched off.
- **Lost owner phone.**
  - Either a co-owner device signed in advance,
  - or, at home on the Wi-Fi, a challenge-response `HMAC(box password, nonce ‖ new key)` that the relay
    checks. Whoever knows the box password already controls the box.

### Relay protocol (stdlib HTTP)

| Endpoint | Purpose |
|---|---|
| `POST /relay/v1/pair/redeem` | QR code → `kga_…` token (stored as sha256), public keys |
| `POST /relay/v1/heartbeat` | `{wifi:{ssid,bssid}, router_identity, lan_ip, version, released, auto_reject, paused}` → `{lease: active\|standby, epoch, ttl, retry_after, bundle_version, credential_version, policy_version}` |
| `GET /relay/v1/trust` | the owner-signed trust bundle (H1) |
| `GET /relay/v1/commands?wait=25s` | lease holder long-polls signed commands |
| `POST /relay/v1/commands/{id}/result` | signed `{status, body}` |
| `POST /relay/v1/snapshots` | signed snapshots: `devices` every 60 s, `observations` every 15 s (#140; 60 s before), `ssids` every 5 min (H2), `wifi_lock` and `wifi_blocked` every 60 s, `usage` every 2 min (#151) |
| `GET /relay/v1/credentials` | the sealed box password |
| `GET /relay/v1/policy` | the owner-signed relay policy: auto-reject and its entitlement token (RFC-006, #36) |

The app's side, under `/api/v1/tenants/{tenantId}/` with a kernel JWT:
`agents/pairing`, `agents`, `agents/{id}/credentials`, `network`, `trust-bundle`,
`router/devices`, `router/snapshots/{kind}` (#151), `router/devices/{mac}/block|unblock`, `router/commands/{id}` (`?wait=25`:
the app's long poll on one command, #153), `router/relay` (is the
relay on the box, #46), `members/me/key` (a member phone's key, #47), `relay-policy` and
`router/auto-reject` (who enforces auto-reject, RFC-006), and from H2
`router/inventory`, `router/alerts/{id}`, `whatsapp`, `whatsapp/optin`, `hub-key`, and from H3
`push-tokens` (#49).

The messaging provider's inbound calls land on `POST /whatsapp/v1/inbound/{secret}`, outside both
surfaces: they carry neither a user's JWT nor an agent token.

Long-poll instead of WebSocket: it survives network changes on phones, passes Cloudflare, and needs
only the standard library.

### Alerts

- **The scan is delegated to the active relay.** Alerts reach people whose app is closed.
- **Two channels:** WhatsApp, and app push behind a `Notifier` port.
- **WhatsApp opt-in, the user writes first.**
  - A QR code or `wa.me` link pre-fills `KERGUI <code>` to the Kergui number.
  - The inbound message verifies the number and opens the conversation.
- **Providers, behind one port:**
  - *Superseded 2026-11-23 (issue #59): the hub embeds whatsmeow itself, see
    [docs/hub-whatsapp.md](../hub-whatsapp.md). Evolution Go needs a paid licence activation.*
  - **Evolution Go** for the pilot: self-hosted, Go/whatsmeow, unofficial. The risk is a ban of a
    dedicated number. Its licence requires activation with a heartbeat and a visible "Evolution Go"
    notice.
  - **Meta Cloud API** before opening to paying customers: utility template with quick-reply buttons,
    signed webhooks.
- **Rejected: linking each pilot's personal WhatsApp.**
  - It moves the ban risk onto personal numbers.
  - A linked device decrypts *all* of that user's chats.
  - Messages to oneself do not notify.

## Kernel findings (pinned at `e3fb50d` on `main`; the only tag is still `v0.1.0`)

**Fixed upstream.** [#62](https://github.com/agile-factory/kernel/pull/62) and
[#63](https://github.com/agile-factory/kernel/pull/63) are merged, so the hub carries no correction to
kernel-owned code any more: `internal/hub/app/userrepo.go` and `kernelfix/` are gone.

| Finding | Effect | Upstream fix |
|---|---|---|
| `PostgresUserRepository.FindByEmail/FindByID` scanned the `email` column into `domain.Email`, a struct without `sql.Scanner` | Every login answered `INVALID_CREDENTIALS` | #62 scans it into a string |
| `tenants.name` was `UNIQUE` platform-wide | A second household called "Maison Diallo" got a 500 | #63 adds `tenant/0003_drop_tenant_name_unique`; the slug stays unique |
| `response.Error` added the source file and line to every error | Internal paths leaked to clients | #62 shows `debug` only when `APP_ENV` is `development` or `test` |

**Still worked around in the hub.** These are deliberate differences, not defects to fix upstream.

| Finding | Effect | Hub choice |
|---|---|---|
| `ratelimit.IPKeyFn` trusts the leftmost `X-Forwarded-For`; #62 adds `TrustedProxyIPKeyFn`, which takes a proxy list | The default is bypassed with a forged header | The hub keeps its own `clientIP`: `RemoteAddr`, or `CF-Connecting-IP` only when it sits behind Cloudflare |
| `response.Error` keys the debug field on `APP_ENV` | A misconfigured deployment would leak again | `KERGUI_HUB_ENV` defaults to production and sets `APP_ENV`; one setting, checked at start-up |
| `config.Load` reads `.env` from the working directory and falls back to a known JWT secret | — | The hub has its own strict config (`internal/hub/config`) |
| The example `main.go` mounts tenant/membership routes without `middleware.Auth`, and handlers read the caller from the context | These routes always answer 401 | The hub routes everything but `/api/v1/auth/*` through `middleware.Auth` and does not expose `/admin/v1/*` |

**Behaviour to know:**

- Login requires a verified e-mail (status `ACTIVE`); signup alone returns usable tokens.
- The raw verification token sits in the `auth.signup_owner` outbox payload.
- JSON fields are camelCase (`accessToken`, `tenantId`), and `tenantSlug` is required at signup.
- `ApplyGlobalMiddlewares` caps request bodies at 1 MiB (`middleware.MaxBytes`) and sets no write
  timeout, so the relay long-poll passes through it.
- Reusing a refresh token now revokes every session of that user and logs a warning.
- The docs site (v1.2.0, snake_case, `Config{DB}`, `Mount`) does not match the code.

## H1 as built

H1 is implemented: `internal/trust`, `internal/agent`, the hub modules `internal/hub/agents` and
`internal/hub/relay`, the F6600P mock, and `kergui hub enroll` / `kergui serve --hub`. The
end-to-end test (`internal/hub/e2e`) runs the whole path in one process — hub on Postgres, relay,
in-memory `httpapi`, mock F6600P behind TLS.

Seven places where the implementation departs from, or sharpens, what is written above. Each one
is a decision, not an accident.

| # | Departure | Why |
|---|---|---|
| 1 | `GET /relay/v1/trust` and `PUT …/trust-bundle` added | The protocol table never said how a signed bundle reaches a relay. The heartbeat now carries `bundle_version`, so the relay fetches one only when it changes. |
| 2 | A standby is told `retry_after` = min(heartbeat, time left on the lease) | With a 60 s lease and a 20 s beat, a dead holder could cost 80 s of silence. A clean shutdown sends `released: true` and frees the lease at once. |
| 3 | The lease carries an `epoch` | It is a fencing token: commands and results carry it, and the hub refuses a result from a relay that has since lost the lease. |
| 4 | Priority preemption is a hand-over, not a seizure | The lower-priority holder is told to stand down first; the better candidate takes the lease on its next beat. The box allows one session, so a gap is correct and an overlap never is. |
| 5 | The recovery proof stretches the box password with argon2id first | As written, `HMAC(box password, nonce ‖ key)` would let whoever saw the proof try passwords offline, and box passwords are weak. The exchange is also fixed to the LAN in H3, never through the hub. |
| 6 | A device snapshot (`POST /relay/v1/snapshots`, devices only) is pulled forward from H2 | `router/devices` has to serve a last known state with its `as_of`. The diff, `Recognise` and the alerts stay in H2. |
| 7 | A command's id is the `cmd_id` the owner signed | A separate hub-side row id meant the relay signed one id and the hub checked another. One identity also makes re-submitting the same signed command idempotent. |

Two things worth knowing for H2 and H3:

- **The box identity in H1 is the TLS pin.** `RouterInfo` exposes no serial yet; the pin is
  required and the Wi-Fi signature is checked only when the relay reports one (a PC on Ethernet,
  or Android with the location permission refused, reports none and the standby says so).
- **Discovery preferred the first matching adapter**, and `f660` is a prefix of `f6600p`, so a page
  naming the model in plain text was handed to the F660 adapter. It now prefers the longest
  matching marker.

## H2 as built

H2 is implemented: the relay reports everything one poll says, `internal/hub/inventory` keeps the
household's reference inventory and runs the diff, `internal/hub/alerts` sends the message,
`internal/hub/hubkey` derives the narrow key and `internal/hub/replyblock` turns a reply into one
signed command. The acceptance path runs end to end in `internal/hub/e2e`: a device joins the mock
F6600P, the relay signs what it saw, the hub finds it new, an alert goes out on the console
provider, the household answers "1", and the device is blocked on the mock.

Seven places where the implementation departs from, or sharpens, what is written above.

| # | Departure | Why |
|---|---|---|
| 1 | `Recognise`'s `Proposed` outcome raises no alert | A phone that comes back under a rotated MAC has corroborating evidence only, and the function never binds it alone. The hub records it as proposed for that device and stays silent; the owner confirms it in H3. Alerting on a device the household already has is how people learn to ignore alerts. |
| 2 | The first snapshot of a household is a baseline | Without it, pairing a relay would announce every phone in the house as a stranger. |
| 3 | Two read-only routes added to `httpapi`: `GET /api/observations` and `GET /api/traffic` | `router/devices` was not enough: the diff needs DHCP leases and radio capabilities, which only `port.HostObserver` exposes. Neither route is on the relay's allow-list — the hub cannot ask for them; the relay reads them for its own snapshots. An adapter without the capability answers 501 and the relay reports a `degraded` snapshot derived from the device list rather than nothing at all. |
| 4 | `trust.Relay` gained `MACs`, covered by `Bundle.IsProtected` | Only the relay holding the box protected itself (`Verifier.Protect`); a standby relay was blockable by the narrow key, and cutting the household's next relay is cutting its remote access. The relay publishes its own MAC in its signed snapshots and the owner's app copies it into the bundle. |
| 5 | The narrow key may only reach a device the relay has just seen | The hub composes the alert the household answers, so without this it could name an address that was never there. The relay re-reads the device list on that path (`ErrNotPresent`), and a list it cannot read is a refusal, not a shrug. |
| 6 | The rate limit exists twice | The relay's counter is in memory and starts again at every hand-over; the hub keeps its own in `hub_reply_actions`, with the same values (`trust.DefaultHubBlockLimit`). The relay's remains the one that decides. |
| 7 | The Evolution Go webhook is authenticated by a secret in its path | Evolution Go offers a `WEBHOOK_URL` and signs nothing, so there is no signature to check. The path secret is compared in constant time, the instance name and token in the payload are checked, and the route is rate-limited; the console adapter signs its inbound calls (HMAC-SHA256), which is what the tests exercise. Meta's signed webhooks arrive with Meta in H5. |

What the licence of Evolution Go requires, and what the hub does about it: the server answers 503
until its instance is registered in its Manager, and keeps its activation alive with its own
heartbeats, so a 503 is reported as `ErrNotActivated` (not a hiccup) and `Status` feeds the hub's
health. Its "usage notification" clause asks for a visible notice, reachable by administrators from
the settings or the documentation: the provider port carries an `Attribution()`, the WhatsApp route
returns it for the app's settings screen, the hub logs it once at start-up, and the opt-in
confirmation message carries it. Its routes (`POST /send/text`, `GET /instance/status`, both
authenticated by the instance's own token, not `GLOBAL_API_KEY`) and its `MESSAGE` webhook shape are
verified against Evolution Go's source, and the routes and the `503 LICENSE_REQUIRED` answer against
a live, not yet activated instance (2026-11-22); sending and receiving stay to be proven on an
activated one. *Since issue #59 the Evolution adapter is gone: [docs/hub-whatsapp.md](../hub-whatsapp.md).* The paths remain
adapter fields rather than constants.

Four defects found in H1 while building H2, all fixed here:

| Finding | Effect |
|---|---|
| `domain.MAC` and `domain.IP` marshalled to JSON but could not read themselves back | The relay never found its own address in a device list, so "never cut the relay" never fired. |
| `SharedGateway` exposed every optional router capability except `HostObserver` | The per-station view was unreachable behind the serialised session. |
| `audit_action` is a Postgres enum owned by the kernel's audit module | None of the hub's own actions were in it, so every hub audit row was refused and retried ten times — and the retries starved the dispatcher that carries the alerts. Each module now adds its own values. |
| `audit_logs.actor_id` references `users`, and `target_id` is a `uuid` | The pairing and result paths passed an agent id, and the block path passed a MAC. Both now travel in the metadata. |

Two things worth knowing for H3:

- **The hub test packages must run with `-p 1`.** They share one database, and the kernel's outbox
  dispatcher holds a database-wide advisory lock: two packages at once had one hub's dispatcher
  deliver the other hub's events, to its own notifier.
- **The hub key is derived, not stored** (HKDF-SHA256 over `KERGUI_HUB_KEY_SEED` and the household
  id). Every household has its own, the owner delegates or revokes it in the bundle, and a hub with
  no seed says so instead of promising a block it cannot do.

## Hub identity as built (#41)

The kernel's auth is e-mail and password: `signup-owner` creates the tenant, the user (pending
until the e-mail is verified) and the owner membership; `login` needs a verified e-mail. The
audience signs in with a phone number and a WhatsApp code (RFC-006, Accounts), and two sign-ins
for one app would be one too many. The number verified by the licensing module's OTP is
therefore the single hub identity, and the kernel stays unforked: `internal/hub/identity`
composes its public repositories (`users`, `tenants`, `tenant_settings`, `memberships`,
`refresh_tokens`) and its token signer (`auth.Module.JWTService()`), the way its own
`SignupOwner` does, minus the e-mail and the password.

| # | Departure | Why |
|---|---|---|
| 1 | `POST /licensing/v1/otp/verify` also returns `hub: {userId, tenantId, accessToken, refreshToken}` | One sign-in, two sessions. The household is signed in before the `kgs_` session is created, so a failure leaves neither. |
| 2 | The first verification of a number creates an **ACTIVE** user, the household tenant (`foyer-<account id>`, default settings) and its **owner** membership; later ones (any phone of the household) reuse them | The WhatsApp code proves the number as an invite token proves an address, so there is no pending state. `hub_identity_households` maps the licensing account to the user and the tenant, under an advisory lock so two phones at once cannot create two households. It is keyed on the account id, not the number. |
| 3 | The kernel user's e-mail is `acc-<account id>@phone.kergui.invalid` and its password column holds a value no bcrypt hash compares to | `users.email` is required and unique. `.invalid` (RFC 2606) never receives mail, and `POST /api/v1/auth/login` can never open a phone household. |
| 4 | The refresh token is the kernel's, scoped to the household, and rotates at the kernel's `POST /api/v1/auth/refresh` | No new token kind. Its TTL is the auth module's (`KERGUI_HUB_REFRESH_TTL`), so a pair issued at sign-in lives as long as a rotated one. |
| 5 | `POST /licensing/v1/session/hub` (with the `kgs_` session) issues a new pair | The `kgs_` session lasts a year, the kernel refresh token 30 days, and a replayed refresh token makes the kernel revoke them all. The licensing session is the way back in without a new code; signed out of it, the household is out of reach too. |
| 6 | The kernel's e-mail signup and login stay mounted | The hub's integration and end-to-end tests use them, and so can an operator with `curl`. The app does not. |

The app keeps the pair in SecureStore beside the `kgs_` session (`mobile/src/licensing/hubTokens.ts`),
refreshes the access token a minute before its `exp`, one refresh at a time, saves the rotated
refresh token before using it, falls back to `session/hub` when the kernel refuses, and signs out
of both. The acceptance path runs in `internal/hub/e2e` (`TestE2E_WhatsAppNumberIsTheHubAccount`):
OTP → household → `GET /api/v1/tenants/{id}/agents`, refresh rotation and reuse, a second phone,
and another number refused with 403.

### Household members (#42)

The owner invites a number with a role; the invite goes out on WhatsApp and is accepted when that
number signs in. The membership, the roles (owner / admin / viewer) and the revocation are the
kernel's; the hub adds what a phone household needs around them.

| # | Departure | Why |
|---|---|---|
| 7 | The hub keeps its own invites (`hub_identity_invites`, keyed on the E.164 number) instead of the kernel's `invite_tokens` | The kernel's invite is keyed on an e-mail and its `member.invited` event sends one, which a phone user never receives. One open invite per number and household (inviting again replaces it), 7 days like the kernel's, at most 20 a day per household so the route cannot be used to message strangers. A message that fails to send withdraws its invite. |
| 8 | Routes `GET/POST/DELETE/PATCH /api/v1/tenants/{id}/members[...]` (`internal/hub/identity/handler.go`) beside the kernel's own `/memberships` | Every member lists (numbers masked for a viewer); only the **owner** invites, changes a role, removes and sees the pending invites (`OWNER_ONLY` otherwise). The owner's own membership cannot be changed or removed (`OWNER_UNTOUCHED`). |
| 9 | Accepting is part of sign-in: `identity.SignIn` turns the number's open invites into ACTIVE memberships, in the role invited, and the session goes to the household **most recently joined** | A member signs in to the household they were invited into; their own (created on their first sign-in, #41) stays theirs, and the app comes back to it when it is removed (`POST /licensing/v1/session/hub` again). A member removed earlier gets their membership row back, not a second one. |
| 10 | The role change updates `memberships.role` in place, audited as the hub's own `MEMBER_ROLE_CHANGED` | The kernel has no role-change use case, and a new row would leave a revoked one beside it that `FindByUserAndTenant` may read. Invite, acceptance and removal reuse `MEMBER_INVITED` / `_ACCEPTED` / `_REVOKED`. |
| 11 | Removal is the kernel's `RevokeUC`, then, in the same transaction, the member's refresh tokens **scoped to that household** are revoked and their WhatsApp alerts for it stopped | The kernel revokes one refresh token or all of a user's, and the member keeps their own household. Their access token stops at the membership check at once (`tenantaccess.Guard`, 403). A removed member who replays the old refresh token trips the kernel's reuse detection, which revokes all their sessions; the app falls back to the licensing session. |
| 12 | Roles on the household routes: a viewer reads (devices, inventory, members) and is refused every write with 403, router commands included (`relay.Policy.CheckCommand` before the queue, the relay checking again) | Unchanged rule from the trust model, now reachable by a second number. An admin is refused the members routes. |

The app's Household screen (`mobile/src/app/household.tsx`, from Réglages > Foyer) lists the members
with their role, and for the owner the invite form (number, viewer or admin), the pending invites
and, per member, "Rendre administrateur / lecteur" and "Retirer" (confirmed). A 403 on the
household signs the app in again from the licensing session, once, to the household that is its
own now (`mobile/src/licensing/household.ts`). The demo shows a made-up household and no form. The
acceptance path runs in `internal/hub/e2e` (`TestE2E_InviteAcceptMemberRolesAndRemoval`): invite
on WhatsApp → the number signs in into the household as a viewer → it lists the devices the relay
pushed → its signed block is refused 403 and never reaches the box → role change → removal (403,
refresh token dead, its next session in its own household) → re-invite and rejoin → a cancelled
invite is not accepted.

### Relay pairing (#43)

The owner's keys are generated in the phone's Go core (`mobilecore/owner.go`) on first use and kept
in its AES-GCM vault (secret `owner-identity`) beside the box password; JS gets the public halves,
the QR payload, the six digits and signed bundles, nothing else. The app's Réglages > "Relais à la
maison" (`mobile/src/app/relay.tsx`, `mobile/src/licensing/relays.ts`) runs the pairing: a first
bundle signed by the owner alone if the household has none, `agents/pairing`, the QR, a look at
`agents` every 3 s for the relay that redeemed it, its six digits from the keys the hub lists, then
"same code" signs it into the next bundle (`PUT trust-bundle`) and "different code" revokes it.

| # | Departure | Why |
|---|---|---|
| 13 | The core keeps the last bundle version it signed and always signs above both it and the hub's | A hub that replayed or dropped a bundle would otherwise have the owner sign a version a relay already holds, and the relay would refuse it as stale. |
| 14 | A stored bundle the owner's key did not sign is not built on: the next one starts from the owner alone | The hub cannot slip a relay or a delegation into what the owner signs. A phone reinstalled with new keys starts over the same way (recovery is #48). |
| 15 | A phone relay pairs through the core as well (`RelayEnroll`, `RelayCheckTrust`), in the vault under the PC relay's id `hub-agent`; running it is #45 | One pairing protocol for both relays: `agent.Enroll`, and `agent.CheckTrust` to learn the owner signed it in. |
| 16 | The demo has no hub: the core plays the relay on the same QR (`DemoRelayRedeem`, which pins the owner's key from it) and the bundle it signs stays on the phone | The store reviewer and the Maestro flow see the whole onboarding, and nothing is sent. |

The acceptance path runs in `internal/hub/e2e` (`TestE2E_QRPairingWithThePCRelayAndAPhoneRelay`,
`TestE2E_ASwappedKeyMakesTheCodesDifferAndPairingFails`): the owner is a real `mobilecore.Core`,
the PC relay the real `kergui hub enroll`, the phone relay another core; a proxy that swaps the
relay's key in the owner's view makes the codes differ, and a hub serving its own owner key is
refused by the fingerprint in the QR.

### Sealed box password (#44)

The password the owner typed at the box login stays in the core's vault. `SealCredentials`
(`mobilecore/credentials.go`) seals it with `nacl/box` (owner X25519 → relay X25519) for the relays
of the bundle the owner signed, and JS gets the ciphertext, which it `PUT`s on
`agents/{id}/credentials`. "Same code" seals it for the new relay right after the bundle upload
(`relays.confirm`); every login to the box from the app seals it again for all relays
(`relays.afterBoxLogin`, in the background, noted in the journal on failure). The relay
(`agent.pullCredentials`) fetches `GET /relay/v1/credentials` when `credential_version` moves,
opens it with the owner's X25519 key from the signed bundle and stores it in its own vault.

| # | Departure | Why |
|---|---|---|
| 17 | The relays to seal for, and their keys, are read from the bundle **the owner's key signed**, never from `GET agents` | The hub cannot add itself as a recipient or swap a relay's key. A phone whose key did not sign the bundle (an admin member) seals nothing. |
| 18 | The version is the owner's, kept in the vault with a SHA-256 of the last login sealed: it moves only when the password does | Sealing again at every login does not make every relay fetch it; the hub answers 409 to a version it already has, which the app takes as "unchanged". |
| 19 | The relay keeps the **sealed** version, refuses one not above it, and does not fetch again a version whose blob it refused | A hub replaying an older blob of the owner's under a higher version cannot roll the password back, and a forged blob costs one fetch, not one per heartbeat. |
| 20 | Pairing without a password in the core (owner not logged in to the box on this phone) still adds the relay; the screen says the password follows at the next login | The relay is trusted; it simply cannot log in until then. |

The acceptance path is `TestE2E_SealedBoxPasswordFromThePhoneToTheRelay` (`internal/hub/e2e`): the
owner is a real `mobilecore.Core` logged in to the mock F6600P; seal → hub → relay fetch → login;
the box password changes (`F6600P.SetPassword`) and reaches the relay through `credential_version`
(v2); a blob sealed by another key is refused and the relay logs back in with the owner's password;
neither password appears in any row of the hub's database, in the hub's log or in the relay's.

### Phone relay (#45)

A phone left at home runs the relay loop in its Go core (`mobilecore/relayrun.go`:
`RelayStart`, `RelayStop`, `RelayStatus`, `RelayFindBox`) on `internal/agent`, the same
code as `kergui serve --hub`; the Android foreground service `RelayService` (type
`connectedDevice`) only keeps it alive, follows the Wi-Fi and shows its state in an ongoing
notification with « Arrêter ». The app's welcome screen offers « Être un relais » (scan the
owner's QR, or type the code shown under it; six digits; the owner confirms; permissions;
start), and Réglages « Ce téléphone sert de relais ». Details, battery and Doze:
[relay-android.md](../mobile/relay-android.md).

| # | Departure | Why |
|---|---|---|
| 21 | The relay checks the network **the owner signed** (`trust.Network` in the bundle) itself, on every round (`agent.CheckNetwork`), and stands down on its own | The hub's check reads the hub's own record of the network, which the hub could change. A relay on another Wi-Fi, another access point or in front of another box never calls the box, whatever the hub answers. |
| 22 | A relay standing down sends `released: true` on every heartbeat, and the hub treats a released heartbeat as **not a candidate** (`Eligibility`), holder or not | Before, `released` only freed a lease its sender held; a relay standing down could still be granted one, or keep a lower-priority relay waiting by its priority. |
| 23 | Every socket of the core is bound to the home Wi-Fi while it relays (`RouterOptions.DialControl` → `RelayNetwork.BindSocket` → `Network.bindSocket`), on top of `bindProcessToNetwork` | Go's sockets do not go through bionic's `connect`, so `bindProcessToNetwork` alone does not apply to them. A refused bind is a refused connection: nothing reaches the box over mobile data. |
| 24 | The relay phone never goes through the connection screen: `RelayFindBox` tries the Wi-Fi's gateway and the usual addresses and keeps the one whose certificate is the pin the owner signed | The password arrives sealed (#44); asking a household to type the box's address on a second phone is a step for nothing. |
| 25 | The relay's commands run without the core's paid-action gate | The owner's app gates what it signs and the relay's allow-list bounds what runs, as on the PC relay; a dedicated phone holds no pass of its own. |
| 26 | One I/O lock in the core for every call that reaches the box (the app's `Request`, the watch service, the relay) | The box keeps one admin session; on the relay phone the watch and the relay share the core's single session instead of logging each other out. The watch service skips its auto-reject round while the relay enforces it. |

The acceptance path is `internal/hub/e2e/phone_relay_e2e_test.go`: a real `mobilecore.Core`
pairs with the QR, finds the box by its pin, takes the lease, pushes the devices and runs a
block the owner signed, then stands down (`RelayStop` frees the lease at once); on a
neighbour's Wi-Fi it never logs in; without the location permission it relays on the box
identity and says so. Not done here: the owner's app does not yet put the household's Wi-Fi
names in the bundle (`ssids`), so until it does the signature is the box certificate alone;
QR scanning on iPhone and the iPhone relay are separate issues.

### Remote mode in the app (#46)

A phone whose owner key signed a relay into the household's bundle goes through the hub for the
device list and for block / unblock, at home as well as away (design rule 1). JS does the HTTP;
the Go core (`mobilecore/remote.go`) decides what to believe: `RemoteRelays` reads the relays
from the bundle the owner's key signed, `OpenDeviceSnapshot` checks the relay's signature over
the list `router/devices` serves, `SignDeviceCommand` signs the block or unblock with the owner's
key after the paid-action gate, and `VerifyCommandResult` checks the relay's signature over the
answer before the app shows ✅ (`mobile/src/features/remote.ts`, `mobile/src/core/remote.ts`).

| # | Departure | Why |
|---|---|---|
| 27 | `GET router/relay` added: `{state: active\|standby\|offline\|none, agentId, lastSeenAt, ageSeconds, reason}`, from the lease and the household's heartbeats (`domain.DecideRelayStatus`) | The app has to say "relay offline since 14:02" instead of waiting a minute for a command to expire. Active means the lease holder is heard within the presence window: a lease that has not run out says nothing about a phone whose battery just died. Advisory only — lists and results are believed on the relay's signature. |
| 28 | An offline or never-heard relay fails the block in the app before anything is signed or sent; standby still sends | Queuing a command for nobody only makes the household wait 60 s for "expired". A standby relay may take the lease within a heartbeat. |
| 29 | Remote mode is the owner's phone only for now; other members stay in local mode | A member's key did not sign the bundle, so their core cannot vouch for a relay's key; they get their own delegated key in #47 (below). |
| 30 | The paid-action gate for a remote command uses the box serial the core read this run, or else the one the app kept from its last reading | A remote phone does not log in to the box to read the serial again; the token is still verified in Go (keys, expiry, tier, box). |
| 31 | In remote mode the app never logs in to the box for the Devices tab: no Wi-Fi deny list (cutting Wi-Fi access through the relay is #50), no usage sample, no auto-reject round. A hub that cannot be reached keeps a phone that was remote in remote mode and says so | Falling back to a box session would knock the relay off the box without telling anyone. |

The acceptance path is `TestE2E_RemoteModeBlockFromTheOwnersCore` (`internal/hub/e2e`): the owner
is a real `mobilecore.Core`, the relay the PC one, the box the mock F6600P. Remote mode on, the
signed list with its `as_of`, a block refused without a pass and signed with one, run on the mock,
its result verified, a result the hub signed refused, an unblock followed through
`router/commands/{id}`, then the relay stopped: `router/relay` says offline with its date, the
next block stays queued, and nobody logs in to the box. The demo has no hub: once its simulated
relay is paired, the Devices tab shows the same banner, marked « Démo ». Not done here: the other
tabs (Conso, Wi-Fi) and the Android watch service still read the box directly; they move to the
relay with #50.

### Member delegations (#47)

A member's phone gets its own key, created in its Go core (`mobilecore/member.go`, vault secret
`member-identity`, never the owner key even on a phone that owns another household); the app
publishes the public halves on `PUT members/me/key` when it opens Réglages > Foyer. The owner's
Foyer screen lists each member with that key and the six digits `PairingCode(owner, member)`,
which the member's screen shows too, and grants « Voir » (`view`) or « Contrôler » (`control`):
the owner's core signs the delegation into the next bundle (`SignTrustBundle` change `delegate`,
`revoke`, `ownerOnly`). The rules live in `internal/trust` (`Bundle.Delegate`, `Revoke`,
`RenewDelegations`, `MemberDelegation`); the relay's `Verifier` enforced them already.

| # | Departure | Why |
|---|---|---|
| 32 | A delegation lasts 30 days (`trust.DelegationTTL`) and the owner's app renews every one that ends within 7 days (`DelegationRenewWithin`), or has ended, each time remote mode is detected and with every bundle it signs (`RenewDelegations`) | Expiry is what ends a member's access when the owner's phone is gone: nobody else can renew. While the owner's app runs, a member never sees it lapse. |
| 33 | Revoking drops the delegation **and** lists the key in `revoked`; the relay names a revoked key before it looks for its delegation; granting the key again lifts the revocation | A relay that still holds an older bundle refuses the key by name, and the owner can change their mind. Removing a member from the household revokes their delegation too, and the hub forgets their key. |
| 34 | `owner_only` keeps the delegations and suspends them: no member command passes (member's core, hub, relay), and the members still read the relay's signed list | Turning it off gives everyone back what they had. The list is not control. |
| 35 | The member's core pins, per household, the owner key of the first bundle that delegates it, and believes only that key afterwards (`other_owner` otherwise) | The member cannot know the owner's key in advance; the six digits on both screens are what catch a hub that slipped its own owner in first. An owner who reinstalls is #48: a handover checked against the bundle it held moves the pin. |
| 36 | « Contrôler » is offered to an admin only; the hub keeps refusing a viewer's writes (#42) and now also refuses an expired delegation (`ErrDelegationExpired`, 403) | The hub's role and the owner's delegation are two separate locks; a viewer with « Contrôler » would only meet a 403. |
| 37 | A member's commands go through the paid-action gate on their phone, like the owner's | The relay runs whatever a delegated key signs; the gate is where the pass is checked. |

Remote mode (#46, departure 29) opens to a member once the bundle delegates their key: the
member's core reads the relays from it, opens the relay's signed list and results
(`OpenDeviceSnapshot`, `VerifyCommandResult`), and signs block / unblock with its own key
(`SignMemberCommand`, refusals `owner_only` / `not_delegated`). The relay's refusals — expired,
revoked, owner-only, a view key writing — are tested where the clock is the test's
(`internal/agent/delegation_test.go`); the acceptance path is `TestE2E_MemberDelegationFromKeyToBlock`
(`internal/hub/e2e`): two real cores, the member's key published, the same six digits, a control
delegation, the member's block run by the PC relay on the mock F6600P and verified by the member's
core, then owner-only and revocation refused at the core and at the hub. The demo shows the
screen on its example household, in memory, nothing signed.

### Lost owner phone (#48)

Two ways to hand the household to a new owner key, both ending the same way: a **handover**
(`trust.Handover`, domain `kergui/handover/v1`) from the old owner key to the new one, signed by a
key the bundle in force already trusts, carried inside the next bundle (`Bundle.Succession`), which
the new key signs with the old one in `revoked` (`trust.Succeed`). Every relay and member checks it
against the bundle **it** holds (`trust.CheckSuccession`), never against the new one, then pins the
new key (`Verifier.AcceptBundle`; the relay keeps it in its state, the member's core in its vault).

- **Co-owner.** The owner signs a member's key in as a co-owner (`Bundle.CoOwners`,
  `SignTrustBundle` change `coOwner` / `removeCoOwner`; « Réglages > Téléphone perdu »). That
  member's phone takes the household over (`TakeOverHousehold`): its member key endorses its own
  owner key.
- **At home.** The owner's new phone asks the relay's recovery listener (`:8791`, its address on
  the home network only, `internal/agent/recovery.go`) for a nonce, sends
  `RecoveryProof(tenant, box password, nonce, new key)` and gets the handover the relay signs
  (`RecoverAtHome`).

| # | Departure | Why |
|---|---|---|
| 38 | The proof is HMAC keyed with argon2id(box password) (departure 5), bound to the household, the nonce and the new key; the nonce is single-use, 2 minutes, and claims are limited to 5 per 10 minutes | Whoever sees a proof can only test one password per argon2id run; a captured proof cannot be replayed nor redirected to another key. |
| 39 | Recovery has its own listener on the relay's LAN address, refuses any non-LAN caller, and is on no command allow-list; the phone's core refuses a relay address that is not private, link-local or loopback | The hub can neither ask for a challenge, nor see a proof, nor make a handover: it only carries the resulting bundle. |
| 40 | A co-owner must be an administrator of the household on the hub | Only an owner or admin may `PUT trust-bundle`; the hub is not asked to judge a succession. |
| 41 | The relay policy the old owner signed stops binding after a succession; the members keep their delegations; a relay or member that missed the bundle holding the handover follows any later one (the handover is kept), but not a second succession on top of it | Fail safe: what the old key signed alone is dropped, a broken chain leaves `other_owner`. |

Tests: `internal/trust/succession_test.go`, `internal/agent/recovery_test.go` (LAN path, co-owner
path, never through the hub, old key refused), `mobilecore/recovery_test.go` (both paths through
the cores, a member following the handover, an Internet address refused before any request); jest
`recovery.test.tsx`, `recoveryFeature.test.ts`; Maestro `recovery-steps.yaml` (demo, in memory).

### App push and WhatsApp from the app (#49)

A new device now reaches the household on both channels with the app closed. The alerts module
pushes every closed inventory window to **every installation of the household that registered a
token**, whether or not its member linked WhatsApp (the app is the channel of whoever did not),
and records each push in `hub_alert_deliveries` (`channel = 'push'`). The push data carries
`{kind: new_device, tenantId, alertId, mac}`; the app opens the device sheet of `mac`, also when
the push launched it (`mobile/src/alerts/taps.ts`).

- **Tokens.** `PUT /api/v1/tenants/{tenantId}/push-tokens` `{token, platform}` and
  `DELETE …/push-tokens/{token}` (any member, their own phone), table `hub_push_tokens` keyed on
  the household and the token. The app registers its Expo push token when the alerts are on and
  it is signed in, and removes it when they are turned off; a removed member loses theirs with
  their WhatsApp opt-in (`Repo.StopMember`).
- **Adapter.** `KERGUI_HUB_PUSH_PROVIDER=console` (default) logs, like the console WhatsApp
  provider; `expo` sends through Expo's push service (`internal/hub/alerts/adapters/expo`), which
  carries it over FCM and APNs. A `DeviceNotRegistered` ticket drops the token. Expo needs, once,
  the Firebase (FCM v1) service account uploaded to the EAS project, and the build the EAS
  project id (`KERGUI_EAS_PROJECT_ID`) and `google-services.json`
  (`KERGUI_GOOGLE_SERVICES_FILE`, `mobile/config/push.js`); without the project id the app
  registers nothing. `KERGUI_HUB_EXPO_ACCESS_TOKEN` only when the project enforces push security.
- **Réglages > Alertes WhatsApp.** The opt-in opens WhatsApp on the hub's `wa.me` link
  (`KERGUI <code>`), the provider's notice (`GET whatsapp`, Evolution Go's) is shown under it, and
  the owner's « Répondre « 1 » pour bloquer » signs the hub key in (`SignTrustBundle` change
  `hubKey`, `trust.Bundle.DelegateHubKey`: `hub_block`, no expiry, one hub key) or revokes it by
  key id. `RemoteRelays` reports `hubKey` to the owner's app.

Tests: `internal/hub/alerts/usecase/alert_test.go` (fake pusher), `adapters/expo/expo_test.go`,
`internal/hub/app/push_integration_test.go`, `internal/hub/e2e/push_e2e_test.go` (new device on
the mock F6600P → WhatsApp and push on the console providers), `internal/trust/hubkey_delegation_test.go`,
`mobilecore/hubkey_test.go`; jest `alertTaps`, `pushToken`, `whatsappFeature`, `whatsappScreen`;
Maestro `whatsapp-steps.yaml` (demo, in memory).

### Consumption, SSIDs and cut / restore through the relay (#50)

In remote mode the Conso and Wi-Fi tabs and the device sheet's « Couper l'accès » go through the
relay, as the Devices tab did with #46: the core signs any request of the allow-list
(`SignRemoteRequest`, owner key or a member's delegated key, after the paid-action gate), the hub
carries it on `POST router/commands` (`{payload, sig, body}`, checked against the hub's own list
`carried`, then the same `Policy.CheckCommand` and queue as block / unblock), and the app believes
the answer once `VerifyCommandResult` checks the relay's signature. The screens are the local
ones; they show « Via le relais · mesuré / lu il y a … » from the result's `executedAt` (as_of)
and the same staleness warning past 3 min (since #147 in the rounded pill of each tab's top bar,
« Relais actif · il y a 1 min », its detail in the panel it opens, no more banners in the content). The Devices tab gains « Internet de la maison »:
couper (Basic) / rétablir (free).

The relay's allow-list is now exactly: `GET devices`, `wifi/ssids`, `wifi/blocked`, `filter`,
`usage`; `POST filter/toggle`, `devices/+/block`, `unblock`, `wifi-block`, `wifi-unblock`;
`PATCH wifi/ssids/+`; `POST internet/cut`, `internet/restore` (`TestAllowList_IsExactlyIssue50`;
`POST labels` joined it with #95; the reserved Wi-Fi's routes with #109, below).

| # | Departure | Why |
|---|---|---|
| 42 | `internet/cut` and `internet/restore` are the relay's own routes, not the API's: it blocks every device not already blocked, one by one through the block route, except itself (LAN IP), the bundle's relays (`Relay.MACs`) and the protected devices, and answers `{cut, spared, failed}`; restore unblocks the MACs it is given, else those of its last cut. A relay that cannot tell which device it is (no LAN IP match, no MACs in the bundle) refuses the cut | Rule 5 is checked where the box is, on the relay's own reading, whatever the owner's app sent. A device someone blocked on purpose is not "restored". The app keeps the cut list too, so a relay restart does not lose it. |
| 43 | A remote SSID change is on / off or a rename only (a password or `hidden` is refused, by the core and by the relay); turning off **or renaming** the network the relay is on — by its reported Wi-Fi, or by its own device's SSID in the box's list — or one a protected device is on is refused (403) | A rename drops the relay off the network as surely as turning it off, and the owner's signed Wi-Fi signature would no longer match. The device list covers a phone whose location permission was refused. |
| 44 | A write whose endpoint the box model documents as not `Verified` is refused by the relay with 501 `{code: "unverified"}`, read from the adapter's `AdapterMeta` (`Config.Endpoints`, through Inspect, cached). A read (GET) of an unverified operation runs (#96): it cannot change the box, and refusing the Wi-Fi deny list (`wifi_blocked`) blocked the Wi-Fi screens through the relay. Endpoints that cannot be read fail closed for writes | On the F6600P, SSID writes are Verified (validated live 2026-11) and Wi-Fi access control is not: through the relay the deny list shows, and « Couper l'accès » / « Rendre l'accès » answer « Pas encore validé sur ce modèle de box … Rien n'a changé sur la box » under the button. Locally it stays as before (#31). |
| 45 | `GET usage` through the relay takes a sample first; past months, the 6-month history and the MAC filter switch are not on the allow-list: in remote mode the app says they are read at home | The figures are "as of now", not as of the last sample. The rest is Max reading of the relay's database, out of #50's scope. |
| 46 | A household VIEWER may now send reads (`GET`) through the hub; writes stay refused at the hub | Consumption and SSIDs are reads; the relay's view delegation already allowed them. |

Tests: `internal/agent/house_test.go` (guards, unverified, sampling), `mobilecore/remotereq_test.go`
(tier gating per RFC-006; a real core relay on the mock F6600P: the cut spares the relay and a
protected device, the relay's and the protected device's SSIDs cannot be turned off, the 5 GHz is
renamed once nobody guarded is on it, `wifi-block` 501), `internal/hub/relay/handler/carry_test.go`,
and jest `remoteHouse.test.tsx`. Maestro: `mobile/.maestro/house-remote-steps.yaml`.

### « Proprio prioritaire »: the owner at home and the relay (#94)

Seen on 2026-11-25 with a phone relay: the owner's phone, at home, logged in to the box beside the
relay (the app's own reads — the box serial for the pass, the watch service — still reach the box
in remote mode), evicted the relay's session (`login_preempt`), and from then on each side evicted the other on
its next call: every relay read became a login plus a preempt, and a relay round can run until
its lease cancels it (the core's I/O lock is not bounded by the lease), past the hub's 45 s
presence window — the hub reported the relay « hors ligne depuis 15:19 ». (The relay phone's
journal was not captured; why it never came back at all is not proven.) Meanwhile the app showed
« Via le relais » although the box was right there.

The owner decided: the owner's direct session comes first.

- **The app** (`mobile/src/features/atHome.ts`, `useRemoteMode`) is at home when the box answers,
  at the address the phone signed in to, with the certificate it pinned (the box identity, as the
  relay checks it without the Wi-Fi name; the owner's phone does not ask for the location
  permission). At home the owner's phone talks to the box directly; away it goes through the
  relay. It asks again every 20 s, on every return to the app, and at once when a local read finds
  the box unreachable; the lists stay on screen while it switches. A member's phone always goes
  through the relay.
- **The adapter** asks before evicting another session (`port.RouterOptions.Preempt`, given the
  box's name for it, `192.168.1.17(user)`); a refusal leaves the login parked and fails with
  `domain.ErrSessionHeld` (503 `session_held`). The owner's app has no policy: it always evicts.
- **The relay** (`internal/agent/yield.go`) evicts its own stale session (the label carries its own
  LAN IP) and yields to any other. Having yielded it is **paused**: it keeps its heartbeat (with
  `paused: true`), its lease and its long poll — the hub answers `GET router/relay` with
  `state: paused`, never offline, and no other relay takes the box from the owner — but it reads
  nothing from the box, does not claim auto-reject (the owner's phone runs the rule), and answers
  a member's command with 503 `{code: "owner_at_home"}`. A **write** the owner signed takes the box
  back at once, whatever holds it; a **read** the owner signed does not (#144, below). Without
  one, the relay looks again after `YieldBackoff` (2 min): one login,
  and it pauses again if the owner is still on the box, or carries on if the session has gone. A
  relay that does not know its LAN IP never yields (it could not tell its own session from the
  owner's). Both relays find it themselves: the address the machine routes the box through
  (`httpkit.RouteIP`, a UDP "connection" that sends nothing). The PC relay takes `--relay-ip`
  first and logs the address it detected; one that finds none says so at startup (#137 — seen on
  2026-11-28: a PC relay started without `--relay-ip` evicted the owner's phone at home).
- **The phone relay's I/O lock** (`mobilecore`, `ioLock`) is now waited on only as long as the
  relay's lease runs: a relay stuck behind the app's or the watch service's call no longer runs its
  round past the lease and misses its heartbeat.
- **The app away**, finding the relay paused, signs a read of the device list (at most once a
  minute): since #144 that read no longer evicts anything, it makes the relay look at the box
  (one login), so the list catches up as soon as the box has let the owner's old session go.

| # | Departure | Why |
|---|---|---|
| 47 | The owner's phone at home talks to the box directly; "at home" is the pinned certificate answering at the signed-in address, not the Wi-Fi name | Going through the hub from the box's own Wi-Fi is slower, depends on the relay, and did not stop the phone reaching the box anyway. The Wi-Fi name would need the location permission on the owner's phone. |
| 48 | The paused relay keeps the lease and is reported `paused` | Releasing it would hand the box to another relay, which would fight the owner the same way; and the household must never read "offline" for a relay that is fine. |
| 49 | The signal that the owner has left is a command the owner signed, not a new hub route (since #144: a write; a read only makes the relay look) | It is authenticated by the owner key, which the relay already trusts; the hub can delay it but not forge it. The backoff covers an owner who leaves without sending anything. |
| 50 | The heartbeat's `paused` is omitted when false | The hub refuses unknown fields: a relay that is not paused stays understood by a hub that predates it. **Deploy the hub (migration `0004_paused`) before the app.** |

Tests: `internal/agent/yield_test.go` (the F6600P mock in its parking mode: the relay pauses
instead of going offline, never logs in beside the owner while paused, a member's command waits, an
owner command takes the box back, the backoff takes it back once the owner's session is gone),
`internal/adapter/router/ztef6600p/yield_test.go`, `internal/adapter/controller/cli/relayip_test.go`
(the PC relay without `--relay-ip`), `internal/hub/relay/domain/status_test.go`, and
jest `ownerAtHome.test.tsx` (at home → local, away → relay, the switch both ways without an error
on screen, a member stays on the relay, a paused relay).

### The owner on the box keeps it: a read from the last read, a write takes the box back (#144)

> Since #168, an owner's read through the hub takes the box back again; what follows holds once the
> owner's phone has shown it is at home (see the next section).

Seen on 2026-11-29 (#143): the app's « at home » probe waited behind the box reads and missed, so the
phone switched to the relay while it was at home. Its next read through the hub was an owner command,
which by #94 meant « the owner is away »: the relay evicted the phone, the phone took the box back on
its next local read, and so on — « taking the box back » every few seconds in the PC relay's log.
The probe is fixed in the app (30946dc); the relay no longer trusts the path a command took either.

**Kergui decides for the owner who is on the box**, not by the path a command took
(`internal/agent/yield.go`, `exec.go` `ownerRead`, `lastread.go`):

- **The relay keeps its last read** of each read on its allow-list (`/api/devices`,
  `/api/wifi/ssids`, `/api/wifi/lock`, `/api/wifi/blocked`, `/api/filter`, `/api/usage`), with
  when it read it: every read the box answered 200 fills it, its own rounds (the device-list and
  SSID snapshots, the reserved Wi-Fi's state) as well as the household's commands. Memory only.
- **An owner read while the relay has yielded** (`GET`) does not take the box back: the relay
  answers it from that last read, the body exactly as the box gave it, and its signed result says
  so — `served_from: "snapshot"` and `as_of` (when it was read) beside `executed_at`
  (`trust.NewSnapshotResult`; both omitted on a result from the box, so an older app or hub reads
  it as before). The core hands them to the app (`servedFrom`, `asOf`), which dates the screen by
  `asOf` (`readAt` in `mobile/src/features/remote.ts`). An owner read that finds the owner's
  session on the box before the relay had noticed yields, pauses and is answered the same way.
- **An owner write** (`POST`, `PATCH`, `PUT`, `DELETE`) takes the box back at once, as #94 did: a
  write must apply. Its log line is the one left that says « taking the box back ».
- **The owner who really left**: a read the relay has no copy of, or one that arrives once
  `DefaultOwnerLook` (30 s, the backoff if shorter) has run since the relay last yielded, makes it
  look at the box — one login, which evicts nobody. A box that answers means the owner's session
  has gone: the pause ends and the read is answered fresh from the box. One still held renews the
  pause; the read is answered from the last read, or 503 `owner_at_home` when there is none. So an
  owner read waiting on the relay brings the next look forward from 2 min to 30 s at most, and the
  owner at home costs the box one parked login per half minute at most, and only while the app
  reads through the relay.

| # | Departure | Why |
|---|---|---|
| 76 | The owner's read through the hub no longer means « the owner is away »; only a write takes the box back | The app can reach the relay from home by mistake (#143); evicting the owner who asked starts the ping-pong. The owner on the box is the fact Kergui trusts, the path a command took is not. |
| 77 | The snapshot a paused relay serves is its last read, kept in memory per route, not the hub's stored snapshot | It covers every read on the allow-list (the hub keeps devices, observations and SSIDs only, #151 adds the others), it needs no new hub route, and it is the same bytes the box gave, signed in the result like any answer. A relay that restarts has none until it reads: the owner then gets `owner_at_home`. |
| 78 | The owner who left with a session still open on the box waits for the box to time it out (reads answered from the last read meanwhile), unless they write | Evicting on a read cannot tell the owner away from the owner at home on a missed probe; a write still applies at once, and `as_of` shows how old the data is. |

Tests: `internal/agent/yield_test.go` (the F6600P mock in its parking mode: an owner read while
paused is served from the last read, dated, without touching the box; one that finds the owner on
the box yields; one with no copy answers `owner_at_home`; an owner write takes the box back and
applies; once the owner's session is gone, a read after 30 s is fresh from the box; reads look at
most every 30 s), `internal/trust/command_test.go`, `mobilecore/remote_test.go`, and jest
`remote.test.ts`.

### The owner's command through the hub takes the box back, a read included (#168)

Measured on 0.3.2 (build 33) on 2026-12-01, after #144: once the owner left home, their phone's
admin session stayed open on the box ~5 min 15 to 5 min 30, and all that time the relay stayed
paused — « Relais en pause · lu il y a N min », with data up to 8 h old on the first try (the relay
had restarted while the phone held the box). Fresh data only ~5 min 35 after leaving. And the
paused relay still read the device list and the reserved Wi-Fi (5 requests each) every ~2 min.

- **A command the owner signed that reaches the relay through the hub, a read as much as a write,
  takes the box back at once** (`internal/agent/exec.go` `execute`, `batch.go`; `yield.go`
  `takeBack`), whatever session the owner left open. The owner's phone at home talks to the box
  itself, never through the relay: a command that came by the hub says the owner is not on the
  LAN. Only the hub's long poll (`serveOne` → `execute`) brings one; the relay's own reads
  (its rounds, `a.read` / `a.call`) never take the box — #144 holds at home.
- **The ping-pong #144 was about stays away**: if the owner's session takes the box again within
  `DefaultHomeProof` (2 min) of a command that took it back, the phone is at home after all (the
  app reached the relay on a missed « at home » probe, #143). Until the box is free again (a probe,
  a read or a round finds it free), the owner's reads are answered from the last read, dated,
  exactly as #144 describes, and only a write takes the box. So a missed probe costs the owner at
  home one eviction, not a fight.
- **A paused relay asks the box one thing**: once its backoff has run out, one probe —
  `GET /api/filter`, one login and one page (`probeRoute`, `Agent.probeBox`) — tells whether the
  box is free. The owner still there renews the pause and nothing else is read: no device list,
  no reserved Wi-Fi (`maybeWiFiLock` does nothing while paused). A free box ends the pause and the
  round's reads go on at once. An adapter without the filter (501) leaves the look to the round's
  first snapshot, as before.

| # | Departure | Why |
|---|---|---|
| 91 | The owner's read through the hub takes the box back again (reverses #76 / #78) | Waiting for the box to drop the session left open kept the owner away on old data for ~5 min 30; the phone at home never goes through the relay, so the hub's path is the sign that they left. |
| 92 | … unless the owner's session takes the box again within 2 min of such a take-back | That is the phone at home on a missed probe (#143); from then on reads come from the last read until the box is free, so there is no ping-pong. |
| 93 | A paused relay's only box call is a probe of the filter's state, once per backoff | The device list and the reserved Wi-Fi cost 5 requests each, beside the owner's session, to learn one thing: is the box free. |

Tests: `internal/agent/yield_test.go` (the F6600P mock in its parking mode, the fake clock: an owner
read through the hub with the owner's session open takes the box back and answers fresh in under
5 s, with the clock still; the relay's rounds never take the box at home over ten backoffs; paused
for 5 min the relay asks the box nothing but the probe, once per backoff, and reads again in the
round the box is free; the owner's phone taking the box again right after a take-back brings back
#144's « last read » rule until the box is free), `internal/agent/batch_test.go` (a lot takes the
box back the same way, or follows the « last read » rule with the phone at home).

### Away, only the probe asks for the box (#150)

Measured on 2026-11-29 (Wi-Fi off, mobile data, 3 min): the relay answered in 8 s, the box again
17 s after the Wi-Fi came back, but the whole time away `GET /api/devices -> 502` came every 33 s,
each after its 3 s connection timeout, and the Wi-Fi networks were read through the relay once only.

- **The reads every 33 s were the Android watch** (`WatchService.kt`: 30 s between two reads, plus
  the 3 s of the failed one), not the screens: in remote mode they read nothing of the box. The
  app's « at home » probe now tells it (`watchAway`, `WATCH_AWAY_MS` = 60 s, renewed by each probe
  that finds the phone away, every 20 s while the app is open). Meanwhile the watch does not read
  the box. Once that runs out (the app closed), or once one of its reads found the box gone, it
  asks the same probe itself (the pinned certificate at the box's address, no login) and reads
  the box only once that answers. So the probe alone decides the return.
- **The networks through the relay are read every 30 s**, like the device list (at home, still
  when the tab asks: the box keeps one admin session).
- **No error banner during a switch** while data is shown: since #147 the banner shows only with
  nothing on screen, and a read failing during a switch is retried quietly (#136).

Tests: jest `relayAway.test.tsx` (3 min through the relay with Devices and Wi-Fi mounted: no box
read but the probe, the watch told away and back, the networks never a minute old, no banner nor
« Hors ligne » while leaving).

### The household's names through the relay (#95)

Seen on 2026-11-25, once a household had added a relay: devices the owner had renamed showed their
raw names away from home. Through the relay the list is the relay's own core's, and the names lived
only in the owner phone's core; nothing carried them over.

Each side keeps its own copy of the labels (name and notes) with **when** each was set — the
`devices.label_at` column (Unix ms, migration `0011_label_at`), `LabelAt` in `GET /api/devices`
(omitted when never set), `GET` / `POST /api/labels` on every core — and when they meet the later
edit wins (a tie keeps what is there, so applying the same labels twice changes nothing):

- **A rename on a core** (the app's « Renommer », the CLI, the web dashboard) is stamped by that
  core, never earlier than the stamp it replaces. A backup import stamps the names and notes it
  changes.
- **The owner's phone sends its labels to the relay** in a command the owner signs:
  `POST /api/labels` `{labels: [{mac, name?, notes?, at}]}`, on the relay's allow-list and on the
  hub's `carried` list. It sends them after every rename, at home as well as away, and whenever the
  relay is behind: no send yet for this household, another relay holding the lease (`agentId`), a
  label newer than the last send, or a relay list read after the last send that still lists an
  older label. A send that fails (relay offline, hub or relay too old) is tried again later; the
  name stays on the phone meanwhile.
- **A rename through the relay** (a member with a control delegation; the owner away, after its own
  core) is kept by the relay, which lists it with its time; the owner's phone takes every label of
  the relay's list later than its own into its core when it reads that list (at home too, from the
  relay's last snapshot), so the rename also ends up in the owner's core and its hub backup.
- **Until the relay has them**, the list shown through the relay is merged with the phone's own
  labels by MAC, the later one winning (`mobile/src/features/labels.ts`, `mergeLabels`), plus the
  renames this phone just sent: a name never looks « reset ». A member's phone keeps no labels of its
  own (it has no box): it shows what the relay keeps.

| # | Departure | Why |
|---|---|---|
| 51 | The relay takes names only from a command the owner (or a control delegation) signed, not from the hub's backup (#88) | A name is not cosmetic on the relay: a named device is accepted under auto-reject. The backup is the hub's word; the owner key stays the root of trust, the hub only carries. |
| 52 | `POST /api/labels` is not box work: the relay runs it while paused for the owner at home (#94), from the owner without taking the box back, and from a member without the `owner_at_home` refusal | The owner's phone at home sends its renames this way; taking the box back would evict the very session that sent them. |
| 53 | Last write wins by the editor's clock, per device, name and notes together; a missing `name` or `notes` leaves that field | Simple, and the same rule on every side. A phone with a wrong clock can win or lose an edit; a rename on a core is never stamped before the label it replaces, so the latest local action always travels. |
| 54 | The owner's phone sends all its labels in one command, not a diff | A few hundred labels at most (≤ 2000, ≤ 500 characters each); a new relay, or one that missed a send, catches up in one command, and the relay's rule makes a resend harmless. |

**Deploy the hub before the app**: an older hub refuses `POST router/commands` for `/api/labels`
(403 « the relay does not run this route »), and an older relay refuses it (403); the app retries
later and keeps showing the merged names meanwhile, so nothing breaks, the names just do not reach
the relay. No new field in any hub request or answer.

Tests: `internal/agent/labels_test.go` (two real cores on the F6600P mock: a new relay receives
the owner's names; a member's rename through the relay persists there and reaches the owner's core;
an older edit loses, a later one wins; a rename at home reaches the paused relay without touching
the box; a malformed set or a stranger's key is refused), `internal/adapter/persistence/sqlite/labels_test.go`
(last write wins, stamps), `mobilecore/remotereq_test.go`, `internal/hub/relay/handler/carry_test.go`,
and jest `labels.test.tsx` (the merge; the owner's names sent to a new relay, again when it is
behind; a rename through the relay lands in the owner's core; the Devices tab away shows the owner's
names; a member sees them).

## The reserved Wi-Fi through the relay (#109, RFC-007 D9)

Six routes join the allow-list on purpose (`TestAllowList_IsExactlyIssue50`): `GET /api/wifi/lock`
(op `wifi_lock`, a read: it runs on an unverified box model), `POST /api/wifi/lock/close`,
`/open`, `/window`, and `PUT` / `DELETE /api/approvals/+` (op `wifi_lock_write`). The writes
are refused with 501 `unverified` (#96) until `wifi_lock_write` is validated on hardware (live
session #101); the close's preview (`{"preview": true}`) writes nothing and runs. The relay runs
`PUT` / `DELETE /api/approvals/+` itself, on the box side only, through its own calls
`POST /api/wifi/lock/admit | withdraw | reclose` (in `httpapi`, never on the allow-list): one
address added or taken off, every other rule kept — the relay never rebuilds the allow list from
a list of its own.

- **Closing from away**: `POST /api/wifi/lock/close` needs the relay to know its own address on
  the box (409 `relay_unknown` otherwise): the use case puts it in the allow list.
- **The relay's address**: it marks its own entry `"Relay": true` in the device list it signs;
  the owner's core, once the signature checks out against the bundle, keeps that address among
  the box's relays (`/api/relay-devices`), so a close lets the relay in.
- **The add window** is signed by the owner's phone in the relay policy (`wifi_window`: box =
  the bundle's router pin, the networks, start, deadline, 15 min at most), again for each
  « Encore 5 min »; « Refermer maintenant » and « Rouvrir » withdraw it. At the deadline the relay
  closes those networks again (`reclose`, itself first in the list if missing), once. Its
  heartbeat carries `wifiLock: closed | open | window` and `wifiLockUntil` (omitted on a box
  without it); `window` means the box still leaves the signed window's networks open, deadline
  passed or not.
- **« Votre Wi-Fi est resté ouvert »**: 10 minutes past that deadline, the lease holder still
  saying `window`, the hub tells the household once per deadline (`hub_wifi_left_open`), on
  WhatsApp and in a notification.
- **WhatsApp « OK »**: Wi-Fi open, as before. Reserved and no window running: « Votre Wi-Fi est
  réservé à la maison : ouvrez Kergui et touchez Ajouter un appareil. », nothing recorded. During
  the window: the hub's narrow key (`hub_block`, which may now also sign `PUT
  /api/approvals/{mac}`, within the same rate limit) asks the relay, which runs it only for a
  device it saw arrive itself (absent from its previous device list, present since a moment inside
  the signed window) while that window runs; the approval is recorded on the hub only once the
  relay says the box took it.
- **« 1 »** is « Couper internet »; on a reserved Wi-Fi the relay also takes the device off the
  allow list (never a relay nor a protected device, #106), and the hub withdraws its approval.
- **The household's wish** (#132): the owner's phone also signs, in the relay policy
  (`wifi_intent`: box, reserved or not, the household's and the visitors' networks, « Réserver
  aussi le Wi-Fi des visiteurs », since when), what it last asked of the Wi-Fi, again after each
  « Réserver » and « Rouvrir ». The relay hands it to its core (`POST /api/wifi/lock/adopt`, its
  own call), which keeps it beside its own intent and never writes the box: only the « found
  open » watch reads it, the later of the two deciding. The relay's own intent, which a block
  through the relay reads, stays the relay's, so « 1 » never rebuilds the allow list from the
  relay's approvals.
- **« Le Wi-Fi a été ouvert en dehors de Kergui. Le refermer ? »** (#132): the relay's core finds
  the Wi-Fi the household reserved open with no add window (the box's page, a phone at home) and
  never closes it on its own; the heartbeat carries `wifiLockFoundOpen` (since when, RFC 3339,
  omitted otherwise) and the hub tells the household once per opening (`hub_wifi_found_open`), on
  WhatsApp and in a notification (`kind: wifi_found_open`, which opens the Wi-Fi tab). The relay's
  auto-reject runs meanwhile (RFC-007 D5).
- **WhatsApp « REFERMER »** (also « LE REFERMER », « FERMER »; #132) answers no alert: for each
  household of the number whose lease holder says the Wi-Fi is found open, and for an admin, the
  hub's narrow key signs `POST /api/wifi/lock/close` with no body (same rate limit). The relay runs
  it only while its core, read fresh, finds the reserved Wi-Fi open (409 `not_found_open`
  otherwise), after `wifi_lock_write` is validated (501 `unverified`, a preview body included), and
  then reserves it again itself (`POST /api/wifi/lock/reserve-again`, its own call): the networks
  back to `Allow`, the box's rules kept, itself first in them; never the close the hub's body would
  ask.
- **The relay on a PC** (`kergui serve`, #142) serves the same routes with the phone's use case:
  the state in its heartbeat, the signed window closed again, « OK », « 1 », the wish and
  « REFERMER », the PC always in the list (`--relay-ip`, else the address it routes the box
  through). It keeps none of the household's approvals, so it never builds the list:
  « Réserver à la maison » through it, the preview included, answers 501 (the list would hold the
  PC alone); the household reserves from the app at home, or through a phone relay.

| # | Departure | Why |
|---|---|---|
| 55 | The window rides in the relay policy, not a new signed object | It is already owner-signed, versioned forward and carried by the hub; a new version per « Encore 5 min » is what « signed again » means. Only the owner's phone can sign it, so a co-owner's window is not relayed. |
| 56 | The relay's first device list is a baseline: nothing in it « arrived » | A relay that restarts during a window cannot tell who joined before it looked; refusing is the safe side, the app still authorises. |
| 57 | The relay re-closes the signed window's networks even if the owner reopened them and the policy did not reach it | It cannot tell a window left open from an « Rouvrir » it did not hear of; the result is the household's last reservation, with its own phone in it. |
| 58 | The household's wish rides in the relay policy too, the later one winning on the relay's core (#132) | The relay is another core: without it, a Wi-Fi reserved on the phone at home was never « found open » by the relay, and nobody was told on WhatsApp. « Later wins » is the backup's rule (RFC-007 D10). A reopening the policy has not brought yet can be told once as an opening; the relay is paused while the owner's phone holds the box at home, which is when that happens. |
| 59 | « REFERMER » flips the networks back to `Allow` instead of the phone's full close | The relay knows no approvals and never rebuilds the list (#109); a box opened on its page keeps its rules. A box whose rules are gone refuses `Allow` (W2): the household is sent to the app's « Le refermer », which rebuilds the list from its approvals. |

### A new device in under a minute (#140)

Reported on 2026-11-28 (0.2.0, F6600P, PC relay): alerts arrived 15 to 20 minutes late. A new
device must reach the household in under a minute, at home and away.

What each step cost, from the code and the PC relay's log of that day:

| Step | Before | Now |
|---|---|---|
| Relay reads the stations (`observations`) | every 60 s, checked only between two 25 s long polls: one read every ~81 s in the log, so up to ~85 s | every 15 s (`Timings.ObservationsEvery`), the long poll comes back when the next one is due (`untilNextSnapshot`): ≤ 15 s + the read (3 s on the F6600P) |
| Hub groups the arrivals (`AlertWindow`) | 2 min | 15 s |
| Hub announces closed windows (`inventory.SweepInterval`) | every 10 s | every 5 s |
| Outbox → alerts module → Expo / WhatsApp | ≤ 1 s, then the send | unchanged |
| **Box → push handed to Expo, away** | **up to ~3 min 40 s** | **≤ 25 s + 15 s + 5 s + 1 s ≈ 46 s** |
| Phone at home, Android watch (`WATCH_INTERVAL_SEC`) | 30 s + the read | unchanged |

The 15 to 20 minutes themselves came from the owner being at home: the owner's app (the watch every
30 s, the open app's « at home » probe every 20 s) holds the box, so the relay is paused (#94) and
sends the hub nothing — the log shows no observations from 18:58:18 to 19:17:17 while it kept
finding `192.168.1.17(user)` on the box. The hub's alert then waits for the pause to end, and at
home only the phone's own watch can ring. The watch rings within 30 s if Android lets it run; on a
phone that has not exempted Kergui from battery optimisation (or under ColorOS's own background
limits) its ticks wait for the Doze maintenance windows — the likely reason it did not ring first,
not confirmed on the phone (its journal's « veille: » lines tell). Besides, the
0.2.0 APK was built without an EAS project id, so it registers no push token: away, the hub's alert
reached the phone by WhatsApp only. `mobile-release.yml` now passes `KERGUI_EAS_PROJECT_ID`
(variable) and the Firebase file (secret `ANDROID_GOOGLE_SERVICES_JSON_B64`); both unset, push stays
off as before.

| # | Departure | Why |
|---|---|---|
| 58 | `observations` every 15 s, `devices` still every 60 s | Only the observations feed the hub's diff; the device list is what the app opens on and costs another read. 3 s of box every 15 s is the price of the minute. |
| 59 | The long poll is cut short for the next due snapshot, never below 1 s, and not while paused | A snapshot due right after a 25 s wait would be 25 s late; a kind that keeps failing must not turn the loop into a spin; a paused relay takes no snapshot. |
| 60 | A 15 s grouping window instead of 2 min | The window delays the first arrival by as much. 15 s still groups what one poll and the next see. |
| 61 | A paused relay still reads nothing | The box keeps one admin session and the owner's wins (#94). While the owner is at home the hub is blind, and the alert is the phone's watch's: it needs the battery exemption. |

Tests: `internal/agent/alertdelay_test.go` (the F6600P mock on a clock moved by the relay's own
waits and the box's measured read times: a device that joins just after a read is on its way to the
hub 15 s later, within `RelayReportBudget`; the paused relay does not spin), `internal/hub/app/
alertdelay_integration_test.go` (Postgres, the production window on a hand-moved clock: nothing
before 15 s, the push right after; relay + hub + 10 s for Expo and FCM < 1 min), jest
`alertDelay.test.ts` (the watch's interval and the next reading).

### The household's base in the hub's alerts (#141)

Seen on 2026-11-28 (0.2.0, F6600P, a PC relay): once the owner left home and the relay had the box,
devices approved at home came back « à vérifier », a WhatsApp alert rang at every connection of a
device the owner knew, and no alert carried the owner's names. The hub's approvals logic itself was
right (an address approved on the hub never alerted); what it alerted from was not the household's
base:

- **the names never reached the hub**: they lived in the owner's core and the relay's (#95), and the
  observations the hub diffs carry the box's host name only (and `/api/labels` was a 404 on the
  phone's core until #136, so the relay had none either);
- **the owner's phones** (#87) are never in the approvals (the core marks them, it does not approve
  them), and the diff did not read them: the owner's phone coming home rang;
- **the arrival rule of #58** alerted on every return of a known address nobody approved on the hub,
  while at home the owner rule (2026-11-23) approves a device that stayed 15 minutes;
- **approvals made at home could stay on the phone**: those the owner rule makes while reading the
  list were sent at the next read only, those of the Android watch only once the app read the list
  at home again, and away nothing was sent at all.

| # | Departure | Why |
|---|---|---|
| 62 | The hub alerts on the **first sighting** of an address only; a known address that leaves and comes back alerts nobody, approved or not (supersedes #58 on the hub) | The owner's rule of 2026-11-28: an alert is for a device the household's base has never seen. The approvals, the owner's phones and the relay still keep a first sighting silent. The app's own check at home (`alerts/diff.ts`, `WatchService.kt`) still signals the return of a device nobody authorised: the owner rule approves it after 15 minutes there. |
| 63 | The relay signs the household's names into its observations (`names`: `{mac: name}`, names only, never the notes); the hub keeps the name of each address (`hub_inventory_macs.name`, migration `0004_device_names`), and the alert, the push and the replies call a device by it (« Console de Moussa, à 21 h 05 », « L'appareil « Console de Moussa » est bloqué ») | One base of names: the relay's (#95), which the owner's phone keeps up to date at home and away. A snapshot without the field (a relay older than #141) leaves the hub's names; an empty set removes them. A name does not approve on the hub: a member with a control delegation may name a device, only the owner or an admin approves one. |
| 64 | The diff reads the owner's phones of the owner key in force: they never alert | The household's by definition, like the relay; a phone that reset its Wi-Fi profile comes back under a new private address. |
| 65 | The app sends its core's unsent approvals right after a read of the box, and, away, before it reads the hub's list (the owner's phone; a member's core is not the household box's) | The list and the alerts away are the ones of home, without waiting for the next read at home. |

**Deploy the hub before the relays**: an older hub ignores the `names` field (no alert carries a
name until it is deployed), an older relay sends none (the hub keeps what it has). The migration only
adds a column with a default.

Tests: `internal/hub/inventory/usecase/diff_test.go` (`TestDiff_KnownAddressNeverAlertsAgain`, the
names, the owner's phone), `internal/hub/alerts/usecase/name_test.go` (the texts with the owner's
name), `internal/agent/labels_test.go` (`TestLabels_TheObservationsCarryTheHouseholdsNames`),
`internal/hub/e2e/household_base_e2e_test.go` (relay, hub, WhatsApp and push end to end: approved
and named at home → silent through the relay; named but not approved → one alert, with its name; the
owner's phone silent; nothing rings on the returns), and jest `approvals.test.ts`,
`homeRelaySwitch.test.tsx`.

### The reserved Wi-Fi in the household's backup (#110, RFC-007 D10)

The backup the hub keeps per household and box (#88) now carries the reserved Wi-Fi, so a new phone
gets it back: in `appareils.csv`, `autorise` and `deconnecte_wifi` (`oui` / `non`) for each device,
and a third file, `wifi.csv` (`reserve`, `reseaux_maison`, `reseaux_visiteurs`,
`visiteurs_reserves`, `depuis`). Only the owner's phone writes them; the PC relay's daily backup
(`kergui export`) has neither. No new route and no new field in a hub request: the archive is the
same `PUT` / `GET`, still rewritten from its known columns only (`backup.Read` / `Bytes`).

| # | Departure | Why |
|---|---|---|
| 66 | `backup.Merge` keeps a flag the incoming archive does not know, and of two `wifi.csv` the later `depuis` (a tie: the incoming one) | Two sources send (the phone, the PC relay): the PC knows nothing of the reservation, and must not erase what the phone sent once a day. An old phone's backup must not turn back a later « Rouvrir » either. |
| 67 | Restoring writes the intent, never the box, and never an add window | The hub's word reaches the box only through the household's own gesture (decision 51's rule): a backup restored says « Réservé à la maison » and, if the box is open, « trouvé ouvert », and the household reserves it again by hand. A window restored could close the box at its deadline. |
| 68 | The import authorises the devices the backup marks `autorise: oui` (and, when the column is absent, the named ones, as before) | The approvals already live on the hub (#58); the backup gives the hub no power it did not have. Nothing it restores is written on the box. |

**Deploy the hub before the app**: an older hub reads the archive, drops the new columns and
`wifi.csv` when it rewrites it, and the phone's next backup sends them again once it is deployed.
An older app reads a new archive (it ignores the columns and the file).

Tests: `internal/backup/backup_test.go` (round trip, an older backup, the merge with a PC's
backup), `mobilecore/backup_wifilock_test.go` (a reserved household restored on a new phone on the
F6600P mock: state and approvals kept, the box not written at the import nor at the next
listings; an older backup leaves a later « Rouvrir »; the `autorise` column decides).

### « Retirer ce relais » (#138)

In « Relais à la maison » the owner removes a relay (a titled confirmation, the red « Oui,
retirer »). `relays.remove` has the owner's core sign the next bundle with the change
`removeRelay: agentId` (`trust.Bundle.RemoveRelay`: the relay leaves `relays`, its key goes to
`revoked`), uploads it, then `DELETE …/agents/{id}`. A bundle that no longer lists the relay (a
removal whose second step failed) is not signed again; the hub is asked again.

| # | Departure | Why |
|---|---|---|
| 69 | The removed relay's key is listed in `revoked`, and `Bundle.Relay` / `RelayByKeyID` skip a revoked key; pairing the same key again (`PutRelay`) lifts it | A relay, a phone or a hub holding an older bundle refuses it by name; the relay itself reads it as « removed » rather than « not signed in yet ». |
| 70 | A revoked agent's token answers **410 `RELAY_REMOVED`** on every `/relay/v1` route; a token that is missing, unknown or unreadable still answers the same 401 | Only the holder of that token can be told, and it must stop for good, not retry as if the hub were down. A database blip (401) never stops a relay. |
| 71 | The revocation frees the lease the relay held (`relay.Module.ReleaseAgent`, wired by `agents.Module.OnRevoked`), in the same request | The next relay takes the box on its next heartbeat, not a minute later. |
| 72 | The relay stops on its next contact, whichever comes first: a bundle that revokes its key or no longer lists it after it did, or the hub's 410. `Run` returns `agent.ErrRemoved`, the status is `removed`, it neither long-polls nor reads the box, refuses any command (`relay_removed`), and stays removed after a restart (the bundle saying so is kept) | `kergui serve` logs it and keeps serving the API; the phone relay shows « Ce téléphone n’est plus un relais ». A relay never listed (paired, the six digits not yet confirmed) waits as before. |

No migration, and any deployment order works: an older hub answers 401 to the removed relay
(which then stays « offline » instead of stopping) and keeps its lease until it runs out; an older
relay reads the 410 as a hub that does not answer. Either way the bundle makes every phone, and a
new relay, refuse the removed one.

Tests: `internal/trust/relayremove_test.go`, `mobilecore/owner_test.go`
(`TestSignTrustBundle_RemoveRelay`), `internal/agent/removed_test.go`,
`internal/hub/app/relay_integration_test.go` (`TestRelay_RevokedAgentLosesEverything`,
`TestRelay_RemovingTheHolderFreesTheLeaseAtOnce`), `internal/hub/e2e/relay_removal_e2e_test.go`
(two real relays on the mock box: the holder removed stops with `ErrRemoved`, the other takes the
box and runs the next block, no further login).

### The daily backup of each device's consumption (#139)

Asked on 2026-11-28: every 24 h, a backup of each device's consumption, without counting a day twice
when several cores measure (the owner's phone, the PC relay, a phone relay — each keeps its own
`usage` by month and `usage_daily` by day, one row per device). Checked on the PC relay on
2026-11-29: 22 devices, the 28th and the 29th in `usage_daily`, the month equal to the sum of its
days, a sample a few minutes old.

- **The archive** gains an optional fourth file, `conso_jour.csv` (`mac, jour, octets, envoyes,
  recus`): every core's export (`sqlite.ExportArchive`) writes its `usage_daily` there. An archive
  without it (an older core, a hand-made one) keeps its two files byte for byte.
- **Who sends, every 24 h**: the lease holder. The PC relay already sent its export once a day while
  it holds the lease (#90); a **phone relay** now does too (`agent.Config.Backup`, the core's plain
  export, never the closed Wi-Fi's part: the owner's phone runs it). A standby relay sends nothing.
  The owner's phone keeps its own daily send (#89), which also carries the approvals and the reserved
  Wi-Fi: the merge rule below, not exclusivity, is what keeps a day from counting twice.
- **The hub** merges by (box, device, day) and keeps, per box, when the last archive that carried
  the days came and from whom (`dailyAt`, `dailyBy` on the backup routes). « Paramètres de
  sauvegarde » shows it: « Sauvegarde quotidienne de la consommation · Dernière : … par le relais ».
- **An import** (a new phone, « Importer une sauvegarde ») applies the days the same way and raises
  the month to the sum of its days.

| # | Departure | Why |
|---|---|---|
| 73 | A day seen by two cores keeps the **larger** figure, never the sum; a month is then at least the sum of its days | Every core reads the same box counters and adds what moved since its own last reading, so two cores that measured the same day each saw that day's traffic, not two disjoint halves: a sum counts it twice. A core's samples carry no time span, so the hub cannot cut them into disjoint slices. The larger figure is the core that missed the least; a day only one side has is kept, and the month follows, so no day is lost. |
| 74 | The hub keeps the days of the cores' retention (13 months) counted back from the latest day it holds | The archive stays far under its 2 MiB, and a restored phone gets the history its Max screen can show. |
| 75 | `dailyAt` / `dailyBy` are two nullable columns (`hub_backups` migration 0002) and omitted from the JSON until set | Additive and safe on the production hub; an older app ignores them, a new app on an older hub says nothing of the daily backup. |

Compatibility, either order: an older hub reads a new archive and drops `conso_jour.csv` when it
rewrites it (the next daily send brings the days again once it is deployed); a new hub merges an
older relay's or app's archive without touching the days or `dailyAt`. An older app imports a new
archive without the days.

Tests: `internal/backup/daily_test.go` (round trip, an older archive, the relay then the phone and
the other way round give one day with the larger figure and the month as the sum, retention),
`internal/adapter/persistence/sqlite/backup_daily_test.go`, `internal/agent/backup_daily_test.go`
(the lease holder sends the days every 24 h on a fake clock; a standby relay sends nothing),
`mobilecore/relayrun_test.go` (`TestRelay_SendsTheDailyBackupWithTheDays`),
`internal/hub/backups/usecase/daily_test.go`, `internal/hub/e2e/backups_daily_e2e_test.go` (real
hub and Postgres), and jest `hubBackup.test.ts` (a send every 24 h on a fake clock, the daily line's
status) and `hubBackupSettings.test.tsx`.

### One month at home and through the relay (#149)

Seen on 2026-11-29, the same month on the same box: at home « Ce mois-ci : 1,2 To », through the
relay 29 Go. At home the tab read the phone's base, through the relay the relay's, which only counts
since it started (2026-11-28); the two met only on the hub (#139), never on screen. Besides, an
import (« Importer une sauvegarde », a sign-in) wrote the other side's days and months into the
phone's own figures, and the phone's next samples added to them: a day both had measured counted
the overlap twice (`TestImportThenSampling_CountsADayOnce`).

- **Two sides in every core.** A core's own samples go to `usage` / `usage_daily` as before; what
  other cores measured goes to `usage_others` / `usage_daily_others` (sqlite migration 0016), each
  month and day its larger figure. An import, the relay's answer and the hub's backup land there.
- **One rule.** `GET /api/usage` merges the two per device and day by `domain.MergeUsage`, the
  hub's rule (D73): a day both saw keeps the larger figure with its split, a month is the largest of
  each side's month and the sum of the merged days. A month without days (from before the days,
  or from an older backup) is a floor, never added to the days: what it holds may be those days.
  Each figure carries its `days`, `split_since` and `others`; the export writes the merged figures.
- **The phone is the screen.** Through the relay the app hands the relay's answer (now with its
  days) to its core (`POST /api/usage/others`) and shows the core's merged month; a core that
  cannot merge leaves the relay's figures, « Compté quand Kergui tourne, sur le relais ». At home the
  app reads the hub's backup every 6 h, its consumption only, so the relay's days count there too.
- **The screen says it.** « Compté quand Kergui tourne, sur ce téléphone [et le relais] » ; under a
  device, « ↑ … envoyés · ↓ … reçus » only when they cover its whole figure, else « dont ↑ … · ↓ …
  depuis le 22/11 » (the direction is kept since #32, 2026-11-22; months from older backups have
  none), and no line when nothing is split.

| # | Departure | Why |
|---|---|---|
| 79 | The merge is in each core, on the phone, not on the hub | The phone is the only screen; it has its own days and gets the relay's from its answer or the hub's backup. The hub keeps merging the daily backups as before (D73, unchanged): it had no double count. |
| 80 | A month without days is a floor (`max`), not added to the days | Its undated part may be the very days the other side measured (an older phone's month and the relay's 28th); a sum would count them twice. The total may be lower than the truth, never higher, like everything Kergui counts. |
| 81 | What was mixed into a phone's own figures before #149 stays there | Nothing tells the imported part from the measured one. It is a floor in the merge, so it is counted once. |

Tests: `internal/domain/usage_merge_test.go`, `internal/adapter/persistence/sqlite/usage_others_test.go`,
`backup_daily_test.go` (`TestImportThenSampling_CountsADayOnce`), `mobilecore/usage_others_test.go`
(`TestUsage_SameTotalAtHomeAndThroughTheRelay`: two cores on the F6600P mock on fake clocks, the
hub's `backup.Merge`, the same month at home and through the relay, the hub's own); jest
`usageSplit.test.ts`, `usageTab.test.tsx`, `remoteHouse.test.tsx`, `hubBackup.test.ts`. Maestro:
`mobile/.maestro/conso-who-steps.yaml`.

### Every screen opens on the relay's snapshot (#151)

Measured on 2026-11-29: a read by command through the relay takes 3.5 to 24 s (about 11 s median).
Only the device list opened on the snapshot the relay pushes to the hub; the Wi-Fi networks (in
the `ssids` snapshot all along), `/api/wifi/blocked`, `/api/usage` and `/api/wifi/lock` were one
signed command per screen and per read.

- **Three more kinds** (`internal/snapshot`, `internal/agent/snapshots.go`): `wifi_lock` (the
  `/api/wifi/lock` JSON as it is: state, window, lists), `wifi_blocked` (`/api/wifi/blocked`), `usage`
  (`/api/usage`, the month with its days, sampled first like the household's read). Each body is the
  route's answer byte for byte, so the app's screen code is the command's. A route the box cannot
  serve (501) is pushed with an empty body: the app says « pas sur cette box » without asking.
- **Its pace, and after a write that changes it.** `wifi_lock` and `wifi_blocked` every 60 s
  (`SnapshotEvery`; the reserved Wi-Fi's read is the one the heartbeat already made, the box is not
  read twice), `usage` every 2 min (`Timings.UsageEvery`). `onWrite` is now per path: a Wi-Fi cut
  pushes the deny list, the reserved Wi-Fi and the device list again, a rename the networks, no write
  the consumption. The new kinds come after the observations in a round, so the new-device alert's
  budget (#140) is unchanged.
- **The hub keeps one per kind and per household** (`hub_relay_snapshots`, unchanged), bounded:
  `snapshot.MaxBytes` (512 KiB, a hundred devices' month with its days is about 250 KiB), a kind it
  does not know is answered 204 and not kept. `GET router/snapshots/{kind}` serves `ssids`,
  `wifi_lock`, `wifi_blocked`, `usage` (and `devices`) like `router/devices`: `{snapshot, agentId,
  asOf}`, the relay's signed bytes; 404 for none yet, or for `observations`. Signed, not sealed, as
  the device list: the hub carries what the relay read and cannot change it.
- **The app opens on it** (`mobile/src/features/relaySnapshot.ts`, `openOnSnapshot`): the core
  checks the relay's signature (`OpenSnapshot`, as `OpenDeviceSnapshot`), the screen shows it and
  its `asOf`. A command goes only when the snapshot is older than its kind's freshness
  (`FRESH_FOR_S`: the cadence and 30 s more), in the background while the snapshot stays on
  screen, or at once on a pull-to-refresh, a « Réessayer », or after the app's own write. Conso
  hands the snapshot's month to its core (`POST /api/usage/others`) exactly as the command's
  answer (#149), and shows the merged month.
- **Older pieces keep working.** An older hub answers 404 to `router/snapshots/…`, an older relay
  pushes none of the new kinds, and a snapshot the core does not believe is dropped: the screen is
  read by command, as before. An older hub stores the new kinds and serves none; an older app
  never asks for them.

| # | Departure | Why |
|---|---|---|
| 82 | One generic route, `GET router/snapshots/{kind}`, beside `router/devices` | The device list keeps its route for the apps already out; a route per kind would be four copies of one handler. |
| 83 | A 501 is an empty snapshot, not a failed one | Otherwise a box without the reserved Wi-Fi would make the app ask by command at every opening, and the relay log a warning every minute. |
| 84 | The app refreshes by command after its own write, not from the snapshot | The relay pushes after the write's result: the hub may still hold the old one when the app reads again. |

Deploy the hub first, then the relays (`kergui serve`, the phone relay in the app), then the app;
any order works, each newer piece falling back on the older one's behaviour.

Tests: `internal/agent/snapshotkinds_test.go` (the kinds signed and pushed, each at its pace, after
the write that changes it, empty for a box that cannot), `internal/hub/relay/usecase/snapshot_test.go`
(one per kind, bounded, unknown kinds dropped), `internal/hub/app/relay_integration_test.go`
(`TestRelay_EachScreensSnapshotIsServed`, Postgres), `internal/hub/e2e/remote_e2e_test.go` (the PC
relay on the mock F6600P, the owner's real core opens each snapshot, the reserved Wi-Fi pushed
again after a block), `mobilecore/snapshot_kinds_test.go` (`OpenSnapshot`); jest
`relaySnapshots.test.tsx` (each tab from its snapshot with a relay that never answers, an old one
refreshed in the background, a pull-to-refresh, a snapshot not believed).

### One signed command for a refresh's reads (#152)

Through the relay a screen's refresh sent one signed command per read (`/api/wifi/ssids`,
`/api/wifi/blocked` and `/api/usage` at the same second in the log of 2026-11-29): each woke the
relay's long poll, took the box, and was followed on its own by the phone (`router/commands/{id}`
every 1.5 s).

- **A lot of reads** (`internal/trust/batch.go`): `GET /api/batch`, whose signed body is
  `{reads: [{method: "GET", path}]}`, 1 to `MaxBatchReads` (8) distinct reads, no query string, no
  lot inside a lot. Its method is GET, so the scope rules are a read's (#47): a view delegation may
  send one, owner-only, an expired or revoked delegation and the hub's narrow key may not, as for
  any read.
- **The relay** (`internal/agent/batch.go`) runs it only when every read is a GET of its
  allow-list (one that is not refuses the whole lot, 403 `batch_refused`, before anything is read),
  one after the other, without the lot's body, on its single box session (the in-memory API's
  `router.SharedGateway`): each read is answered exactly as it would be alone, the consumption
  sampled first. The owner's lot follows #144 read by read: from the last read while the relay has
  yielded, one look at the box per lot at most (once a read finds the owner on the box, the others
  are answered from their last read or `owner_at_home`), never taking the box back. A member's lot
  waits while the owner is home (503 `owner_at_home`, the whole lot).
- **One signed result** (`trust.NewBatchResult`): status 200, `reads: [{path, status, body,
  served_from, as_of}]` inside the signed payload, so the hub cannot change one answer without
  breaking the signature. The core's `VerifyCommandResult` checks it once and returns `reads`
  (`servedFrom`, `asOf`); `SignRemoteRequest` signs a lot only of the reads it signs alone
  (`devices`, `wifi/ssids`, `wifi/blocked`, `usage`). The hub carries it (`carried`), only when it
  would carry each read alone (`mayCarryBatch`).
- **The app** (`mobile/src/features/remote.ts`): a GET of those four routes waits
  `READ_LOT_WINDOW_MS` (100 ms) for the others of its refresh; two or more leave as one lot, a read
  alone goes alone, the same read twice is asked once. Each read gets its own `VerifiedResult` (the
  lot's `agentId` and `executedAt`, its own status, body, `servedFrom` / `asOf`) and is judged as
  if alone (501, 403, `owner_at_home`…), so the screens' code does not change, nor Conso's `POST
  /api/usage/others` with the relay's month. Writes stay one command each.
- **Older pieces keep working.** An older hub refuses to carry the lot (403), an older relay
  refuses it as off its allow-list: the app sends the lot's reads one by one, and the household's
  reads go alone for 10 minutes before it tries a lot again. A single command's result has no
  `reads`, so an older app is unchanged.

| # | Departure | Why |
|---|---|---|
| 85 | A lot is GET with a body, not POST | The scope rules (relay, hub) are a read's: a view member may refresh in one command, and a lot can never pass for a write. The body is signed (`body_sha256`) like any command's. |
| 86 | One bad read refuses the whole lot | A lot is never half-run because of what it asked; the core never signs one the relay would refuse. |
| 87 | The answers are typed fields of the result (`reads`), not a body to decode | Each answer is signed with the path it answers, and the core hands them over read by read. |

Deploy the hub first, then the relays (`kergui serve`, the phone relay in the app), then the app;
any order works, the app falling back on one command per read.

Tests: `internal/trust/batch_test.go` (reads only, the signature covers each answer),
`internal/agent/batch_test.go` (one command on one session on the F6600P mock, a write or a route
off the list refused before the box, the owner's lot while the relay has yielded, a member's lot
while the owner is home, the delegation rules), `internal/hub/relay/handler/carry_test.go`
(`TestMayCarryBatch`), `mobilecore/batch_test.go` (signing, `VerifyCommandResult` read by read, a
relay core on the mock); jest `readLot.test.ts` (three reads in one window leave as one command, an
old hub or relay, each read judged on its own answer).

### The app waits for a command's result in one request (#153)

The app followed a queued command with `GET router/commands/{id}` every 1.5 s (`pollMs`): on
average 0.75 s between the relay's answer and the app hearing it, and a request every 1.5 s for up
to a minute per command (battery, mobile data). The relay already long-polls for its commands.

- **The hub** (`internal/hub/relay/handler`, `commandStatus`): `GET router/commands/{id}?wait=25`
  holds the request until the relay's result is in or the wait runs out, through
  `Queue.AwaitResult`, the wait `POST router/commands` has always used: in-memory waiters
  (`usecase.Waiters`) wake it the moment `POST /relay/v1/commands/{id}/result` stores the result,
  and a 2 s re-read of the row is the safety net. `wait` is whole seconds (`25`) or a Go duration
  (`25s`, as the relay sends it), capped at the relay's long poll (`domain.LongPollWait`, 25 s);
  `0`, a negative or an unreadable value answer at once, as before. An unknown command is a 404
  without waiting. A phone that hangs up ends the wait (the request's context): no goroutine and no
  waiter stay behind.
- **The explicit signal: `waited: true`** in the answer, only when `wait` was asked and the hub
  held the request (until the result, or the end of the wait, `status` then still `queued` or
  `delivered`). A hub older than #153 ignores `?wait`, answers at once and never sets `waited`.
- **The app** (`mobile/src/features/remote.ts`, `answered`, which follows single commands and the
  lots of #152 alike): after the `POST` (which keeps its own 20 s wait), it asks `?wait=` with
  `LONG_POLL_S` (25), never more than the signed command has left to live, and asks again at once
  while the hub says `waited`. An answer without `waited` (an older hub), or a 502 / 504 from a
  gateway that cuts the long request, sends that command back to the 1.5 s poll, without `wait`.
  The request's own timeout is the wait plus 10 s (`LONG_POLL_GRACE_MS`), above the client's 15 s.
- **The proxy.** The hub's `http.Server` has no `WriteTimeout` (only `ReadHeaderTimeout` 10 s and
  `IdleTimeout` 2 min) and mounts no request-timeout middleware; Dokploy's Traefik answers on
  `hub.kergui.click` with no Cloudflare proxy, and its defaults (read timeout 60 s, no write or
  response-header timeout) already carry the relay's 25 s long poll in production. The app's wait
  is the same 25 s.
- **One hub instance.** The waiters are in memory, like the relay's long poll: a second instance
  would hear a result stored by the first only at the 2 s re-read. The hub runs one replica (the
  WhatsApp session requires it, `docs/hub-production.md`), so there is no `LISTEN/NOTIFY`; it
  would serve the relay's long poll and this one together, if the hub ever ran several.
- **No WebSocket.** Only if the measurement below shows the long poll is not enough.

| # | Departure | Why |
|---|---|---|
| 88 | The signal is a field of the answer (`waited`), not a header | The app's hub client returns the body; a field travels through every proxy and is typed with the rest of the answer. |
| 89 | The app trusts the long poll per command, from the hub's own answer, and remembers nothing | One extra immediate request per command against an older hub, which is gone once the hub is deployed first; nothing to forget when it is. |
| 90 | Several waits on one command hold it together (`Waiters` counts its holders) | The POST's wait and the app's long poll, or two phones, may wait on one command: the first to give up no longer unhooks the others from the result's wake-up (they fell back to the 2 s re-read). |

To measure (an owner action): the delay between « answered by relay » in the relay's log and the
result on the phone, before and after, through the relay away from home.

**Deploy the hub before the app tag.** Any order works (an older app never sends `wait`; a new app
polls an older hub), but the gain comes only with both.

Tests: `internal/hub/relay/usecase/await_test.go` (the result ends the wait at once, the wait
asked for is kept whatever the queue's clock, nothing left behind whether the result comes, the
wait runs out or the phone hangs up, one wait ending does not deafen another),
`internal/hub/relay/handler/wait_test.go` (`callerWait`), `internal/hub/app/relay_integration_test.go`
(`TestRelay_TheAppLongPollsACommand`, Postgres: at once without `wait`, the relay's result ends the
wait, the wait runs out, an unknown command); jest `commandLongPoll.test.ts` (one request per
command, a lot too, the wait capped by the command's life, an older hub polled every 1.5 s, a 504,
the client's own timeout).

### The command's POST waits as long as the hub, and is never posted twice (#157)

The hub holds `POST router/devices/{mac}/block|unblock` and `POST router/commands` up to 20 s
(`usecase.CallerWait`) for the relay's answer; the app's hub client gave up at 15 s. A relay that
answered between 15 and 20 s gave a network error on a command that may well have been applied.

- **The wait.** Those two POSTs wait `HUB_COMMAND_WAIT_S` (20 s) plus `LONG_POLL_GRACE_MS` (10 s),
  as the long poll of #153 does (`mobile/src/licensing/api.ts`). Every other call keeps 15 s.
- **A POST cut after it left is not a failure** (`mobile/src/features/remote.ts`, `carried`, for
  block / unblock, any command of #50 and the lots of #152). The command's id is signed in the core
  before the POST leaves, it is the hub's row id, and the hub stores it with `ON CONFLICT (id) DO
  NOTHING`. On a network error (the phone's own timeout included) or a gateway's 502 / 504, the app
  asks `GET router/commands/{id}?wait=25` with that id and follows it as after any `202`; it never
  posts it again. A `404` means the hub never got it: the POST's own error stands, nothing was
  applied. A 502 / 504 on that long poll sends it to the 1.5 s poll, as in `answered`.
- **The hub does not move.** It already took the client's id and kept a resent one as one row.

Tests: jest `commandPost.test.ts` (a relay answering in 18 s is a success for both POSTs, the POST
still gives up past 30 s, other calls keep 15 s; a block, a write, a lot cut after they left are
followed by the long poll with one POST; a 504 on the POST; a 404: the network error; a refusal is
not looked for).

## Milestones

| | Content |
|---|---|
| **H0** ✅ | This RFC; `cmd/kergui-hub` on the pinned kernel; Postgres compose; strict config; Postgres integration tests (signup → verify → login → tenant → refresh rotation, isolation, rate limit); architecture rule; `hub-ci.yml`. Apple entitlement request (owner action). |
| **H1** ✅ | Mock F6600P; `internal/trust`; agents (QR, tokens, keys); relay (lease, queue, long-poll); `internal/agent`; `kergui serve --hub`; remote devices / block / unblock; audit. Device snapshots pulled forward from H2. |
| **H2** ✅ | Snapshots, hub diff, `Recognise`, grouped alerts; outbox `router.device_first_seen`; Evolution Go + console adapters; `wa.me` opt-in; "1 = block"; push port. |
| **H3** | App: account, household, members, QR pairing with the 6-digit code, delegations, recovery, sealed credentials, Android relay service, iPhone foreground relay, Local Push spike, non-technical French onboarding, demo on mock F6600P. GitHub Actions only. |
| **H4** | Usage charts (`TrafficDelta`), cut / restore Internet, SSID on/off with guards (F6600P SSID writes validated on hardware first). |
| **H5** | Meta Cloud API; image built on GitHub Actions, VPS deploy; store privacy labels (data now collected), CDP declaration; Play foreground-service declaration. |

## Consequences

- The privacy promise of RFC-004 ("data not collected") holds only without a hub account. Store
  listings and the privacy policy change in H5.
- `go.mod` gains the kernel, pgx and golang-migrate. They are linked only into `kergui-hub`.
- Hub tests need Postgres: `make hub-test` (docker) locally, a service container in CI. It covers
  the hub modules and the end-to-end relay path; `internal/trust` and the F6600P mock need no
  database.
