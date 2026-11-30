CREATE OR REPLACE FUNCTION hub_licensing_record_renewal() RETURNS trigger AS $$
BEGIN
    INSERT INTO hub_licensing_renewals (account_id, box_id, tier, due_at, new_expires_at, renewed_at)
    VALUES (OLD.account_id, OLD.box_id, OLD.tier, OLD.expires_at, NEW.expires_at, now());
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;
