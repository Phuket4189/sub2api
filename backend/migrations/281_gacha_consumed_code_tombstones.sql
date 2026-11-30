-- User cleanup deletes draw history. Keep a non-personal consumed-code tombstone
-- so cleanup neither fails a foreign key nor makes an issued code drawable again.
ALTER TABLE gacha_codes DROP CONSTRAINT IF EXISTS gacha_codes_draw_id_fkey;
CREATE OR REPLACE FUNCTION gacha_forget_deleted_draw_code() RETURNS TRIGGER AS $$
BEGIN
 UPDATE gacha_codes SET secret='' WHERE draw_id=OLD.id;
 RETURN OLD;
END;
$$ LANGUAGE plpgsql;
DROP TRIGGER IF EXISTS gacha_forget_draw_code ON gacha_draws;
CREATE TRIGGER gacha_forget_draw_code AFTER DELETE ON gacha_draws
 FOR EACH ROW EXECUTE FUNCTION gacha_forget_deleted_draw_code();
