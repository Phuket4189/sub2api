-- Durable, per-user confirmed violation streak. A clean audited request resets it.
CREATE TABLE moderation_user_streaks (
 user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 consecutive_hits INTEGER NOT NULL DEFAULT 0 CHECK (consecutive_hits >= 0),
 auto_banned BOOLEAN NOT NULL DEFAULT FALSE,
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE TABLE moderation_enforcement_events (
 user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 event_id VARCHAR(100) NOT NULL,
 log_id BIGINT NOT NULL REFERENCES content_moderation_logs(id) ON DELETE CASCADE,
 PRIMARY KEY (user_id, event_id)
);
CREATE TABLE moderation_warning_outbox (
 id BIGSERIAL PRIMARY KEY,
 log_id BIGINT NOT NULL UNIQUE,
 payload JSONB NOT NULL,
 attempts INTEGER NOT NULL DEFAULT 0,
 next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 lease_token VARCHAR(40) NOT NULL DEFAULT '',
 sent_at TIMESTAMPTZ,
 last_error VARCHAR(100) NOT NULL DEFAULT '',
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX moderation_warning_pending ON moderation_warning_outbox (next_attempt_at, id) WHERE sent_at IS NULL;
