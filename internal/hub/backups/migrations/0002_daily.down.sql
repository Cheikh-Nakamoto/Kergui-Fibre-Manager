ALTER TABLE hub_backup_versions DROP COLUMN IF EXISTS daily_by;
ALTER TABLE hub_backup_versions DROP COLUMN IF EXISTS daily_at;
ALTER TABLE hub_backups DROP COLUMN IF EXISTS daily_by;
ALTER TABLE hub_backups DROP COLUMN IF EXISTS daily_at;
