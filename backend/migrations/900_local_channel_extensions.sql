-- Display-only presets are deliberately isolated from measured rollups/history.
CREATE TABLE IF NOT EXISTS channel_monitor_extensions (
    monitor_id BIGINT PRIMARY KEY REFERENCES channel_monitors(id) ON DELETE CASCADE,
    version INTEGER NOT NULL DEFAULT 1,
    passive_only BOOLEAN NOT NULL DEFAULT FALSE,
    passive_group_id BIGINT REFERENCES groups(id) ON DELETE SET NULL,
    passive_model VARCHAR(200) NOT NULL DEFAULT '',
    preset JSONB NOT NULL DEFAULT '{"enabled":true,"cache_rate":70,"ttft_ms":800,"success_rate":100}'::jsonb,
    fingerprint JSONB NOT NULL DEFAULT '{"enabled":false,"engine":"modeltrace","reference_model":"","threshold":60,"interval_seconds":900,"challenges":[]}'::jsonb,
    fingerprint_result JSONB,
    next_check_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    lease_until TIMESTAMPTZ,
    lease_token TEXT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS idx_channel_monitor_extensions_due
    ON channel_monitor_extensions(next_check_at)
    WHERE fingerprint->>'enabled' = 'true';
-- Speed up tenant-scoped terminal-outcome correlation without using billing price.
CREATE INDEX IF NOT EXISTS idx_channel_monitor_ops_outcome_identity
ON ops_error_logs (
    user_id, (COALESCE(group_id, 0)),
    (COALESCE(NULLIF(BTRIM(client_request_id), ''), NULLIF(regexp_replace(BTRIM(request_id), '^(local:|client:)', ''), ''), 'error:' || id::text)),
    created_at
)
WHERE NOT is_count_tokens AND (COALESCE(status_code, 0) >= 400 OR error_type = 'cyber_policy');

-- Recompute only the recent 2h seed (covering the 90m channel view). Keep the
-- historical cursor and coverage dates: older raw logs may already be expired.
-- The aggregator preserves this cursor when it sees data_through=NULL.
UPDATE channel_monitor_v2_watermarks
SET data_through = NULL, last_successful_at = NULL, updated_at = NOW()
WHERE id = 1;

COMMENT ON TABLE channel_monitor_extensions IS
    'Channel display presets and administrator supplied model fingerprint baselines; never measured traffic. Fingerprint similarity cannot authenticate model identity.';
