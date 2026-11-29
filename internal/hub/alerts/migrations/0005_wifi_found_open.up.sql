-- « Le Wi-Fi a été ouvert en dehors de Kergui. Le refermer ? » (RFC-007 D4,
-- #132): the household is told once per opening of its reserved Wi-Fi that
-- its relay reports, although the relay's heartbeat repeats it every 20
-- seconds. opened_at is since when the relay's core finds it open.
CREATE TABLE IF NOT EXISTS hub_wifi_found_open (
    tenant_id UUID        NOT NULL,
    opened_at TIMESTAMPTZ NOT NULL,
    sent_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (tenant_id, opened_at)
);
