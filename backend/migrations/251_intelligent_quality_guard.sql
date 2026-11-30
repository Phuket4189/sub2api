CREATE TABLE IF NOT EXISTS intelligent_quality_policy (
 id integer PRIMARY KEY CHECK(id=1), config jsonb NOT NULL,
 actor_id bigint NOT NULL DEFAULT 0, updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO intelligent_quality_policy(id,config) VALUES(1,'{"enabled":false,"group_id":49,"test_type":"candy","model":"gpt-6-astra","interval_minutes":15,"failure_threshold":3,"cooldown_minutes":60,"recovery_threshold":2,"retest_minutes":5,"max_hourly_tests":30}') ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS intelligent_quality_states (
 account_id bigint PRIMARY KEY REFERENCES accounts(id),
 state jsonb NOT NULL,
 pending_test_id bigint REFERENCES account_tests(id),
 config_digest text NOT NULL DEFAULT '',
 updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE IF NOT EXISTS intelligent_quality_events (
 id bigserial PRIMARY KEY, account_id bigint NOT NULL REFERENCES accounts(id),
 test_id bigint REFERENCES account_tests(id), action text NOT NULL,
 detail jsonb NOT NULL, created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_intelligent_quality_events_created ON intelligent_quality_events(created_at);
