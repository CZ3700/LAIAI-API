ALTER TABLE billing_rules ADD COLUMN IF NOT EXISTS provider_id BIGINT DEFAULT NULL;
ALTER TABLE billing_rules ADD COLUMN IF NOT EXISTS type_id BIGINT DEFAULT NULL;
CREATE INDEX IF NOT EXISTS idx_billing_rules_provider_type ON billing_rules (provider_id, type_id);
