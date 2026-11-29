-- What the other Kergui cores measured on the same box (#149): the relay's
-- answer the owner's phone read through the hub, the hub's backup (every
-- core's days, merged). Kept apart from what this core measured (usage,
-- usage_daily), which only its own samples add to: the Conso tab merges the
-- two by the hub's rule (domain.MergeUsage), so a figure that came back from
-- elsewhere is never added to again. Each row keeps the largest figure seen.
CREATE TABLE IF NOT EXISTS usage_others (
    router_id TEXT NOT NULL,
    mac       TEXT NOT NULL,
    period    TEXT NOT NULL,
    bytes     INTEGER NOT NULL DEFAULT 0,
    sent      INTEGER NOT NULL DEFAULT 0,
    received  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (router_id, mac, period)
);

CREATE TABLE IF NOT EXISTS usage_daily_others (
    router_id TEXT NOT NULL,
    mac       TEXT NOT NULL,
    day       TEXT NOT NULL,
    bytes     INTEGER NOT NULL DEFAULT 0,
    sent      INTEGER NOT NULL DEFAULT 0,
    received  INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (router_id, mac, day)
);
