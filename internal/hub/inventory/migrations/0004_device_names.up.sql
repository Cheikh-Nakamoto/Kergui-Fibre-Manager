-- Issue #141: the household's name for each address, as the relay keeps it
-- (#95) and signs it in its observations. The alerts call a device by that
-- name instead of a guess from its host name. Additive: existing rows start
-- unnamed, and the next snapshot of a relay of #141 fills them in.
ALTER TABLE hub_inventory_macs ADD COLUMN IF NOT EXISTS name TEXT NOT NULL DEFAULT '';
