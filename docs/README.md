# Documentation index

Kergui Fibre Manager — a source-available, local administration overlay for the
routers Orange Sénégal ships (ZTE ZXHN F660 "Fiberbox", F680, Funbox). It does
not replace firmware; it sits above the router's `192.168.1.1` web interface and
gives a much simpler way to see connected devices and manage MAC-based block /
allow rules, from **both** a web dashboard and a CLI, over one shared core.

## Start here
- [Contributing](../CONTRIBUTING.md) — the ways in, the checks to run, and what
  must never be committed.
- [Getting started](getting-started.md) — install, build, try without a router,
  connect to your own router, and the validation loop.
- [CLI reference](cli.md) — every command, flag, environment variable, exit code,
  with examples.
- [Web dashboard](web-dashboard.md) — what `kergui serve` serves, and where the
  dashboard assets live.
- [REST API reference](api.md) — every endpoint, request/response shape, and
  status codes, with `curl` examples.
- [Configuration & security](configuration.md) — flags vs. env, where data is
  stored, how credentials are encrypted, and the TLS/proxy behaviour.
- [Hub in production](hub-production.md) — Dokploy: environment variables,
  deploy by `hub-v*` tag, rollback, backups and restore test, WhatsApp
  linking, key rotation, human steps.
- [Moving to a new server](hub-migration.md) — saving the deployment
  settings, then moving the hub, its database and the site to a new VPS in
  a ~5 minute window, without touching phones, relays or providers.
- [Rotating the entitlement signing key](licensing-key-rotation.md) — the
  hub's key rotation runbook: next, active, retiring, revoked.
- [Licence, en clair](licence.md) — ce que la BSL 1.1 autorise chez soi, ce
  qui demande un accord commercial, et la bascule vers Apache-2.0.

## Plan & design
- [Roadmap](ROADMAP.md) — what is done and what is next.
- [Architecture overview](architecture/overview.md) — the Clean Architecture
  layering, the Dependency Rule, and how to add a router adapter.
- [RFC-001: router adapter architecture](rfcs/RFC-001-router-adapter.md) — the
  decision record for the core.
- [RFC-002: parental control / web filtering](rfcs/RFC-002-parental-control.md) —
  the plan for the next feature (proposed).

## Mobile app
- [RFC-004: stand-alone mobile app (v1)](rfcs/RFC-004-standalone-mobile-app.md) —
  the Go core inside the app, no server, paid on both stores (accepted).
- [RFC-005: semi-distributed hub (v2)](rfcs/RFC-005-semi-distributed-hub.md) —
  central hub on the agile-factory kernel, relays on the home Wi-Fi, owner keys,
  WhatsApp alerts (accepted, H0 done).
- [RFC-006: freemium app with Pro subscriptions](rfcs/RFC-006-freemium-subscriptions.md) —
  free install, Basic / Max passes paid outside the app, hub-signed entitlement
  tokens, auto-reject after 15 min (proposed).
- [RFC-003: mobile hub (v2, first design)](rfcs/RFC-003-mobile-app.md) —
  server-on-the-LAN version, Google Play research (superseded by RFC-005).
- [Mobile overview](mobile/README.md) — development guide, signing and CI,
  store checklist, milestones.

## Device recognition
- [docs/recognition/](recognition/) — ZTE F6600P data audit and the
  privacy-respecting recognition that keeps one logical identity per device
  across MAC/IP changes (scenarios, algorithm and its limits, ranked
  recommendations).

## Router protocols
- [Protocol research](routers/research.md) — every endpoint, per model, marked
  VERIFIED / UNVERIFIED with its source.
- [docs/routers/](routers/) — per-model reference (F660, F680, Funbox).
- [Reverse-engineering guide](reverse-engineering/README.md) — how to capture
  your own router's requests legitimately and contribute a validated adapter.

## The honesty contract (read this)
Every router endpoint in this project is a **documented hypothesis** until it is
confirmed on real hardware. The code was first developed without access to a real
router, so:

- `kergui inspect` and the dashboard surface endpoints as **`UNVERIFIED`**.
- **Write operations** (`block` / `unblock`) are implemented and gated by
  `WriteReady`; a model whose write path has not been wired returns
  `ErrNotImplemented` / HTTP `501`. Writes are verified by rereading the ACL.
- The project only performs **legitimate administration of a router you own** —
  it never bypasses authentication or exploits a vulnerability.

Confirming endpoints on your device turns `UNVERIFIED` into verified and unlocks
writes — see the [reverse-engineering guide](reverse-engineering/README.md).
