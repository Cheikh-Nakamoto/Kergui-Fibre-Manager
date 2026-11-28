-- The reserved Wi-Fi as a relay's last heartbeat said it (RFC-007 D9, #109):
-- closed, open, window (an add window the owner signed whose networks the box
-- still leaves open), or '' for a box without it; and that window's deadline.
-- The hub words WhatsApp « OK » and « Votre Wi-Fi est resté ouvert » from it.
ALTER TABLE hub_relay_presence ADD COLUMN IF NOT EXISTS wifi_lock TEXT NOT NULL DEFAULT '';
ALTER TABLE hub_relay_presence ADD COLUMN IF NOT EXISTS wifi_lock_until TIMESTAMPTZ;
