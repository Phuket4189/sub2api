-- Additive: old aggregate invoices retain an empty order snapshot.
ALTER TABLE invoice_requests ADD COLUMN IF NOT EXISTS orders_snapshot JSONB NOT NULL DEFAULT '[]'::jsonb;
CREATE TABLE IF NOT EXISTS admin_message_reads (
    actor_id BIGINT NOT NULL,
    kind TEXT NOT NULL CHECK (kind IN ('ticket','invoice')),
    object_id BIGINT NOT NULL,
    version BIGINT NOT NULL CHECK (version > 0),
    read_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (actor_id,kind,object_id)
);
