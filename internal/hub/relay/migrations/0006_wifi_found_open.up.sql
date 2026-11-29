-- Since when the relay's core finds the household's reserved Wi-Fi opened
-- outside Kergui (RFC-007 D4, #132), NULL when not. The hub tells the
-- household from it, and lets WhatsApp « Le refermer » reach the relay.
ALTER TABLE hub_relay_presence ADD COLUMN IF NOT EXISTS wifi_found_open TIMESTAMPTZ;
