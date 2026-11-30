-- A pass corrected from the back-office (issue #163: a new end, a new tier,
-- a stop) is no renewal. The renewal ledger's trigger records every later
-- expiry, whoever writes it; a correction saves the subscription with the
-- transaction-local setting hub_licensing.correction on
-- (Repo.SaveCorrection), and the ledger skips that write. Moving an end
-- later by hand, or a Max → Basic conversion that ends later, then stays
-- out of the month's « Renouvellement » figures.
CREATE OR REPLACE FUNCTION hub_licensing_record_renewal() RETURNS trigger AS $$
BEGIN
    IF current_setting('hub_licensing.correction', true) = 'on' THEN
        RETURN NEW;
    END IF;
    INSERT INTO hub_licensing_renewals (account_id, box_id, tier, due_at, new_expires_at, renewed_at)
    VALUES (OLD.account_id, OLD.box_id, OLD.tier, OLD.expires_at, NEW.expires_at, now());
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
