-- Inventory and sponsored trial wallets. Credentials never enter the normal plaintext key column.
CREATE TABLE IF NOT EXISTS gacha_inventory (
 id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 prize_id BIGINT NOT NULL, draw_id BIGINT NOT NULL UNIQUE, name VARCHAR(100) NOT NULL,
 kind VARCHAR(16) NOT NULL CHECK(kind IN ('item','code','trial_key')),
 status VARCHAR(16) NOT NULL DEFAULT 'available' CHECK(status IN ('available','active','consumed','expired')),
 trial_config JSONB, api_key_id BIGINT UNIQUE, key_prefix VARCHAR(16) NOT NULL DEFAULT '',
 credential_ciphertext TEXT NOT NULL DEFAULT '', max_cost NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK(max_cost>=0),
 used_cost NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK(used_cost>=0),
 activated_at TIMESTAMPTZ, started_at TIMESTAMPTZ, expires_at TIMESTAMPTZ, merged_into BIGINT,
 created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
 CHECK(kind<>'trial_key' OR (trial_config IS NOT NULL AND max_cost>0)),
 CHECK(started_at IS NULL OR expires_at IS NOT NULL)
);
CREATE INDEX IF NOT EXISTS gacha_inventory_owner ON gacha_inventory(user_id,id DESC);
CREATE INDEX IF NOT EXISTS gacha_inventory_expiry ON gacha_inventory(expires_at) WHERE status='active';
CREATE TABLE IF NOT EXISTS gacha_trial_leases (
 id VARCHAR(80) PRIMARY KEY, inventory_id BIGINT NOT NULL REFERENCES gacha_inventory(id) ON DELETE CASCADE,
 api_key_id BIGINT NOT NULL, expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS gacha_trial_leases_item ON gacha_trial_leases(inventory_id,expires_at);
CREATE INDEX IF NOT EXISTS gacha_trial_leases_expiry ON gacha_trial_leases(expires_at);
CREATE TABLE IF NOT EXISTS gacha_trial_cost_reservations (
 request_token VARCHAR(100) PRIMARY KEY, inventory_id BIGINT NOT NULL REFERENCES gacha_inventory(id) ON DELETE CASCADE,
 api_key_id BIGINT NOT NULL, reserved_cost NUMERIC(20,8) NOT NULL CHECK(reserved_cost>0),
 expires_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS gacha_trial_cost_reservations_item ON gacha_trial_cost_reservations(inventory_id,expires_at);
CREATE INDEX IF NOT EXISTS gacha_trial_cost_reservations_expiry ON gacha_trial_cost_reservations(expires_at);
DO $$ BEGIN
 IF to_regclass('api_keys') IS NOT NULL THEN
  CREATE UNIQUE INDEX IF NOT EXISTS gacha_trial_key_hash ON api_keys(key_hash)
   WHERE LEFT(key_prefix,9)='sk-trial_' AND deleted_at IS NULL AND key_hash IS NOT NULL;
 END IF;
END $$;

-- Wallet scope is a grant snapshot. Merging/extending can change duration and
-- budget, but not recipient, draw, group, exact models or concurrency.
CREATE OR REPLACE FUNCTION gacha_inventory_immutable_scope() RETURNS TRIGGER AS $$
BEGIN
 IF NEW.user_id<>OLD.user_id OR NEW.draw_id<>OLD.draw_id OR NEW.prize_id<>OLD.prize_id OR NEW.kind<>OLD.kind OR
   (NEW.trial_config-'duration_seconds'-'max_cost') IS DISTINCT FROM (OLD.trial_config-'duration_seconds'-'max_cost') THEN
  RAISE EXCEPTION 'gacha inventory grant scope is immutable';
 END IF;
 RETURN NEW;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS gacha_inventory_immutable_scope ON gacha_inventory;
CREATE TRIGGER gacha_inventory_immutable_scope BEFORE UPDATE ON gacha_inventory FOR EACH ROW EXECUTE FUNCTION gacha_inventory_immutable_scope();

-- Import only historical physical/code rewards; never retroactively create a
-- trial wallet. Delivered codes remain viewable through their original history
-- record, without copying encrypted code material into this table.
INSERT INTO gacha_inventory(user_id,prize_id,draw_id,name,kind,status,created_at,updated_at)
 SELECT d.user_id,d.prize_id,d.id,LEFT(COALESCE(NULLIF(d.prize_snapshot->>'name',''),'历史奖品'),100),
  d.prize_snapshot->>'kind',
  CASE WHEN d.prize_snapshot->>'kind'='item' AND d.status='pending' THEN 'available' ELSE 'consumed' END,
  d.created_at,COALESCE(d.fulfilled_at,d.created_at)
 FROM gacha_draws d WHERE d.prize_snapshot->>'kind' IN ('item','code')
 ON CONFLICT(draw_id) DO NOTHING;

-- Sponsored usage uses billing_type=2. The existing spend trigger only credits
-- billing_type=0; neither old ticket balances nor the spend ledger are rewritten.
