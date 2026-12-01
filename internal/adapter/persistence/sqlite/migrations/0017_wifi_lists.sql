-- The reserved Wi-Fi, network by network (#160).
-- lists: the devices the household chose for each reserved network, JSON
-- {"<ap>": ["<mac>", …]}, '' when it never chose (every approved device).
-- pending: JSON {"<ap>": ["<mac>", …]}, the networks a reservation was
-- writing when it could not be undone, with what each listed before; the
-- next try takes off what Kergui left there.
ALTER TABLE wifi_lock ADD COLUMN lists TEXT NOT NULL DEFAULT '';
ALTER TABLE wifi_lock ADD COLUMN pending TEXT NOT NULL DEFAULT '';

-- On which Wi-Fi networks (broadcast names) each device was seen, kept as
-- the device list is saved: the reservation checks by default, on each
-- network, the devices seen on it (#160).
CREATE TABLE IF NOT EXISTS device_networks (
    router_id TEXT NOT NULL,
    mac       TEXT NOT NULL,
    ssid      TEXT NOT NULL,
    last_seen INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (router_id, mac, ssid)
);
