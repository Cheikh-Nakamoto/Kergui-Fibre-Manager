#!/usr/bin/env bash
# Saves everything needed to rebuild Kergui's Dokploy setup on a new VPS:
# the hub's and the site's environment and build arguments, their build
# settings and domains, the hub database's credentials and backup schedule,
# and the S3 (Cloudflare R2) destination the database backups go to.
#
#   bash scripts/ops/dokploy-env-backup.sh            plain copy, local only
#   bash scripts/ops/dokploy-env-backup.sh --upload   + gpg-encrypted copy
#                                                     sent to the R2 bucket
#
# The file holds every production secret (licensing signing key, NabooPay,
# database, JWT...). It is written outside the repository, in
# ${KERGUI_DEPLOY_BACKUP_DIR:-~/.local/share/kergui-deploy-backup}, folder
# 700, file 600, and its values are never printed. Only an encrypted copy
# ever leaves the machine: --upload asks for a passphrase (gpg, AES256) and
# sends the .gpg file to s3://<bucket>/deploy-config/. Keep the passphrase in
# a password manager: without it the bucket copy is useless.
#
# Restore: gpg -d kergui-deploy-<date>.txt.gpg > kergui-deploy.txt, then
# docs/hub-production.md, « Human steps », with these values.
#
# Rerun after every change in Dokploy (scripts/ops/dokploy-set.sh).
set -euo pipefail
umask 077

# Overridable after a move to a new server (docs/hub-migration.md): the
# panel's URL and the ids of the new Dokploy objects change.
api="${DOKPLOY_API:-https://dokploy.rbscrewsn.com/api}"
key_file="${DOKPLOY_API_KEY_FILE:-$HOME/.config/dokploy-api-key}"
dir="${KERGUI_DEPLOY_BACKUP_DIR:-$HOME/.local/share/kergui-deploy-backup}"
hub_app="${DOKPLOY_HUB_APP:-rVA7bfH3BydSumPKVsnz3}"
site_app="${DOKPLOY_SITE_APP:-PBPOwB6F9NHVmBabqOvLv}"
hub_db="${DOKPLOY_HUB_DB:-OfTw9Xioe1yFVaUBKW1XP}"
dest_name="${DOKPLOY_BACKUP_DEST:-Cloudflare R2 - kergui-backups}"

die() { echo "dokploy-env-backup: $*" >&2; exit 1; }
upload=0
case "${1:-}" in
  "") ;;
  --upload) upload=1 ;;
  *) die "usage: $0 [--upload]" ;;
esac
[[ -r "$key_file" ]] || die "no Dokploy API key at $key_file"
command -v jq >/dev/null || die "jq is required"

api_key="$(tr -d '\n' <"$key_file")"
get() { curl -fsS -m 30 -H "x-api-key: $api_key" "$api/$1"; }

hub="$(get "application.one?applicationId=$hub_app")"
site="$(get "application.one?applicationId=$site_app")"
db="$(get "postgres.one?postgresId=$hub_db")"
dest="$(get destination.all | jq --arg n "$dest_name" '[.[] | select(.name == $n)][0] // empty')"
[[ -n "$dest" ]] || die "destination '$dest_name' not found in Dokploy"

mkdir -p "$dir"
chmod 700 "$dir"
stamp="$(date +%Y%m%d-%H%M%S)"
out="$dir/kergui-deploy-$stamp.txt"

app_section() { # $1 title, $2 json
  jq -r --arg t "$1" '
    "## \($t)",
    "# Dokploy name: \(.name) / app name (docker service): \(.appName)",
    "# source: \(.sourceType) \(.owner // "")/\(.repository // "") branch \(.branch // "")",
    "# trigger: \(.triggerType // "") / autoDeploy: \(.autoDeploy)",
    "# build: \(.buildType) dockerfile=\(.dockerfile // "") context=\(.dockerContextPath // "") buildPath=\(.buildPath // "")",
    "# replicas: \(.replicas)",
    "# domains: \([.domains[]? | "\(.host) path=\(.path) port=\(.port) https=\(.https) cert=\(.certificateType)"] | join(" ; "))",
    "",
    "### Environment",
    (.env // ""),
    "",
    "### Build-time arguments",
    (.buildArgs // ""),
    "",
    "### Build secrets",
    (.buildSecrets // ""),
    ""' <<<"$2"
}

{
  echo "# Kergui: Dokploy deployment settings, saved $(date -Iseconds)"
  echo "# SECRET: every production key. Never commit, never share in clear."
  echo "# Rebuild: docs/hub-production.md, « Human steps »."
  echo
  app_section "Hub (hub.kergui.click)" "$hub"
  app_section "Site (kergui.click)" "$site"
  jq -r '
    "## Hub database (PostgreSQL)",
    "# Dokploy name: \(.name) / app name: \(.appName) / image: \(.dockerImage)",
    "DATABASE_NAME=\(.databaseName)",
    "DATABASE_USER=\(.databaseUser)",
    "DATABASE_PASSWORD=\(.databasePassword)",
    "# backups: \([.backups[]? | "\(.schedule) keep=\(.keepLatestCount) enabled=\(.enabled) prefix=\(.prefix // "")"] | join(" ; "))",
    ""' <<<"$db"
  jq -r '
    "## Database backup destination (S3)",
    "# Dokploy name: \(.name) / provider: \(.provider)",
    "S3_ENDPOINT=\(.endpoint)",
    "S3_REGION=\(.region)",
    "S3_BUCKET=\(.bucket)",
    "S3_ACCESS_KEY=\(.accessKey)",
    "S3_SECRET_KEY=\(.secretAccessKey)",
    ""' <<<"$dest"
} >"$out"
chmod 600 "$out"
ln -sfn "$(basename "$out")" "$dir/latest.txt"

echo "dokploy-env-backup: saved $out (values not shown)"
grep -cE '^[A-Z][A-Z0-9_]*=' "$out" | xargs -I{} echo "dokploy-env-backup: {} variables"

[[ $upload -eq 1 ]] || exit 0

command -v gpg >/dev/null || die "gpg is required for --upload"
enc="$out.gpg"
echo "dokploy-env-backup: choose the passphrase that protects the bucket copy"
gpg --quiet --symmetric --cipher-algo AES256 --output "$enc" "$out"
chmod 600 "$enc"

endpoint="$(jq -r '.endpoint | rtrimstr("/")' <<<"$dest")"
bucket="$(jq -r .bucket <<<"$dest")"
region="$(jq -r '.region // "auto" | if . == "" then "auto" else . end' <<<"$dest")"
object="deploy-config/$(basename "$enc")"
# The credentials go to curl on stdin (-K -), never on its command line.
jq -r '"user = \"\(.accessKey):\(.secretAccessKey)\""' <<<"$dest" |
  curl -fsS -m 60 -K - --aws-sigv4 "aws:amz:$region:s3" \
    -H 'content-type: application/octet-stream' \
    -T "$enc" "$endpoint/$bucket/$object" -o /dev/null
echo "dokploy-env-backup: encrypted copy sent to s3://$bucket/$object"
