ALTER TABLE scheduled_test_plans ADD COLUMN IF NOT EXISTS test_kind TEXT NOT NULL DEFAULT 'connection';
ALTER TABLE scheduled_test_plans ALTER COLUMN model_id TYPE VARCHAR(200);
ALTER TABLE scheduled_test_results ADD COLUMN IF NOT EXISTS executed_model VARCHAR(200) NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_account_manual_candy_history
    ON scheduled_test_plans (account_id, model_id) WHERE test_kind = 'candy_manual';
