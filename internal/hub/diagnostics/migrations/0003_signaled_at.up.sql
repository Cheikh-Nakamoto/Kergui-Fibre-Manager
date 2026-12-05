-- When the admins last heard of a group (issue #176): a new group or a
-- regression is told to them on WhatsApp at most once in 24 hours. Set in
-- the transaction that counts the report, under the group's row lock, so
-- two phones at once raise one signal.
ALTER TABLE hub_error_groups ADD COLUMN IF NOT EXISTS signaled_at TIMESTAMPTZ;
