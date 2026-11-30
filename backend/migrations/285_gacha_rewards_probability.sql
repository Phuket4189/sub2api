-- Additive reward presentation and duplicate-theme wallet conversion. No new point currency.
ALTER TABLE gacha_config ADD COLUMN IF NOT EXISTS show_probabilities BOOLEAN NOT NULL DEFAULT TRUE;
ALTER TABLE gacha_draws ADD COLUMN IF NOT EXISTS converted_credits NUMERIC(20,8) NOT NULL DEFAULT 0 CHECK(converted_credits BETWEEN 0 AND 1000000) CHECK(converted_credits=0 OR (balance_units=converted_credits AND COALESCE(prize_snapshot->>'kind','')='theme' AND status='delivered'));

-- Record newly converted theme rewards in the same gift-wallet accounting as balance prizes.
-- Replacing the trigger function does not re-credit historical rows.
CREATE OR REPLACE FUNCTION platform_credit_gacha_balance() RETURNS TRIGGER AS $$
BEGIN
 IF NEW.status='delivered' AND NEW.balance_units>0 AND
  (NEW.prize_snapshot->>'kind'='balance' OR (NEW.prize_snapshot->>'kind'='theme' AND NEW.converted_credits>0)) THEN
  INSERT INTO platform_gift_balance_wallet(user_id,outstanding_credits) VALUES(NEW.user_id,NEW.balance_units)
  ON CONFLICT(user_id) DO UPDATE SET outstanding_credits=platform_gift_balance_wallet.outstanding_credits+EXCLUDED.outstanding_credits;
 END IF;
 RETURN NEW;
END; $$ LANGUAGE plpgsql;

-- Repair historically awarded themes which were not entered into inventory.
-- Preserve all valid earned items; do not retroactively convert duplicates or alter balances.
-- Validate snapshot shape before casting. Invalid snapshots remain in history for manual review.
INSERT INTO gacha_inventory(user_id,prize_id,draw_id,name,kind,status,reward_config,max_cost,created_at,updated_at)
SELECT d.user_id,d.prize_id,d.id,LEFT(COALESCE(NULLIF(d.prize_snapshot->>'name',''),'历史配色道具'),100),
 'theme','available',d.prize_snapshot->'reward_config',0,d.created_at,d.created_at
FROM gacha_draws d
WHERE d.prize_snapshot->>'kind'='theme' AND d.status='delivered' AND d.converted_credits=0
 AND jsonb_typeof(d.prize_snapshot->'reward_config')='object'
 AND d.prize_snapshot->'reward_config'->>'palette_id' IN ('forest','lavender','ocean','apricot','graphite')
 AND jsonb_typeof(d.prize_snapshot->'reward_config'->'duration_seconds')='number'
 AND CASE WHEN (d.prize_snapshot->'reward_config'->>'duration_seconds') ~ '^[0-9]{1,8}$'
  THEN (d.prize_snapshot->'reward_config'->>'duration_seconds')::bigint BETWEEN 86400 AND 31536000 ELSE FALSE END
 AND NOT EXISTS (SELECT 1 FROM gacha_inventory i WHERE i.draw_id=d.id)
ON CONFLICT(draw_id) DO NOTHING;
