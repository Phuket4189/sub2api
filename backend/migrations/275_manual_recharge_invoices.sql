-- Additive migration; preserve existing requests and immutable allocations.
ALTER TABLE invoice_requests ADD COLUMN IF NOT EXISTS invoice_number VARCHAR(100) NOT NULL DEFAULT '';
ALTER TABLE invoice_requests ADD COLUMN IF NOT EXISTS invoice_date VARCHAR(10) NOT NULL DEFAULT '';
ALTER TABLE invoice_requests ADD COLUMN IF NOT EXISTS issued_by BIGINT;
ALTER TABLE invoice_requests ADD COLUMN IF NOT EXISTS issued_at TIMESTAMPTZ;
CREATE UNIQUE INDEX IF NOT EXISTS invoice_requests_manual_number ON invoice_requests ((seller_snapshot->>'tax_id'),invoice_number) WHERE invoice_number<>'';
