-- The passes' catalogue in the base (issue #162): the price, the days and
-- « en vente » of each pass are edited from the back-office, without a
-- redeploy. The six codes, their tier and their term never change. The rows
-- are the RFC-006 list the hub sold until now (domain.DefaultCatalogue), so
-- nothing changes until someone edits it. updated_at and updated_by (the
-- back-office user, no foreign key: the row outlives the account) are NULL
-- until the first edit.
CREATE TABLE IF NOT EXISTS hub_licensing_passes (
    code       TEXT        PRIMARY KEY,
    position   SMALLINT    NOT NULL,
    tier       TEXT        NOT NULL CHECK (tier IN ('basic', 'max')),
    term       TEXT        NOT NULL CHECK (term IN ('1m', '3m', '12m')),
    days       INT         NOT NULL CHECK (days BETWEEN 1 AND 730),
    price_xof  BIGINT      NOT NULL CHECK (price_xof BETWEEN 100 AND 1000000),
    on_sale    BOOLEAN     NOT NULL DEFAULT true,
    updated_at TIMESTAMPTZ,
    updated_by UUID,
    UNIQUE (tier, term)
);

INSERT INTO hub_licensing_passes (code, position, tier, term, days, price_xof) VALUES
    ('basic_1m',  1, 'basic', '1m',  30,  650),
    ('basic_3m',  2, 'basic', '3m',  90,  1850),
    ('basic_12m', 3, 'basic', '12m', 365, 6500),
    ('max_1m',    4, 'max',   '1m',  30,  2000),
    ('max_3m',    5, 'max',   '3m',  90,  5700),
    ('max_12m',   6, 'max',   '12m', 365, 20000)
ON CONFLICT (code) DO NOTHING;

-- An order keeps the days it was sold with, as amount_xof keeps its price:
-- one opened before a change is credited as it was bought. 0 reads the
-- catalogue (a Play payment, whose period is Play's). The rows already
-- there get the days they were sold with: the catalogue's above, or a pass
-- renewed by hand from the back-office (« max_30d », issue #98).
ALTER TABLE hub_licensing_payments ADD COLUMN IF NOT EXISTS days INT NOT NULL DEFAULT 0 CHECK (days >= 0);

UPDATE hub_licensing_payments p SET days = c.days
FROM hub_licensing_passes c
WHERE p.pass_code = c.code AND p.days = 0;

UPDATE hub_licensing_payments
SET days = substring(pass_code FROM '^(?:basic|max)_([1-9][0-9]{0,2})d$')::int
WHERE days = 0 AND pass_code ~ '^(basic|max)_[1-9][0-9]{0,2}d$';
