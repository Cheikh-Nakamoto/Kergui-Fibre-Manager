-- The WhatsApp messages that are not for Kergui (issue #166). A message
-- from an unknown number that does not talk about Kergui (a friend, a spam,
-- a wrong number) is no complaint: it is kept here, without any answer, for
-- the back-office's « Hors Kergui » section, and erased after 30 days (they
-- are sometimes personal). from_complaint is the number of the complaint
-- it came from, when an admin said « Pas pour Kergui » on it.
CREATE TABLE IF NOT EXISTS hub_complaint_offtopic (
    id             UUID        PRIMARY KEY,
    phone          TEXT        NOT NULL,
    body           TEXT        NOT NULL CHECK (char_length(body) BETWEEN 1 AND 2000),
    from_complaint BIGINT,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS hub_complaint_offtopic_created_idx ON hub_complaint_offtopic (created_at DESC);
CREATE INDEX IF NOT EXISTS hub_complaint_offtopic_phone_idx ON hub_complaint_offtopic (phone);

-- What an admin said of a number: 'client' (« C'est une plainte »: its
-- messages are complaints from then on) or 'offtopic' (« Ignorer ce
-- numéro »: they go straight to « Hors Kergui »).
CREATE TABLE IF NOT EXISTS hub_complaint_numbers (
    phone      TEXT        PRIMARY KEY,
    mark       TEXT        NOT NULL CHECK (mark IN ('client', 'offtopic')),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_by UUID
);

-- A complaint from a number Kergui does not know, which talked about
-- Kergui: the back-office marks it « numéro inconnu » and offers « Pas pour
-- Kergui ».
ALTER TABLE hub_complaints ADD COLUMN IF NOT EXISTS unknown_number BOOLEAN NOT NULL DEFAULT false;

-- The open WhatsApp complaints of a number without a Kergui account (one in
-- production on 2026-11-30) stay complaints, marked « numéro inconnu », for
-- the admin to choose.
UPDATE hub_complaints c SET unknown_number = true
WHERE c.source = 'whatsapp' AND c.status = 'open' AND c.account_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM hub_licensing_accounts a WHERE a.phone = c.phone);
