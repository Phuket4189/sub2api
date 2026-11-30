-- Durable settings, active low-quota episodes, history and email outbox.
CREATE TABLE IF NOT EXISTS pool_quota_alert_state (
    id INTEGER PRIMARY KEY CHECK (id = 1),
    document JSONB NOT NULL DEFAULT '{}'::jsonb
);
INSERT INTO pool_quota_alert_state(id) VALUES (1) ON CONFLICT DO NOTHING;
