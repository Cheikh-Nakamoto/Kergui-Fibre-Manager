-- The app error groups' actions (issue #174), kept in the admin audit: an
-- admin's status, title or note set from the « Erreurs » page, and a fixed
-- group sent back to new by a report of its fixed build or a later one,
-- which nobody made.
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'ERROR_GROUP_STATUS_SET';
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'ERROR_GROUP_REGRESSED';
