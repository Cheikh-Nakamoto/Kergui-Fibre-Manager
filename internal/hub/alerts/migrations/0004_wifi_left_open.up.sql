-- « Votre Wi-Fi est resté ouvert » (RFC-007 D9, #109): the household is told
-- once per add window its relay reports open 10 minutes past the deadline,
-- although the relay's heartbeat repeats it every 20 seconds.
CREATE TABLE IF NOT EXISTS hub_wifi_left_open (
    tenant_id    UUID        NOT NULL,
    window_until TIMESTAMPTZ NOT NULL,
    sent_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, window_until)
);
