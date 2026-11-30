-- Withdraw the lottery and reward inventory without rewriting credits, invoices,
-- settled usage, or historical financial evidence. Old migrations stay immutable.
UPDATE gacha_config
SET enabled = FALSE, revision = revision + 1, updated_at = NOW()
WHERE enabled = TRUE;

UPDATE gacha_prizes
SET enabled = FALSE, revision = revision + 1, updated_at = NOW()
WHERE enabled = TRUE;

-- Stop accumulating new lottery draws from future settled platform usage.
DROP TRIGGER IF EXISTS gacha_usage_spend ON usage_logs;

-- Previously issued sponsored trial keys must never become ordinary billable keys.
UPDATE api_keys SET status = 'inactive', updated_at = NOW()
WHERE deleted_at IS NULL AND status <> 'inactive'
  AND (LEFT(COALESCE(key_prefix, ''), 9) = 'sk-trial_'
       OR id IN (SELECT api_key_id FROM gacha_inventory WHERE api_key_id IS NOT NULL));

UPDATE gacha_inventory SET status = 'expired', updated_at = NOW()
WHERE kind = 'trial_key' AND status IN ('available', 'active');

-- Keep recorded user balances and reward/use history for reconciliation.
-- Inventory UI, issuance endpoints and reward palette packs are removed from the
-- application; retention here is not a user-visible inventory service.
INSERT INTO settings(key, value, updated_at)
VALUES ('gacha_retired', 'true', NOW())
ON CONFLICT(key) DO UPDATE SET value = EXCLUDED.value, updated_at = EXCLUDED.updated_at;
