-- Additive ledger columns for the operator layout. Safe on an existing v1 store:
-- every column is nullable or has a default, and re-running is a no-op.
ALTER TABLE public.account_desk_intake
    ADD COLUMN IF NOT EXISTS recharge_cards INTEGER CHECK (recharge_cards IS NULL OR recharge_cards >= 0),
    ADD COLUMN IF NOT EXISTS stock_status TEXT NOT NULL DEFAULT 'in_stock'
        CHECK (stock_status IN ('in_stock','out_stock','reserved','retired')),
    ADD COLUMN IF NOT EXISTS cost_cents BIGINT,
    ADD COLUMN IF NOT EXISTS revenue_cents BIGINT,
    ADD COLUMN IF NOT EXISTS admin_note TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS quota_5h_percent DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS quota_7d_percent DOUBLE PRECISION,
    ADD COLUMN IF NOT EXISTS quota_checked_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS admin_key_count INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS project_key_count INTEGER NOT NULL DEFAULT 0;

UPDATE public.accountdesk_schema_version SET version = 2 WHERE singleton;
