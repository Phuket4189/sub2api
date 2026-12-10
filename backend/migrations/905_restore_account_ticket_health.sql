-- Restore passive ticket health independently of the imported backend's numbering.
-- Earlier main deployments may already contain the table and columns.
ALTER TABLE accounts
    ADD COLUMN IF NOT EXISTS ticket_health_streak integer NOT NULL DEFAULT 0 CHECK (ticket_health_streak >= 0),
    ADD COLUMN IF NOT EXISTS ticket_health_auto_paused boolean NOT NULL DEFAULT false,
    ADD COLUMN IF NOT EXISTS ticket_health_reset_at timestamptz;

CREATE TABLE IF NOT EXISTS account_ticket_health_buckets (
    account_id bigint NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    slot smallint NOT NULL CHECK (slot BETWEEN 0 AND 5),
    hour_start timestamptz NOT NULL,
    issued bigint NOT NULL DEFAULT 0,
    stable bigint NOT NULL DEFAULT 0,
    anomaly bigint NOT NULL DEFAULT 0,
    unknown bigint NOT NULL DEFAULT 0,
    PRIMARY KEY (account_id, slot)
);

CREATE OR REPLACE FUNCTION reset_account_ticket_health() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    NEW.ticket_health_streak := 0;
    NEW.ticket_health_auto_paused := false;
    NEW.ticket_health_reset_at := clock_timestamp();
    RETURN NEW;
END;
$$;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger
        WHERE tgrelid = 'accounts'::regclass
          AND tgname = 'reset_account_ticket_health_on_reenable'
          AND NOT tgisinternal
    ) THEN
        CREATE TRIGGER reset_account_ticket_health_on_reenable
            BEFORE UPDATE OF schedulable ON accounts FOR EACH ROW
            WHEN (OLD.schedulable = false AND NEW.schedulable = true)
            EXECUTE FUNCTION reset_account_ticket_health();
    END IF;
END;
$$;
