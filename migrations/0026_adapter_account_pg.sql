-- Historical pins without account evidence must never inherit today's slot.
ALTER TABLE adapter_references
    ADD COLUMN IF NOT EXISTS account_hash varchar(64) NOT NULL DEFAULT '';

-- Renewal changes eligibility even when the selected digest is unchanged.
CREATE OR REPLACE TRIGGER gateway_route_extension_renewal
    AFTER UPDATE OF approved_until ON adapter_versions
    FOR EACH ROW WHEN (OLD.approved_until IS DISTINCT FROM NEW.approved_until)
    EXECUTE FUNCTION laiai_route_changed('access');
