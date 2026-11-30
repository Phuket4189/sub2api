-- Additive business operations. Existing prices/rewards remain unchanged until configured.
CREATE TABLE group_price_offers (
 group_id BIGINT PRIMARY KEY REFERENCES groups(id), standard_rate NUMERIC(18,8) NOT NULL CHECK(standard_rate>=0),
 sale_rate NUMERIC(18,8) NOT NULL CHECK(sale_rate>=0 AND sale_rate<=standard_rate),
 enabled BOOLEAN NOT NULL DEFAULT FALSE, starts_at TIMESTAMPTZ, ends_at TIMESTAMPTZ,
 revision BIGINT NOT NULL DEFAULT 1, updated_by BIGINT REFERENCES users(id), updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 CHECK(ends_at IS NULL OR starts_at IS NULL OR ends_at>starts_at)
);
CREATE TABLE platform_supplier_profiles (
 id BIGSERIAL PRIMARY KEY, name VARCHAR(100) NOT NULL, kind VARCHAR(16) NOT NULL CHECK(kind IN ('newapi','sub2api','custom','manual')),
 base_url TEXT NOT NULL DEFAULT '', secret_ciphertext TEXT NOT NULL DEFAULT '', remote_user_id VARCHAR(64) NOT NULL DEFAULT '',
 currency VARCHAR(16) NOT NULL DEFAULT 'credits', cny_per_unit NUMERIC(20,10) CHECK(cny_per_unit>0),
 quota_scale NUMERIC(24,10) NOT NULL DEFAULT 1 CHECK(quota_scale>0), account_ids JSONB NOT NULL DEFAULT '[]',
 spend_path TEXT NOT NULL DEFAULT '', spend_field VARCHAR(120) NOT NULL DEFAULT '', enabled BOOLEAN NOT NULL DEFAULT FALSE,
 revision BIGINT NOT NULL DEFAULT 1, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE TABLE platform_supplier_spend (
 id BIGSERIAL PRIMARY KEY, supplier_id BIGINT NOT NULL REFERENCES platform_supplier_profiles(id), day DATE NOT NULL,
 amount NUMERIC(24,8) NOT NULL CHECK(amount>=0), currency VARCHAR(16) NOT NULL, cny_per_unit NUMERIC(20,10) CHECK(cny_per_unit>0),
 kind VARCHAR(16) NOT NULL DEFAULT 'daily_total' CHECK(kind IN ('daily_total','adjustment','refund')),
 source VARCHAR(16) NOT NULL CHECK(source IN ('manual','remote')), note VARCHAR(1000) NOT NULL DEFAULT '',
 request_key VARCHAR(100) NOT NULL, actor_id BIGINT REFERENCES users(id), created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
 UNIQUE(supplier_id,request_key)
);
CREATE INDEX platform_supplier_spend_day ON platform_supplier_spend(supplier_id,day,created_at DESC,id DESC);
CREATE TABLE platform_gift_grants (
 id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL REFERENCES users(id), actor_id BIGINT NOT NULL REFERENCES users(id),
 request_key VARCHAR(100) NOT NULL, request_fingerprint VARCHAR(64) NOT NULL, name VARCHAR(100) NOT NULL, kind VARCHAR(16) NOT NULL CHECK(kind IN ('theme','trial_key')),
 face_credits NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK(face_credits>=0), note VARCHAR(1000) NOT NULL DEFAULT '',
 inventory_id BIGINT UNIQUE, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), UNIQUE(actor_id,request_key)
);
CREATE TABLE user_theme_entitlements (
 user_id BIGINT NOT NULL REFERENCES users(id), palette_id VARCHAR(32) NOT NULL, expires_at TIMESTAMPTZ NOT NULL,
 updated_at TIMESTAMPTZ NOT NULL DEFAULT now(), PRIMARY KEY(user_id,palette_id)
);
CREATE TABLE platform_benefit_events (
 id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL REFERENCES users(id), inventory_id BIGINT,
 kind VARCHAR(32) NOT NULL, amount NUMERIC(24,8) NOT NULL, note TEXT NOT NULL DEFAULT '', created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX platform_benefit_events_day ON platform_benefit_events(created_at,user_id);
CREATE TABLE platform_showcase_submissions (
 id BIGSERIAL PRIMARY KEY, user_id BIGINT NOT NULL REFERENCES users(id), title VARCHAR(100) NOT NULL,
 description VARCHAR(2000) NOT NULL DEFAULT '', html TEXT NOT NULL CHECK(octet_length(html)<=524288),
 status VARCHAR(16) NOT NULL DEFAULT 'pending' CHECK(status IN ('pending','approved','rejected')),
 review_note VARCHAR(1000) NOT NULL DEFAULT '', reviewed_by BIGINT REFERENCES users(id), reviewed_at TIMESTAMPTZ,
 revision BIGINT NOT NULL DEFAULT 1, created_at TIMESTAMPTZ NOT NULL DEFAULT now(), updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX platform_showcase_status ON platform_showcase_submissions(status,id DESC);
CREATE INDEX platform_showcase_owner ON platform_showcase_submissions(user_id,created_at DESC);
ALTER TABLE gacha_prizes ADD COLUMN reward_config JSONB;
ALTER TABLE gacha_prizes ADD COLUMN preset_key VARCHAR(64) NOT NULL DEFAULT '';
CREATE UNIQUE INDEX gacha_prize_preset ON gacha_prizes(preset_key) WHERE preset_key<>'';
ALTER TABLE gacha_prizes DROP CONSTRAINT IF EXISTS gacha_prizes_kind_check;
ALTER TABLE gacha_prizes ADD CONSTRAINT gacha_prizes_kind_check CHECK(kind IN ('balance','code','item','none','trial_key','theme'));
ALTER TABLE gacha_inventory ADD COLUMN reward_config JSONB;
ALTER TABLE gacha_inventory ADD COLUMN grant_id BIGINT UNIQUE REFERENCES platform_gift_grants(id);
ALTER TABLE gacha_inventory ALTER COLUMN draw_id DROP NOT NULL;
ALTER TABLE gacha_inventory DROP CONSTRAINT IF EXISTS gacha_inventory_kind_check;
ALTER TABLE gacha_inventory ADD CONSTRAINT gacha_inventory_kind_check CHECK(kind IN ('item','code','trial_key','theme'));
CREATE OR REPLACE FUNCTION gacha_inventory_immutable_scope() RETURNS TRIGGER AS $$
BEGIN
 IF NEW.user_id<>OLD.user_id OR NEW.draw_id IS DISTINCT FROM OLD.draw_id OR NEW.prize_id<>OLD.prize_id OR NEW.kind<>OLD.kind OR
    NEW.grant_id IS DISTINCT FROM OLD.grant_id OR NEW.reward_config IS DISTINCT FROM OLD.reward_config OR
    (NEW.trial_config-'duration_seconds'-'max_cost') IS DISTINCT FROM (OLD.trial_config-'duration_seconds'-'max_cost') THEN
  RAISE EXCEPTION 'gacha inventory grant scope is immutable';
 END IF;
 RETURN NEW;
END; $$ LANGUAGE plpgsql;
CREATE FUNCTION platform_record_sponsored_use() RETURNS TRIGGER AS $$
BEGIN
 IF NEW.kind='trial_key' AND NEW.used_cost IS DISTINCT FROM OLD.used_cost THEN
  INSERT INTO platform_benefit_events(user_id,inventory_id,kind,amount,note)
  VALUES(NEW.user_id,NEW.id,'sponsored_usage',NEW.used_cost-OLD.used_cost,'Sponsored wallet consumption, not grant face value');
 END IF;
 RETURN NEW;
END; $$ LANGUAGE plpgsql;
CREATE TRIGGER platform_record_sponsored_use AFTER UPDATE OF used_cost ON gacha_inventory FOR EACH ROW EXECUTE FUNCTION platform_record_sponsored_use();
CREATE TABLE platform_gift_balance_wallet(user_id BIGINT PRIMARY KEY REFERENCES users(id),outstanding_credits NUMERIC(24,8) NOT NULL DEFAULT 0 CHECK(outstanding_credits>=0));
CREATE FUNCTION platform_credit_gacha_balance() RETURNS TRIGGER AS $$
BEGIN
 IF NEW.status='delivered' AND NEW.balance_units>0 AND NEW.prize_snapshot->>'kind'='balance' THEN
  INSERT INTO platform_gift_balance_wallet(user_id,outstanding_credits) VALUES(NEW.user_id,NEW.balance_units) ON CONFLICT(user_id) DO UPDATE SET outstanding_credits=platform_gift_balance_wallet.outstanding_credits+EXCLUDED.outstanding_credits;
 END IF;RETURN NEW;
END; $$ LANGUAGE plpgsql;
CREATE TRIGGER platform_credit_gacha_balance AFTER INSERT ON gacha_draws FOR EACH ROW EXECUTE FUNCTION platform_credit_gacha_balance();
-- Snapshot future discounts once, rather than recomputing historical rows from today's prices.
CREATE TABLE platform_usage_benefits (
 usage_log_id BIGINT PRIMARY KEY, supplier_id BIGINT REFERENCES platform_supplier_profiles(id), user_id BIGINT NOT NULL, account_id BIGINT NOT NULL, group_id BIGINT,
 gift_balance_consumed NUMERIC(24,8) NOT NULL DEFAULT 0 CHECK(gift_balance_consumed>=0), reference_cost NUMERIC(24,8) NOT NULL, discount_credits NUMERIC(24,8) NOT NULL CHECK(discount_credits>=0),
 sponsored BOOLEAN NOT NULL DEFAULT FALSE, snapshot_basis VARCHAR(40) NOT NULL DEFAULT 'posting_time_standard_rate',
 created_at TIMESTAMPTZ NOT NULL
);
CREATE INDEX platform_usage_benefits_day ON platform_usage_benefits(created_at,user_id);
CREATE FUNCTION platform_snapshot_usage_benefit() RETURNS TRIGGER AS $$
DECLARE standard_rate NUMERIC; effective_rate NUMERIC; ref_cost NUMERIC; independent BOOLEAN; gift_used NUMERIC:=0; outstanding NUMERIC; is_sponsored BOOLEAN;
BEGIN
 SELECT COALESCE(o.standard_rate,g.rate_multiplier),
  NEW.rate_multiplier,
  CASE WHEN COALESCE(NEW.video_count,0)>0 THEN g.video_rate_independent WHEN COALESCE(NEW.image_count,0)>0 THEN g.image_rate_independent ELSE FALSE END
 INTO standard_rate,effective_rate,independent FROM groups g LEFT JOIN group_price_offers o ON o.group_id=g.id
 WHERE g.id=NEW.group_id;
 ref_cost:=NEW.actual_cost;
 IF NOT COALESCE(independent,FALSE) AND effective_rate=0 AND standard_rate>0 THEN ref_cost:=NEW.total_cost*standard_rate; END IF;
 IF NOT COALESCE(independent,FALSE) AND COALESCE(effective_rate,0)>0 AND standard_rate>effective_rate THEN ref_cost:=NEW.actual_cost*standard_rate/effective_rate; END IF;
 is_sponsored:=EXISTS(SELECT 1 FROM gacha_inventory i WHERE i.api_key_id=NEW.api_key_id AND i.kind='trial_key');
 IF NOT is_sponsored AND NEW.actual_cost>0 THEN
  SELECT outstanding_credits INTO outstanding FROM platform_gift_balance_wallet WHERE user_id=NEW.user_id FOR UPDATE;
  gift_used:=LEAST(COALESCE(outstanding,0),NEW.actual_cost);
  IF gift_used>0 THEN UPDATE platform_gift_balance_wallet SET outstanding_credits=outstanding_credits-gift_used WHERE user_id=NEW.user_id; END IF;
 END IF;
 INSERT INTO platform_usage_benefits(usage_log_id,supplier_id,user_id,account_id,group_id,gift_balance_consumed,reference_cost,discount_credits,sponsored,created_at)
 VALUES(NEW.id,(SELECT p.id FROM platform_supplier_profiles p WHERE p.account_ids @> jsonb_build_array(NEW.account_id) ORDER BY p.id LIMIT 1),NEW.user_id,NEW.account_id,NEW.group_id,gift_used,ref_cost,GREATEST(0,ref_cost-NEW.actual_cost),EXISTS(SELECT 1 FROM gacha_inventory i WHERE i.api_key_id=NEW.api_key_id AND i.kind='trial_key'),NEW.created_at)
 ON CONFLICT(usage_log_id) DO NOTHING;
 RETURN NEW;
END; $$ LANGUAGE plpgsql;
CREATE TRIGGER platform_snapshot_usage_benefit AFTER INSERT ON usage_logs FOR EACH ROW EXECUTE FUNCTION platform_snapshot_usage_benefit();
ALTER TABLE gacha_prizes ADD CONSTRAINT gacha_prize_theme_config CHECK(kind<>'theme' OR reward_config IS NOT NULL);
ALTER TABLE gacha_inventory ADD CONSTRAINT gacha_inventory_theme_config CHECK(kind<>'theme' OR reward_config IS NOT NULL);
-- Finite disabled drafts: no active probability, user balance or billing change.
INSERT INTO gacha_prizes(preset_key,name,description,kind,color,icon,weight,stock,enabled,balance_units,reward_config) VALUES
 ('thanks','谢谢参与，下次再来','预设草稿，启用前核对概率','none','#64748b','star',700,700,FALSE,0,NULL),
 ('credits02','灵感补给 · 0.2 credits','预设草稿，启用前核对成本','balance','#0071e3','gift',70,70,FALSE,.2,NULL),
 ('credits1','创作加油 · 1 credit','预设草稿，启用前核对成本','balance','#0071e3','gift',5,5,FALSE,1,NULL),
 ('theme_forest','林间绿配色 · 30天','重复道具有效期可叠加','theme','#3c7755','star',40,40,FALSE,0,'{"palette_id":"forest","duration_seconds":2592000}'),
 ('theme_lavender','浅薰衣草配色 · 30天','重复道具有效期可叠加','theme','#8268a6','star',40,40,FALSE,0,'{"palette_id":"lavender","duration_seconds":2592000}'),
 ('theme_ocean','深海蓝配色 · 30天','重复道具有效期可叠加','theme','#207b9b','star',40,40,FALSE,0,'{"palette_id":"ocean","duration_seconds":2592000}'),
 ('theme_apricot','杏仁橙配色 · 30天','重复道具有效期可叠加','theme','#bc7841','star',40,40,FALSE,0,'{"palette_id":"apricot","duration_seconds":2592000}'),
 ('theme_graphite','石墨灰配色 · 30天','重复道具有效期可叠加','theme','#4f6477','star',40,40,FALSE,0,'{"palette_id":"graphite","duration_seconds":2592000}')
 ON CONFLICT(preset_key) WHERE preset_key<>'' DO NOTHING;
CREATE TABLE platform_supplier_sync_runs(supplier_id BIGINT NOT NULL REFERENCES platform_supplier_profiles(id),day DATE NOT NULL,slot TIMESTAMPTZ NOT NULL,status VARCHAR(16) NOT NULL DEFAULT 'running',message TEXT NOT NULL DEFAULT '',PRIMARY KEY(supplier_id,day,slot));
