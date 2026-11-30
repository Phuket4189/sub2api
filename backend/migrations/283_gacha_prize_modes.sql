-- Additive pool configuration: existing draws, spend credits and prize snapshots are unchanged.
ALTER TABLE gacha_config ADD COLUMN IF NOT EXISTS pool_mode VARCHAR(16) NOT NULL DEFAULT 'weight';
ALTER TABLE gacha_config DROP CONSTRAINT IF EXISTS gacha_config_pool_mode_check;
ALTER TABLE gacha_config ADD CONSTRAINT gacha_config_pool_mode_check CHECK (pool_mode IN ('weight', 'quantity'));

ALTER TABLE gacha_prizes ADD COLUMN IF NOT EXISTS trial_config JSONB;
ALTER TABLE gacha_prizes DROP CONSTRAINT IF EXISTS gacha_prizes_kind_check;
ALTER TABLE gacha_prizes ADD CONSTRAINT gacha_prizes_kind_check CHECK (kind IN ('balance', 'code', 'item', 'none', 'trial_key'));
ALTER TABLE gacha_prizes DROP CONSTRAINT IF EXISTS gacha_prizes_trial_config_check;
ALTER TABLE gacha_prizes ADD CONSTRAINT gacha_prizes_trial_config_check CHECK (
  (kind = 'trial_key' AND trial_config IS NOT NULL AND jsonb_typeof(trial_config) = 'object')
  OR (kind <> 'trial_key' AND trial_config IS NULL)
);
