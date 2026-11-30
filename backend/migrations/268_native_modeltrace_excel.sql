-- Built-in tools have no plugin installation/binding dependencies. Fresh defaults are disabled.
CREATE TABLE IF NOT EXISTS native_tool_settings (
 tool_key VARCHAR(32) PRIMARY KEY,
 config JSONB NOT NULL DEFAULT '{}'::jsonb,
 revision BIGINT NOT NULL DEFAULT 1,
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO native_tool_settings(tool_key,config) VALUES
 ('modeltrace','{"enabled":false,"interval_seconds":600,"accounts":[],"min_probability":0,"min_margin":0}'),
 ('excel','{"enabled":false,"accounts":[],"models":[],"sidecar_url":"http://excel-sub2api:8000/v1","timeout_seconds":300}')
ON CONFLICT(tool_key) DO NOTHING;
CREATE TABLE IF NOT EXISTS native_modeltrace_kv (
 key VARCHAR(160) PRIMARY KEY,
 value BYTEA NOT NULL,
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE TABLE IF NOT EXISTS native_modeltrace_runs (
 run_id VARCHAR(160) PRIMARY KEY,
 account_id BIGINT NOT NULL,
 model VARCHAR(200) NOT NULL,
 config_hash VARCHAR(64) NOT NULL,
 config_revision BIGINT NOT NULL,
 prompt_hash VARCHAR(64) NOT NULL,
 identity_hash VARCHAR(64) NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 completed_at TIMESTAMPTZ,
 complete BOOLEAN NOT NULL DEFAULT FALSE,
 paused_at TIMESTAMPTZ,
 pause_reason TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS native_modeltrace_runs_account_created ON native_modeltrace_runs(account_id,created_at DESC);
-- A manual pause/resume must invalidate earlier evidence, including an ABA change.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS native_modeltrace_schedule_revision BIGINT NOT NULL DEFAULT 0;
CREATE OR REPLACE FUNCTION native_modeltrace_schedule_revision() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF NEW.schedulable IS DISTINCT FROM OLD.schedulable THEN
  NEW.native_modeltrace_schedule_revision := OLD.native_modeltrace_schedule_revision+1;
 ELSE
  NEW.native_modeltrace_schedule_revision := OLD.native_modeltrace_schedule_revision;
 END IF;
 RETURN NEW;
END;
$$;
DROP TRIGGER IF EXISTS native_modeltrace_schedule_revision_change ON accounts;
CREATE TRIGGER native_modeltrace_schedule_revision_change BEFORE UPDATE ON accounts FOR EACH ROW EXECUTE FUNCTION native_modeltrace_schedule_revision();
