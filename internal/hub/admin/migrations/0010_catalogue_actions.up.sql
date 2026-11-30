-- The passes' catalogue edited from the back-office (issue #162) goes to the
-- action log: the pass, its price, days and « en vente » before and after,
-- and the reason, in the metadata.
ALTER TYPE audit_action ADD VALUE IF NOT EXISTS 'CATALOGUE_PASS_EDITED';
