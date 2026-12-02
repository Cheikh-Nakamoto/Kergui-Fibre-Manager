-- The waiting pass's two gestures (issue #166 follow-up): a pass granted
-- ahead of a box's arrival and later withdrawn from the Passes page, and
-- one that finally got bound to a box.
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'WAITING_PASS_CANCELLED';
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'WAITING_PASS_BOUND';
