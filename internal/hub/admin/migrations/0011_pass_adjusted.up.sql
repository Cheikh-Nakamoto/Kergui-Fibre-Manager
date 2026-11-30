-- A running pass corrected from a household's page (issue #163: its end,
-- its tier, or a stop) goes to the action log: the pass before and after,
-- and the reason, in the metadata.
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'PASS_ADJUSTED_BY_ADMIN';
