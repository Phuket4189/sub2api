-- Additive, durable promotion accounting. Usage cleanup must not erase earned draws.
CREATE TABLE IF NOT EXISTS gacha_config (
 id BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (id), enabled BOOLEAN NOT NULL DEFAULT FALSE,
 title TEXT NOT NULL DEFAULT '幸运扭蛋机', description TEXT NOT NULL DEFAULT '每一次认真使用，都值得一点小惊喜。',
 spend_per_draw NUMERIC(20,8) NOT NULL DEFAULT 20 CHECK (spend_per_draw = 20),
 unit_cny NUMERIC(20,8) NOT NULL DEFAULT 1 CHECK (unit_cny = 1),
 starts_at TIMESTAMPTZ NOT NULL DEFAULT clock_timestamp(), revision BIGINT NOT NULL DEFAULT 1,
 updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO gacha_config(id) VALUES(TRUE) ON CONFLICT DO NOTHING;
CREATE TABLE IF NOT EXISTS gacha_accounts (
 user_id BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 draws_used BIGINT NOT NULL DEFAULT 0 CHECK (draws_used >= 0), updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE TABLE IF NOT EXISTS gacha_spend_ledger (
 usage_log_id BIGINT PRIMARY KEY, user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 amount_units NUMERIC(20,8) NOT NULL, unit_cny NUMERIC(20,8) NOT NULL,
 credited_cny NUMERIC(30,10) NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS gacha_spend_user ON gacha_spend_ledger(user_id);
CREATE TABLE IF NOT EXISTS gacha_prizes (
 id BIGSERIAL PRIMARY KEY, name VARCHAR(100) NOT NULL, description VARCHAR(1000) NOT NULL DEFAULT '',
 kind VARCHAR(16) NOT NULL CHECK(kind IN ('balance','code','item','none')),
 color VARCHAR(16) NOT NULL DEFAULT '#7c3aed', icon VARCHAR(16) NOT NULL DEFAULT 'gift',
 weight BIGINT NOT NULL CHECK(weight BETWEEN 1 AND 1000000),
 stock BIGINT NOT NULL DEFAULT -1 CHECK(stock >= -1), enabled BOOLEAN NOT NULL DEFAULT TRUE,
 balance_units NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK(balance_units >= 0),
 revision BIGINT NOT NULL DEFAULT 1, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE TABLE IF NOT EXISTS gacha_draws (
 id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 request_key VARCHAR(80) NOT NULL, prize_id BIGINT NOT NULL REFERENCES gacha_prizes(id),
 prize_snapshot JSONB NOT NULL, balance_units NUMERIC(20,8) NOT NULL DEFAULT 0,
 reward_secret TEXT NOT NULL DEFAULT '', status VARCHAR(16) NOT NULL CHECK(status IN ('delivered','pending','none')),
 note VARCHAR(1000) NOT NULL DEFAULT '', fulfilled_by BIGINT, fulfilled_at TIMESTAMPTZ,
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), UNIQUE(user_id,request_key)
);
CREATE INDEX IF NOT EXISTS gacha_draws_user ON gacha_draws(user_id,id DESC);
CREATE INDEX IF NOT EXISTS gacha_draws_pending ON gacha_draws(id) WHERE status='pending';
CREATE TABLE IF NOT EXISTS gacha_codes (
 id BIGSERIAL PRIMARY KEY, prize_id BIGINT NOT NULL REFERENCES gacha_prizes(id),
 secret TEXT NOT NULL, code_hash VARCHAR(64) NOT NULL UNIQUE,
 draw_id BIGINT UNIQUE REFERENCES gacha_draws(id), created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS gacha_codes_available ON gacha_codes(prize_id,id) WHERE draw_id IS NULL;

-- Positive settled usage only: no top-ups, failed/zero-cost requests, or historical backfill.
-- Snapshot the conversion for each usage record; later edits never revalue past consumption.
CREATE OR REPLACE FUNCTION gacha_record_usage_spend() RETURNS TRIGGER AS $$
DECLARE cfg gacha_config%ROWTYPE; previous gacha_spend_ledger%ROWTYPE;
        amount NUMERIC(20,8); credited NUMERIC(30,10); delta NUMERIC(30,10);
BEGIN
 SELECT * INTO cfg FROM gacha_config WHERE id=TRUE;
 IF NOT FOUND OR NEW.created_at < cfg.starts_at THEN RETURN NEW; END IF;
 IF NOT EXISTS(SELECT 1 FROM users WHERE id=NEW.user_id AND deleted_at IS NULL) THEN RETURN NEW; END IF;
 amount := CASE WHEN COALESCE(NEW.billing_type,0)=0 THEN GREATEST(COALESCE(NEW.actual_cost,0),0) ELSE 0 END;
 SELECT * INTO previous FROM gacha_spend_ledger WHERE usage_log_id=NEW.id FOR UPDATE;
 IF FOUND THEN
  IF previous.user_id <> NEW.user_id THEN RAISE EXCEPTION 'gacha usage owner cannot change'; END IF;
  credited := ROUND(amount * previous.unit_cny,10); delta := credited - previous.credited_cny;
  UPDATE gacha_spend_ledger SET amount_units=amount,credited_cny=credited WHERE usage_log_id=NEW.id;
 ELSE
  IF amount <= 0 THEN RETURN NEW; END IF;
  credited := ROUND(amount * cfg.unit_cny,10); delta := credited;
  INSERT INTO gacha_spend_ledger(usage_log_id,user_id,amount_units,unit_cny,credited_cny)
   VALUES(NEW.id,NEW.user_id,amount,cfg.unit_cny,credited);
 END IF;
 RETURN NEW;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS gacha_usage_spend ON usage_logs;
CREATE TRIGGER gacha_usage_spend AFTER INSERT OR UPDATE OF actual_cost,billing_type ON usage_logs
 FOR EACH ROW EXECUTE FUNCTION gacha_record_usage_spend();
