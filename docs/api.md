# REST API reference

Started by `kergui serve` (default `127.0.0.1:8080`). The server also serves the
web dashboard at `/`. It is configured with a single target router (`--router`,
`--adapter`); credentials come from the encrypted vault (set via `login` or
`POST /api/login`) and are **never returned** to clients.

Base path: `/api`. Bodies and responses are JSON.

## Endpoints

| Method & path | Body | Success | Notes |
|---|---|---|---|
| `GET /api/health` | — | `{status,version,router,adapter}` | Liveness + configured target |
| `GET /api/discover` | — | `RouterInfo` | Non-destructive fingerprint |
| `GET /api/devices` | — | `DeviceView[]` | Uses stored credentials. Reads the devices; afterwards, once a day, purges the stale rules kergui wrote (RFC-007 D6), and at most every 5 min switches the box's MAC filter back on, in blocklist mode (`Discard`), when it is off while a rule kergui wrote is on the box (#115, journal « Kergui a rallumé les blocages de la box »). Neither ever fails the list |
| `GET /api/inspect` | — | `InspectReport` | Protocol diagnostic |
| `POST /api/login` | `{username,password,test?}` | `{status,stored,adapter,router_id}` | `test:true` only checks; never echoes the password. `409 password_change_required` when a new box demands a new admin password: nothing is stored |
| `POST /api/box/first-password` | `{username,password,newPassword}` | `{status,stored,adapter,router_id}` | After `409 password_change_required`: sets `newPassword` on the box (same username), signs in with it and stores it (never the label password). `400 weak_password` before the box is asked (≥ 8 chars, a lower-case letter, an upper-case letter, a digit, printable ASCII); `422 password_rejected` with the box's message; `400` when the box does not ask. See [routers/zte-f6600p.md](routers/zte-f6600p.md) |
| `PATCH /api/devices/{mac}` | `{custom_name}` | `{mac,custom_name}` | Local rename, stamped with the time of the edit (`LabelAt` in `GET /api/devices`) |
| `GET /api/labels` | — | `{labels:[{mac,name,notes,at}]}` | The household's names and notes, with when each was set (#95). Never touches the box |
| `POST /api/labels` | `{labels:[{mac,name?,notes?,at}]}` | `{changed:[mac]}` | Labels made elsewhere (the owner's phone, the relay): each one replaces the stored label only if its `at` is later (last write wins); a missing `name`/`notes` is left as is; an unknown device is added offline. `400` for an unknown field, a bad MAC, a missing `at`, more than 2000 labels or a text over 500 characters. On the relay's allow-list (owner or control delegation) |
| `POST /api/devices/{mac}/block` | `{cut_wifi?}` | `{mac,status:"blocked",cut_wifi}` | Write; gated by `WriteReady` (UNVERIFIED on hardware). `cut_wifi:true` (« Le déconnecter aussi du Wi-Fi », Basic) also refuses it at the Wi-Fi and keeps the flag; while the Wi-Fi is reserved a block also takes the device off the allow list (RFC-007 D5) |
| `POST /api/devices/{mac}/unblock` | — | `{mac,status:"unblocked"}` | Write; gated by `WriteReady` (UNVERIFIED on hardware) |
| `GET /api/wifi/ssids` | — | `WiFiSSID[]` | Every Wi-Fi network of the router, enabled or not |
| `PATCH /api/wifi/ssids/{id}` | `{enabled?,name?,password?,hidden?}` | `WiFiSSID` | Switch a network on/off, rename it, set its WPA password; `400` for a locked network or the last enabled one |
| `GET /api/wifi/lock` | — | `WiFiLockStatus` | The reserved Wi-Fi (RFC-007): the box's state and the household's intent. A read; an add window past its deadline is closed again first |
| `POST /api/wifi/lock/close` | `{preview?,visitor_aps?,visitors_closed?}` | `WiFiLockPreview` (`closed:true`) | « Réserver mon Wi-Fi à la maison », Max (`wifi_lock`); `preview:true` writes nothing and is free. `409 self_lockout` (reason `allow_list`) before any write when neither this device nor a relay would be left in; `409 access_list_full` (« liste pleine ») with `{kind,limit,used}`. Through the relay, `409 relay_unknown` while the relay does not know its own address. `501` on `kergui serve`, which keeps no approvals (below) |
| `POST /api/wifi/lock/open` | — | `{open:true,restoring:[mac]}` | « Rouvrir avec le mot de passe », free even with a lapsed pass (`wifi_unlock`); the refusals of the devices « déconnectés du Wi-Fi » are written back in the background (`restoring`) |
| `POST /api/wifi/lock/window` | `{action:"open"\|"extend"\|"close"}` | `{action,window}` | The add window: open (5 min) and extend (« Encore 5 min », 15 min in all) need Max; close (« Refermer maintenant ») is free |
| `POST /api/wifi/lock/admit` · `withdraw` · `reclose` | `{mac}` · `{mac}` · `{aps}` | `{mac,admitted}` · `{mac,withdrawn}` · `{reclosed}` | The relay's own calls (#109): one address added to or taken off the allow list, every other rule kept; the signed window's networks closed again at its deadline. Never on the relay's allow-list |
| `POST /api/wifi/lock/adopt` · `reserve-again` | `{reserved,household_aps,visitor_aps,visitors_closed,since}` · — | `{adopted}` · `{reserved}` | The relay's own calls (#132): the household's wish the owner signed, kept beside the core's own intent for the « found open » watch, the later one deciding (the box is not written); « REFERMER » from WhatsApp, a reserved Wi-Fi found open back to Allow with the box's rules (`reserved:false`: not found open). Never on the relay's allow-list |

The reserved Wi-Fi routes are served by the phone's core, a phone relay and `kergui serve` (a PC
relay, #142), with one difference: `kergui serve` keeps none of the household's approvals (#58,
the hub's), so it never builds the allow list itself. On it `POST /api/wifi/lock/close`, the
preview included, answers `501` (« reserve it from the app »): the list would hold the PC alone.
Everything else works as on the phone relay: the state, the window the owner signed closed again
at its deadline (`reclose`, the PC first in the list), WhatsApp « OK » during it (`admit`), « 1 »
(`withdraw`), the household's wish and « REFERMER » (`adopt`, `reserve-again`), « Rouvrir ». The
PC is always in the list and never cut: its address is `--relay-ip`, else the one it routes the
box through. Through the relay the writes still wait for the box model's `wifi_lock_write` to be
validated (`501 unverified`, #96).

### The phone's core only

Served by `mobilecore` on top of the routes above (the app, the phone relay), not by `kergui serve`.

| Method & path | Body | Success | Notes |
|---|---|---|---|
| `GET /api/home` | — | `{parts:{"/api/devices":{status,body},…}}` | A screen's reads in one call (#154): `/api/devices`, `/api/blocked`, `/api/wifi/blocked`, `/api/wifi/lock`, `/api/wifi/ssids`, each `{status, body}` as the route alone answers it (the core's marks on the devices included), in one pass over the box: a page of the box read for one part serves the others, however long the box takes. Always `200`; a part may be `501`, `502`… A box found gone answers the parts after it at once (`502`). Not the consumption sample (#155). The app asks it at the first display and on a pull-to-refresh; the routes stay for the reads that follow. Not on the relay's allow-list (the relay's lots, #152) |
| `GET /api/approvals` | — | `{macs,unsynced}` | The devices the household authorised on this box (« Autorisé », #58) |
| `PUT /api/approvals/{mac}` · `DELETE` | — | `{mac,approved}` | « Autoriser » / « À vérifier »; while the Wi-Fi is reserved they write the allow list (Autoriser free, « À vérifier » Basic); never « À vérifier » on this phone then (`409 self_lockout`) |
| `PUT /api/approvals` | `{macs}` | `{macs,unsynced}` | The hub's list replaces this one, all synced |
| `GET` · `PUT /api/relay-devices` | — · `{macs}` | `{macs}` | The household's relays on this box, always in the allow list |
| `GET` · `PUT /api/owner-devices` | — · `{macs,tenantId?}` | `{macs}` | The owner’s phones as the hub lists them (for the box, or a household with `tenantId`), always in the allow list |
| `GET /api/export` | — | `{archive,name,boxId}` | The household's backup, a zip in base64: `appareils.csv` (with `autorise`, `deconnecte_wifi`), `conso.csv`, `conso_jour.csv` (each device's consumption day by day: `mac, jour, octets, envoyes, recus`, #139), and `wifi.csv` once the Wi-Fi was ever reserved (RFC-007 D10). Never the box's password |
| `POST /api/usage/others` | `{usage}` or `{archive}` | `{months,days}` | What another Kergui measured on this box (#149): the relay's answer to `GET /api/usage` read through the hub (its `days` included), or the hub's backup of the box (its consumption only, nothing else is applied). Kept apart from this phone's own figures, each month and day its larger figure; `GET /api/usage` then merges the two day by day (`domain.MergeUsage`, the hub's rule) and adds `days`, `split_since` (the first day `sent`/`received` cover, when they cover less than `bytes`) and `others` (another core's figures count). Never writes the box. `400 bad_backup` |
| `POST /api/import` | `{archive}` | `{devices,named,usage,days,approved,wifi_reserved}` | Applies a backup to this box: names and notes win, its consumption is kept as another core's (#149: `GET /api/usage` shows per day the larger figure, the month at least the sum of its days, never added to by this phone's samples), the devices marked authorised (or named, in a backup that does not say) are authorised, the « déconnecté du Wi-Fi » flags set, the reservation taken when later than this phone's. **Never writes the box**: `wifi_reserved:true` means the backup says reserved; if the box is open, `GET /api/wifi/lock` says `found_open`. `400 bad_backup` |

The phone's core keeps each page it reads from the box for 4 s (#154): two reads of the same page
this close are one, whoever asks (the app, the Android watch service, the phone relay: one core).
Any write through the core (a block, a Wi-Fi refusal, a network changed, the reserved Wi-Fi, the
MAC filter, the first password) reads the box itself and drops every page; so does a new login. It
keeps the box's own pages, never the names, approvals or marks, which come from the core's
database each time. The model at the box's address is asked once a minute, not before each use
case. `kergui serve` and the PC relay keep no pages: they read the box every time, as before. Each
call's journal line says what it cost the box: `HTTP GET /api/devices -> 200 (1.2s, 5 box requests)`.

## Through the hub: one command's result

Away from home the app reaches these routes through the hub and the household's relay
([RFC-005](rfcs/RFC-005-semi-distributed-hub.md)): it posts a command the owner's key signed
(`POST /api/v1/tenants/{tenantId}/router/commands`, which waits up to 20 s for the relay, then
answers `202 {commandId,status}`), and follows it on the hub. The app's POST waits 20 s plus a 10 s
margin; a POST cut after it left is looked for by its signed id on the long poll below, never posted
twice (#157):

| Method & path | Success | Notes |
|---|---|---|
| `GET /api/v1/tenants/{tenantId}/router/commands/{id}` | `{commandId,status,result?}` | At once. `status`: `queued`, `delivered`, `done` (with the relay's signed `result`) or `expired` |
| `GET …/router/commands/{id}?wait=25` | `{commandId,status,result?,waited:true}` | The app's long poll (#153): the hub holds the request until the relay's result is in or the wait runs out, then answers the command as it stands. `wait` in whole seconds (`25`) or a Go duration (`25s`), at most 25 s; `0` or unreadable: at once, without `waited`. **`waited: true` is the signal** that the hub waited: a hub older than #153 ignores `wait`, answers at once without it, and the app then polls every 1.5 s. `404` for an unknown command, without waiting |

## Status codes

| Code | When |
|---|---|
| `200` | success |
| `400` | invalid MAC or JSON body |
| `401` | authentication failed / session expired (run `login` first) |
| `409` | the box demands a new admin password (`code: password_change_required`) |
| `404` | device not found in the inventory |
| `422` | router model not identified (pass `--adapter`) / unsupported firmware / the box refused the new password (`code: password_rejected`) |
| `501` | operation not implemented for this model yet (e.g. a write path not wired/verified) |
| `502` | router unreachable |
| `500` | unexpected error |

Error bodies: `{"error":"<message>"}`, plus a stable `"code"` for the errors the
app answers with a screen of its own: `not_entitled` (403), `auth_failed` (401),
`password_change_required` (409), `weak_password` (400), `password_rejected` (422).

## Object shapes

`RouterInfo`: `BaseURL, Vendor, Model, Firmware, HardwareVer, HTTPServer, Title,
AdapterID, Confidence, Reachable, DiscoveredAt`.

`DeviceView` (a device plus inventory metadata): `ID, MAC, IP, Hostname,
CustomName, Vendor, SSID, FirstSeen, LastSeen, Connected, Blocked, RouterID,
Notes, NewlySeen`. `MAC` is canonical lowercase (`aa:bb:cc:dd:ee:ff`); `IP` is a
string (empty if none).

`WiFiSSID`: `id` (e.g. `DEV.WIFI.AP3`), `alias` (`SSID3`), `band` (`2.4GHz`/`5GHz`),
`name`, `enabled`, `hidden`, `security` (e.g. `WPA2/WPA3-SAE`), `locked` (why the
router refuses changes, e.g. the 5 GHz twin under band steering; absent otherwise).
The password is write-only: it is never returned.

`InspectReport`: `Info (RouterInfo), Meta (adapter + endpoint table with per-row
Verified flags), AuthOK, DeviceCount, AccessRuleCount, Warnings[]`.

`WiFiLockStatus`: `state` (`open`, `closed`, `window`, `busy`: what the button shows),
`aps[] {id,band,name,mode,visitors}`, `household_aps`, `visitor_aps`, `visitors_closed`,
`window {until,minutes_left,can_extend}`, `allowed`, `places`, `places_known`, `found_open`
(reserved by the household, open on the box without a window nor a Kergui action: kergui never
closes it by itself, the app asks « Le refermer ? », auto-reject runs meanwhile; #132),
`found_open_since` (when the core first saw it so, `""` otherwise),
`intended` (the household reserved it), `since`, `cut` (the devices « déconnectés du Wi-Fi »).

`WiFiLockPreview`: `household_aps`, `visitor_aps`, `closed_aps`, `visitors_closed`, `devices`
(authorised), `always` (this device, the relays, the owner's phones), `relays`, `self`,
`self_private` (this phone's address may change), `places`, `places_known`, `full`, `closed`.

## Examples

```sh
curl -s http://127.0.0.1:8080/api/health
curl -s http://127.0.0.1:8080/api/devices | jq '.[] | {name:.CustomName, mac:.MAC, blocked:.Blocked}'

# turn on a second Wi-Fi network with its own name and password
curl -s -X PATCH http://127.0.0.1:8080/api/wifi/ssids/DEV.WIFI.AP3 \
  -d '{"enabled":true,"name":"Kergui-Clients","password":"********"}'

# store credentials (stays server-side, encrypted)
curl -s -X POST http://127.0.0.1:8080/api/login \
  -d '{"username":"admin","password":"***"}'

# rename locally
curl -s -X PATCH http://127.0.0.1:8080/api/devices/aa:bb:cc:dd:ee:ff \
  -d '{"custom_name":"Téléphone Maman"}'

# block (200 once logged in; 501 if the model's write path is not wired)
curl -s -X POST http://127.0.0.1:8080/api/devices/aa:bb:cc:dd:ee:ff/block
```
