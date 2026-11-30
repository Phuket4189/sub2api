-- Align monitoring with the supplied package. Existing components, extra legacy
-- columns, 900 extension rows and native ModelTrace data are retained.

-- The source V3 components are independent of V1 monitors. Keep old metadata
-- values, but remove only the former custom cascade relationship.
ALTER TABLE channel_monitor_v3_components
    DROP CONSTRAINT IF EXISTS channel_monitor_v3_components_monitor_id_fkey;

-- Old custom passive rows had no target credentials. Preserve their records and
-- history while preventing invalid targets from activating in the source V1 mode.
UPDATE channel_monitors m SET enabled=FALSE
FROM channel_monitor_extensions e
WHERE e.monitor_id=m.id AND e.passive_only AND m.enabled
  AND (BTRIM(m.endpoint)='' OR BTRIM(m.api_key_encrypted)='');

-- Imported schema: 254_channel_monitor_v2_candy.sql
ALTER TABLE channel_monitor_v2_config
    ADD COLUMN IF NOT EXISTS candy_probes JSONB NOT NULL DEFAULT '[]'::jsonb;

-- Synthetic group probes are separate from billing/traffic aggregates. Only a
-- bounded answer preview and a normalized reason are retained, never credentials.
CREATE TABLE IF NOT EXISTS channel_monitor_v2_candy_results (
    id BIGSERIAL PRIMARY KEY,
    group_id BIGINT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    config_key VARCHAR(64) NOT NULL,
    model VARCHAR(100) NOT NULL,
    reasoning_effort VARCHAR(16) NOT NULL,
    slot TIMESTAMPTZ NOT NULL,
    checked_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ,
    verdict VARCHAR(16) NOT NULL DEFAULT 'running' CHECK (verdict IN ('running','correct','incorrect','error')),
    latency_ms BIGINT NOT NULL DEFAULT 0,
    answer_preview VARCHAR(512) NOT NULL DEFAULT '',
    reason VARCHAR(32) NOT NULL DEFAULT '',
    UNIQUE (group_id, config_key, slot)
);
CREATE UNIQUE INDEX IF NOT EXISTS idx_channel_monitor_v2_candy_running
    ON channel_monitor_v2_candy_results (group_id) WHERE verdict = 'running';
CREATE INDEX IF NOT EXISTS idx_channel_monitor_v2_candy_history
    ON channel_monitor_v2_candy_results (group_id, checked_at DESC);


-- Imported schema: 275_channel_monitor_v2_candy_multi_model.sql
-- Channel monitor V2 candy checks: operators choose how many recent results
-- each card shows (30-100, default 100), and one group may run several
-- model/effort probes at once.
-- The old running index was one row per group, so a second model could not be
-- claimed while the first was in flight.

ALTER TABLE channel_monitor_v2_config
    ADD COLUMN IF NOT EXISTS candy_history_limit INTEGER NOT NULL DEFAULT 100
        CHECK (candy_history_limit BETWEEN 30 AND 100);

DROP INDEX IF EXISTS idx_channel_monitor_v2_candy_running;
CREATE UNIQUE INDEX IF NOT EXISTS idx_channel_monitor_v2_candy_running
    ON channel_monitor_v2_candy_results (group_id, config_key) WHERE verdict = 'running';

CREATE INDEX IF NOT EXISTS idx_channel_monitor_v2_candy_history_key
    ON channel_monitor_v2_candy_results (group_id, config_key, checked_at DESC);


-- Imported schema: 276_channel_monitor_v2_candy_history_min.sql
-- Card candy history can be set from 15 checks, not only 30. Existing rows
-- stay valid: the previous check already required 30–100.

DO $$
DECLARE
    constraint_name text;
BEGIN
    FOR constraint_name IN
        SELECT con.conname
        FROM pg_constraint con
        JOIN pg_class rel ON rel.oid = con.conrelid
        WHERE rel.relname = 'channel_monitor_v2_config'
          AND con.contype = 'c'
          AND pg_get_constraintdef(con.oid) ILIKE '%candy_history_limit%'
    LOOP
        EXECUTE format('ALTER TABLE channel_monitor_v2_config DROP CONSTRAINT %I', constraint_name);
    END LOOP;
END $$;

ALTER TABLE channel_monitor_v2_config
    ADD CONSTRAINT channel_monitor_v2_config_candy_history_limit_check
    CHECK (candy_history_limit BETWEEN 15 AND 100);


-- Imported schema: 289_channel_monitor_v2_card_timeline_mode.sql
-- Card bars follow this operator choice. windows keeps 18 equal slices of the
-- selected range. samples shows the latest 18 buckets that meet the minimum
-- sample, ignoring that range. Existing installs stay on windows.
ALTER TABLE channel_monitor_v2_config
    ADD COLUMN IF NOT EXISTS card_timeline_mode TEXT NOT NULL DEFAULT 'windows';

ALTER TABLE channel_monitor_v2_config
    DROP CONSTRAINT IF EXISTS channel_monitor_v2_config_card_timeline_mode_check;

ALTER TABLE channel_monitor_v2_config
    ADD CONSTRAINT channel_monitor_v2_config_card_timeline_mode_check
    CHECK (card_timeline_mode IN ('windows', 'samples'));


-- Imported schema: 290_channel_monitor_v2_group_order.sql
-- Display order for groups inside one platform. Empty means name, then id.
-- This is not the monitored-group allow-list; group_ids stays a set.
ALTER TABLE channel_monitor_v2_config
    ADD COLUMN IF NOT EXISTS group_order BIGINT[] NOT NULL DEFAULT '{}';


-- Imported schema: 273_channel_monitor_v3_idle_probe.sql
-- Channel monitor V3 idle probes: for groups an admin picks, a slot with too
-- little real traffic gets one short active request near its end, so quiet
-- groups do not turn grey. Off by default; slots with enough real requests are
-- still judged from the passive V2 facts alone.

ALTER TABLE channel_monitor_v3_config
    ADD COLUMN IF NOT EXISTS idle_probe JSONB NOT NULL DEFAULT '{"enabled": false, "groups": []}'::jsonb;

CREATE TABLE IF NOT EXISTS channel_monitor_v3_probe_results (
    id BIGSERIAL PRIMARY KEY,
    group_id BIGINT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    model VARCHAR(100) NOT NULL,
    -- The slot the probe was taken for. The unique key is the claim that keeps
    -- several instances from probing the same slot twice.
    slot_start TIMESTAMPTZ NOT NULL,
    slot_minutes INTEGER NOT NULL CHECK (slot_minutes BETWEEN 1 AND 60),
    outcome VARCHAR(16) NOT NULL DEFAULT 'running' CHECK (outcome IN ('running', 'success', 'failure')),
    latency_ms INTEGER,
    -- V2 error category of a failure; empty on success.
    error_category VARCHAR(32) NOT NULL DEFAULT '',
    error_message VARCHAR(500) NOT NULL DEFAULT '',
    -- The account that answered, kept without a foreign key so history survives deletion.
    account_id BIGINT,
    -- Upstream cost from reported usage; NULL when it could not be priced.
    cost_usd NUMERIC(20, 10),
    started_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at TIMESTAMPTZ,
    CONSTRAINT uq_channel_monitor_v3_probe_slot UNIQUE (group_id, model, slot_start)
);

CREATE INDEX IF NOT EXISTS idx_channel_monitor_v3_probe_results_slot
    ON channel_monitor_v3_probe_results (slot_start);

COMMENT ON TABLE channel_monitor_v3_probe_results IS
    'V3 idle probes; kept for the availability range plus one day, never billed to users.';
