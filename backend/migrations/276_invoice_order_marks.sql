-- Per-payment-order invoice ledger used by the user order history.
CREATE TABLE IF NOT EXISTS invoice_order_marks (
    order_id BIGINT PRIMARY KEY,
    user_id BIGINT NOT NULL,
    amount_fen BIGINT NOT NULL CHECK (amount_fen > 0),
    invoice_number VARCHAR(100) NOT NULL DEFAULT '',
    invoice_date VARCHAR(10) NOT NULL DEFAULT '',
    note VARCHAR(1000) NOT NULL DEFAULT '',
    marked_by BIGINT NOT NULL,
    marked_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS invoice_order_marks_user ON invoice_order_marks (user_id, order_id DESC);
