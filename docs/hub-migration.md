# Moving Kergui to a new server, with the least downtime

How to move the hub, its database and the website from the current VPS to a
new one so that households barely notice: about **5 minutes** without the hub,
and nothing to change on any phone, relay or provider. The setup itself is in
[`hub-production.md`](hub-production.md); this page is the order of the move.

The short version: build the new server completely while the old one keeps
serving, rehearse on a copy of the data, then switch in one short window:
stop the old hub, copy the database, start the new hub, point the DNS at it.

## What households see during the window

Everything is reached by **domain name** (`hub.kergui.click`, `kergui.click`),
and the new hub keeps the same secrets, so after the switch nothing has to be
reconfigured: no app update, no new login, no relay to re-pair.

| What | During the ~5 min without hub | After |
|---|---|---|
| App at home | works: it talks to the box directly | — |
| Paid features (Basic, Max) | stay unlocked: the entitlement token is checked offline, with a 3-day grace (`mobile/src/licensing/entitlement.ts`) | token refreshed at the next read |
| Remote access through a relay | « hub unreachable » for a few minutes | relays reconnect on their own |
| Alerts (WhatsApp, push) | delayed | sent once the hub is back |
| Payments (NabooPay) | a payment made in the window is not lost: the webhook fails, and the hub asks NabooPay for every pending order when it starts again and credits the paid ones | — |
| Logins | access and refresh tokens stay valid (same `KERGUI_HUB_JWT_SECRET`) | — |
| Back-office, website | unavailable a few minutes; the site keeps answering on the old server until the DNS switch | — |

What would hurt users, and what this plan avoids:

- **Two hubs running at the same time.** The WhatsApp session lives in the
  database: two hubs with it take the number from each other, and two
  databases both taking writes diverge (payments, passes). There is one hub
  at a time, always: the old one is stopped **before** the copy, and is
  never started again.
- **A new secret.** A different `KERGUI_HUB_LICENSING_SIGNING_KEY` makes every
  phone's pass invalid; a different `KERGUI_HUB_JWT_SECRET` logs everyone
  out; a different `KERGUI_HUB_KEY_SEED` breaks « reply 1 to block ». Copy
  them exactly from the saved settings.
- **A TLS gap.** The new server's Traefik cannot get a Let's Encrypt
  certificate before the DNS points to it. Copying the old certificates
  across (step 4) removes the gap.
- **Slow DNS.** The A records have a TTL of 1800 s (30 min) at Spaceship:
  lowered to 60 s the day before, the switch takes a minute instead of half
  an hour.

## Current facts (2026-11-30)

| | |
|---|---|
| Old server | `135.148.239.11`, SSH alias `rbs-server`, Dokploy at `https://dokploy.rbscrewsn.com` |
| DNS | Spaceship (`launch1/launch2.spaceship.net`), A records `hub.kergui.click` and `kergui.click` → `135.148.239.11`, TTL 1800, no Cloudflare proxy |
| Hub database | PostgreSQL 16.16, database `hub`, **26 MB** (dump and restore take seconds) |
| Certificates | `/etc/dokploy/traefik/dynamic/acme.json` (Traefik, Let's Encrypt) |
| Database backups | Dokploy, daily 03:00 UTC, keep 14, destination « Cloudflare R2 - kergui-backups » (bucket `kergui-backups`) |
| Deployment settings | `scripts/ops/dokploy-env-backup.sh` (below) |
| Licensing key file | `/home/rbs/kergui-secrets/licensing-signing.key` on the old server. The hub reads the key from `KERGUI_HUB_LICENSING_SIGNING_KEY` (in the saved settings), but keep this file too (password manager): it is the private key every phone's pass depends on |
| Also on this VPS | the RBS Crew project, its own Postgres and its cron `~/bin/db-backup.sh` with `~/.config/rbs-backup.env` (bucket `rbs-crew-backup`). Not Kergui; to move too, but separately |

## 0. Keep the settings safe (now, and after every change)

```sh
bash scripts/ops/dokploy-env-backup.sh            # local copy, values never printed
bash scripts/ops/dokploy-env-backup.sh --upload   # + encrypted copy in the bucket
```

The local copy is written in `~/.local/share/kergui-deploy-backup/` (folder
700, file 600, `latest.txt` points to the newest). It holds the hub's and the
site's environment and build arguments, their build settings and domains, the
hub database's name, user and password, and the R2 destination's keys.
`--upload` encrypts it with a passphrase you choose (gpg, AES256) and puts
only the encrypted file in `s3://kergui-backups/deploy-config/`. **Keep the
passphrase in a password manager**: without it, the bucket copy cannot be
read. To read it back: `gpg -d kergui-deploy-<date>.txt.gpg > kergui-deploy.txt`.

If the old server is already gone, this file and the latest database backup
in the bucket are all you need: skip to step 1, and in step 6 restore the
bucket's backup instead of a fresh dump.

## 1. The day before: lower the DNS TTL

Spaceship → `kergui.click` → DNS: set the TTL of the A records
`hub.kergui.click` and `kergui.click` (and `www` if present) to **60 s**.
Wait at least the old TTL (30 min) before the switch; a day is comfortable.

## 2. Build the new server (old one still serving)

1. New VPS: firewall open on 22, 80 and 443 only. Install Dokploy.
2. Dokploy → Settings → S3 Destinations: add the R2 destination with the
   saved `S3_*` values.
3. Create the project, then the **PostgreSQL 16** database with the **same**
   name, user and password as in the saved file (`DATABASE_*`). Add its
   daily backup to R2, but **disabled** for now (two servers writing backups
   to the same prefix get confusing).
4. Create the **hub** application exactly as the saved header says (GitHub,
   branch `main`, build type Dockerfile, `deploy/hub/Dockerfile`, context `.`,
   replicas 1, trigger on tag) and paste the saved environment and build
   arguments, with these changes **until the switch**:
   - `KERGUI_HUB_DATABASE_URL`: the new database's Internal Connection URL
     (the host part is the new database's app name; keep `?sslmode=disable`).
   - `KERGUI_HUB_NOTIFIER=console`, `KERGUI_HUB_PUSH_PROVIDER=console`,
     `KERGUI_HUB_NABOOPAY_API_KEY=` (empty), `KERGUI_HUB_NABOOPAY_WEBHOOK_SECRET=`
     (empty). With a copy of the real data, a hub in rehearsal would
     otherwise send WhatsApp messages and push notifications a second time,
     take the WhatsApp number from the live hub, and delete real pending
     NabooPay orders.
   - **Do not** set `autoDeploy`/the GitHub trigger yet, so a tag pushed
     meanwhile only deploys the old server.
5. Create the **site** application the same way, with `KERGUI_HUB_URL`
   pointing at the **new** hub's internal app name
   (`http://<new hub app name>:8090`).
6. Certificates: copy the old Traefik's certificates so the new one serves
   `hub.kergui.click` and `kergui.click` from the first second:

   ```sh
   ssh rbs-server 'sudo cat /etc/dokploy/traefik/dynamic/acme.json' > acme.json
   scp acme.json new-server:/tmp/acme.json && rm acme.json
   ssh new-server 'sudo install -m 600 -o root -g root /tmp/acme.json /etc/dokploy/traefik/dynamic/acme.json && rm /tmp/acme.json && docker restart dokploy-traefik'
   ```

   Then add the domains in Dokploy as on the old server (`hub.kergui.click`
   → port 8090, HTTPS, Let's Encrypt; the site's domains). Traefik renews
   them itself once the DNS points to the new server.

## 3. Rehearse (old one still serving)

1. Restore yesterday's backup (from R2) into the new database
   (`deploy/hub/scripts/restore.sh`, see `hub-production.md` → Backups).
2. Deploy the hub and the site on the new server.
3. Test them **without touching the DNS**, by forcing the address:

   ```sh
   NEW=<new server IP>
   curl -s --resolve hub.kergui.click:443:$NEW https://hub.kergui.click/ready
   curl -s --resolve hub.kergui.click:443:$NEW https://hub.kergui.click/health
   curl -sI --resolve kergui.click:443:$NEW https://kergui.click/
   ```

   For the back-office in a browser, add `<new IP> kergui.click hub.kergui.click`
   to your PC's `/etc/hosts`, sign in, open a household, then **remove the
   line**.
4. Note how long the restore and the start took: that is the window.

## 4. The switch (about 5 minutes)

Pick a quiet time **outside 9h–20h** (renewal reminders go out then) and
not at 03:00 (daily backup). Have the two Dokploy panels, Spaceship and two
terminals open. Beforehand, copy the backup scripts to both servers:
`scp -r deploy/hub/scripts rbs-server:hub-scripts` and the same to the new
one.

| Time | Where | Step |
|---|---|---|
| T−5 | new | hub application → **Stop** (the rehearsal hub). |
| T−5 | new | set the real values: `KERGUI_HUB_NOTIFIER=whatsmeow`, `KERGUI_HUB_PUSH_PROVIDER=expo`, both NabooPay values from the saved file. Do not deploy yet. |
| **T0** | old | hub application → **Stop**. From here the hub is down. |
| T0 | old | final dump: `KERGUI_PG_CONTAINER=$(docker ps -q -f name=kergui-hub-db | head -n1) ~/hub-scripts/backup.sh /tmp/switch` (custom format, checked) |
| T+1 | | copy it: `scp rbs-server:/tmp/switch/<file>.dump new-server:/tmp/` |
| T+2 | new | `KERGUI_PG_CONTAINER=$(docker ps -q -f name=<new db app name> | head -n1) ~/hub-scripts/restore.sh /tmp/<file>.dump` (replaces the rehearsal data; it asks first) |
| T+3 | new | hub application → **Deploy**; wait for `/ready` with `--resolve` (above). |
| T+4 | Spaceship | A records `hub.kergui.click` and `kergui.click` → new IP. |
| T+5 | | checks below. |

Checks, once `curl -s https://hub.kergui.click/health` answers from the new
server (`dig +short hub.kergui.click` shows the new IP):

- `/health` has the expected version, `/ready` is `ok`.
- Back-office: sign in; **WhatsApp** page shows the number connected (the
  session came with the database; if WhatsApp says the device was logged
  out, link it again from that page).
- **Passes et paiements**: the latest payments are there; no pending order
  stuck.
- **Foyers**: relays show a recent « last seen » within a few minutes.
- The site's customer area opens and shows a pass.

Then, on the new server: enable the hub's tag trigger (and the site's
auto-deploy), and enable the database's daily R2 backup.

## 5. After the switch

- **Old server**: leave the hub **stopped** and turn off its GitHub
  trigger / auto-deploy **right away**, for the hub and the site: otherwise
  the next `hub-v*` tag rebuilds and starts the old hub, which would take
  the WhatsApp number back. Disable its database backup schedule. Keep the
  server untouched for 7 days, then delete it.
- Update the ids in the tools: `scripts/ops/dokploy-set.sh` (application
  ids and panel URL), `DOKPLOY_*` for `scripts/ops/dokploy-env-backup.sh`,
  the `rbs-server` SSH alias and `KERGUI_HUB_SSH`/`KERGUI_HUB_CONTAINER` for
  `scripts/ops/hub-admin-password.sh`.
- Run `bash scripts/ops/dokploy-env-backup.sh --upload` again: the new
  server's database URL and ids are now the ones to keep.
- After a week without problems, set the DNS TTL back to 1800 s.

Nothing to change elsewhere: the NabooPay webhook, the GitHub variable
`KERGUI_HUB_URL`, the release workflow, the apps and the relays all use the
domain names.

## Rollback

- **Before the DNS switch** (new hub does not start): stop the new hub, start
  the old one again. Nothing was written since T0, so no data is lost.
- **After the DNS switch**, if the new server must be abandoned: stop the new
  hub, dump its database, restore that dump on the old server, start the old
  hub, point the DNS back. Do it the same way as the switch, in that order,
  so there is never more than one hub running.

## Routine version deploys (same server)

A new `hub-v*` tag is not a move: Dokploy builds the image first while the
old hub keeps serving, then replaces the container (one replica,
stop-first). Households lose the hub for the time the new container takes
to start and migrate, usually a few seconds to under a minute. To keep that
invisible:

- push the tag outside 9h–20h when the change is large or adds a migration;
- take a manual backup first when it adds a migration
  (`hub-production.md` → Rollback);
- never switch the update order to `start-first` and never raise the
  replicas to 2 to "avoid downtime": two hubs fight over the WhatsApp session.
