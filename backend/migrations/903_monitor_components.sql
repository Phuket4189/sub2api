-- V3 is a status-page presentation. Each linked monitor independently selects
-- V1 active history or V2 real traffic through extensions.passive_only.
-- No monitor, usage, account, fingerprint or history data is deleted.

CREATE TABLE IF NOT EXISTS channel_monitor_v3_categories (
    id BIGSERIAL PRIMARY KEY,
    name VARCHAR(64) NOT NULL,
    description VARCHAR(500) NOT NULL DEFAULT '',
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS channel_monitor_v3_components (
    id BIGSERIAL PRIMARY KEY,
    version INTEGER NOT NULL DEFAULT 1,
    category_id BIGINT REFERENCES channel_monitor_v3_categories(id) ON DELETE SET NULL,
    -- Linked local monitor owns the sole V1/V2 selector via extensions.passive_only.
    monitor_id BIGINT UNIQUE REFERENCES channel_monitors(id) ON DELETE CASCADE,
    name VARCHAR(100) NOT NULL,
    description VARCHAR(500) NOT NULL DEFAULT '',
    group_id BIGINT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    -- Empty means every model requested in the group.
    model VARCHAR(100) NOT NULL DEFAULT '',
    -- 0 inherits channel_monitor_v3_config.degraded_ttft_ms.
    degraded_ttft_ms INTEGER NOT NULL DEFAULT 0
        CHECK (degraded_ttft_ms = 0 OR degraded_ttft_ms BETWEEN 1000 AND 120000),
    show_multiplier BOOLEAN NOT NULL DEFAULT TRUE,
    visibility VARCHAR(16) NOT NULL DEFAULT 'group' CHECK (visibility IN ('group', 'public')),
    enabled BOOLEAN NOT NULL DEFAULT TRUE,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_channel_monitor_v3_components_order
    ON channel_monitor_v3_components (category_id, sort_order, id);

CREATE TABLE IF NOT EXISTS channel_monitor_v3_config (
    id SMALLINT PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    idle_probe JSONB NOT NULL DEFAULT '{"enabled":false,"groups":[]}'::jsonb,
    version INTEGER NOT NULL DEFAULT 1,
    interval_minutes INTEGER NOT NULL DEFAULT 5 CHECK (interval_minutes IN (1, 2, 3, 5, 10, 15, 30, 60)),
    cells INTEGER NOT NULL DEFAULT 90 CHECK (cells BETWEEN 30 AND 120),
    availability_range VARCHAR(8) NOT NULL DEFAULT '7d' CHECK (availability_range IN ('24h', '7d', '30d')),
    down_error_rate NUMERIC(5, 4) NOT NULL DEFAULT 0.2 CHECK (down_error_rate > 0 AND down_error_rate <= 1),
    degraded_error_rate NUMERIC(5, 4) NOT NULL DEFAULT 0.05 CHECK (degraded_error_rate > 0 AND degraded_error_rate <= 1),
    degraded_ttft_ms INTEGER NOT NULL DEFAULT 10000 CHECK (degraded_ttft_ms BETWEEN 1000 AND 120000),
    min_requests INTEGER NOT NULL DEFAULT 1 CHECK (min_requests BETWEEN 1 AND 1000),
    -- Errors a user caused do not count against a channel (same defaults as V2).
    ignored_error_categories TEXT[] NOT NULL DEFAULT ARRAY[
        'authentication', 'client_cancelled', 'content_policy', 'context_limit',
        'group_access', 'model_unsupported', 'not_found', 'quota_or_balance'
    ]::TEXT[],
    featured_component_id BIGINT REFERENCES channel_monitor_v3_components(id) ON DELETE SET NULL,
    footer_note VARCHAR(500) NOT NULL DEFAULT '',
    updated_by BIGINT,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

INSERT INTO channel_monitor_v3_config (id) VALUES (1)
ON CONFLICT (id) DO NOTHING;

-- Preserve existing monitors/history and their existing false=V1, true=V2 mode.
-- Only import explicit group bindings; do not guess relationships from names.
INSERT INTO channel_monitor_v3_categories(name,description,sort_order)
SELECT '现有渠道','已关联分组的现有渠道监控',0
WHERE EXISTS(SELECT 1 FROM channel_monitor_extensions e JOIN channel_monitors m ON m.id=e.monitor_id JOIN groups g ON g.id=e.passive_group_id WHERE g.deleted_at IS NULL)
AND NOT EXISTS(SELECT 1 FROM channel_monitor_v3_categories WHERE name='现有渠道');
INSERT INTO channel_monitor_v3_components(category_id,monitor_id,name,group_id,model,enabled,visibility,sort_order)
SELECT (SELECT id FROM channel_monitor_v3_categories WHERE name='现有渠道' ORDER BY id LIMIT 1),m.id,m.name,e.passive_group_id,
       e.passive_model,m.enabled,'group',m.id::integer
FROM channel_monitors m JOIN channel_monitor_extensions e ON e.monitor_id=m.id
JOIN groups g ON g.id=e.passive_group_id AND g.deleted_at IS NULL
WHERE NOT EXISTS(SELECT 1 FROM channel_monitor_v3_components c WHERE c.monitor_id=m.id);

COMMENT ON TABLE channel_monitor_v3_components IS
    'V3 presentation rows; each linked monitor selects V1 active history or V2 passive facts through extensions.passive_only.';
