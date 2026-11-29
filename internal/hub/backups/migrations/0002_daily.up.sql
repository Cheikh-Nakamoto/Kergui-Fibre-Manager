-- Issue #139: when the box's last daily backup of the consumption came (a
-- backup that carries each device's days, conso_jour.csv) and the kind of its
-- sender ('relay' or 'phone'). Nullable and additive: a backup sent before,
-- or by an older relay or app, has none, and an older hub ignores them.
ALTER TABLE hub_backups ADD COLUMN IF NOT EXISTS daily_at TIMESTAMPTZ;
ALTER TABLE hub_backups ADD COLUMN IF NOT EXISTS daily_by TEXT;
ALTER TABLE hub_backup_versions ADD COLUMN IF NOT EXISTS daily_at TIMESTAMPTZ;
ALTER TABLE hub_backup_versions ADD COLUMN IF NOT EXISTS daily_by TEXT;
