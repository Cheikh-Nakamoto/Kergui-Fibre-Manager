-- The app's error reports (issue #174, parent #173): a blocking failure the
-- app reports on its own, before any sign-in, identified by its random
-- installation id. The hub scrubs each report (no password, MACs cut to the
-- maker, numbers masked) and groups them by platform, stage and code.
--
-- A group keeps its counts for good: report_count is every report ever
-- received, the builds the lowest and highest seen. Its reports are erased
-- after 90 days; the phones touched are counted from those left, when read.
-- An admin titles a group, notes it and sets its status; a group fixed in a
-- build seen again from that build or a later one is new again.
CREATE TABLE IF NOT EXISTS hub_error_groups (
    id             UUID PRIMARY KEY,
    -- platform/stage/code
    fingerprint    TEXT        NOT NULL UNIQUE,
    platform       TEXT        NOT NULL,
    stage          TEXT        NOT NULL,
    code           TEXT        NOT NULL,
    title          TEXT        NOT NULL,
    status         TEXT        NOT NULL DEFAULT 'new' CHECK (status IN ('new', 'fixing', 'fixed', 'ignored')),
    fixed_in_build BIGINT      CHECK (fixed_in_build > 0),
    note           TEXT        NOT NULL DEFAULT '',
    first_seen     TIMESTAMPTZ NOT NULL,
    last_seen      TIMESTAMPTZ NOT NULL,
    min_build      BIGINT      NOT NULL,
    max_build      BIGINT      NOT NULL,
    report_count   BIGINT      NOT NULL DEFAULT 0,
    CHECK (status <> 'fixed' OR fixed_in_build IS NOT NULL)
);

CREATE INDEX IF NOT EXISTS hub_error_groups_last_seen_idx ON hub_error_groups (last_seen DESC);

-- account_id is the licensing account when the report carried a valid
-- session; a deleted account leaves its reports anonymous.
CREATE TABLE IF NOT EXISTS hub_error_reports (
    id                  UUID PRIMARY KEY,
    group_id            UUID        NOT NULL REFERENCES hub_error_groups (id) ON DELETE CASCADE,
    installation_id     TEXT        NOT NULL,
    account_id          UUID        REFERENCES hub_licensing_accounts (id) ON DELETE SET NULL,
    app_version         TEXT        NOT NULL,
    app_build           BIGINT      NOT NULL,
    app_channel         TEXT        NOT NULL,
    device_platform     TEXT        NOT NULL,
    device_os           TEXT        NOT NULL DEFAULT '',
    device_manufacturer TEXT        NOT NULL DEFAULT '',
    device_model        TEXT        NOT NULL DEFAULT '',
    device_locale       TEXT        NOT NULL DEFAULT '',
    message             TEXT        NOT NULL DEFAULT '',
    context             JSONB       NOT NULL DEFAULT '{}'::jsonb,
    journal             TEXT        NOT NULL DEFAULT '' CHECK (octet_length(journal) <= 65536),
    occurred_at         TIMESTAMPTZ NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL
);

-- A group's last reports; an installation's reports of the day (the cap);
-- the purge.
CREATE INDEX IF NOT EXISTS hub_error_reports_group_idx ON hub_error_reports (group_id, created_at DESC);
CREATE INDEX IF NOT EXISTS hub_error_reports_installation_idx ON hub_error_reports (installation_id, created_at DESC);
CREATE INDEX IF NOT EXISTS hub_error_reports_created_idx ON hub_error_reports (created_at);
