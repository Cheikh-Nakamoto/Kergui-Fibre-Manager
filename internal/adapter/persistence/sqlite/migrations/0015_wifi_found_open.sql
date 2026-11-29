-- When the reserved Wi-Fi was found open outside Kergui (#132, RFC-007 D4):
-- the household is told once per opening, and auto-reject runs meanwhile.
-- Unix seconds, 0 for none.
ALTER TABLE wifi_lock ADD COLUMN found_open INTEGER NOT NULL DEFAULT 0;
