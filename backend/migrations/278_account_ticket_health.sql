ALTER TABLE accounts
    ADD COLUMN ticket_health_streak integer NOT NULL DEFAULT 0 CHECK (ticket_health_streak >= 0),
    ADD COLUMN ticket_health_auto_paused boolean NOT NULL DEFAULT false,
    ADD COLUMN ticket_health_reset_at timestamptz;

-- The hour tag prevents a late completion from overwriting a newer generation
-- of the same slot. The primary key and check bound storage per account.
CREATE TABLE account_ticket_health_buckets (
    account_id bigint NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    slot smallint NOT NULL CHECK (slot BETWEEN 0 AND 5),
    hour_start timestamptz NOT NULL,
    issued bigint NOT NULL DEFAULT 0,
    stable bigint NOT NULL DEFAULT 0,
    anomaly bigint NOT NULL DEFAULT 0,
    unknown bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (account_id, slot)
);

-- Cover single-account, bulk and direct SQL re-enables, under the same account
-- row lock as observation writes. Keep history but discard old in-flight work.
CREATE FUNCTION reset_account_ticket_health() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.ticket_health_streak := 0;
    NEW.ticket_health_auto_paused := false;
    NEW.ticket_health_reset_at := clock_timestamp();
    RETURN NEW;
END;
$$;

CREATE TRIGGER reset_account_ticket_health_on_reenable
    BEFORE UPDATE OF schedulable ON accounts FOR EACH ROW
    WHEN (OLD.schedulable = false AND NEW.schedulable = true)
    EXECUTE FUNCTION reset_account_ticket_health();
