-- Preview scope, accounting entries and completion commit with the balance update.
CREATE TABLE IF NOT EXISTS admin_balance_grants (
 id UUID PRIMARY KEY,
 actor_user_id BIGINT NOT NULL,
 filters JSONB NOT NULL,
 amount NUMERIC(20,8) NOT NULL CHECK(amount>0),
 notes TEXT NOT NULL,
 candidate_ids BIGINT[] NOT NULL,
 candidate_snapshot JSONB NOT NULL,
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 expires_at TIMESTAMPTZ NOT NULL DEFAULT (NOW()+INTERVAL '10 minutes'),
 completed_at TIMESTAMPTZ,
 result JSONB
);
CREATE INDEX IF NOT EXISTS idx_balance_grants_actor_created ON admin_balance_grants(actor_user_id,created_at DESC);
CREATE TABLE IF NOT EXISTS admin_balance_grant_entries (
 grant_id UUID NOT NULL REFERENCES admin_balance_grants(id),
 user_id BIGINT NOT NULL,
 amount NUMERIC(20,8) NOT NULL CHECK(amount>0),
 balance_before NUMERIC(20,8) NOT NULL,
 balance_after NUMERIC(20,8) NOT NULL,
 PRIMARY KEY(grant_id,user_id)
);
