ALTER TABLE invoice_requests ADD COLUMN IF NOT EXISTS pdf_filename TEXT NOT NULL DEFAULT '';
CREATE TABLE IF NOT EXISTS invoice_pdf_files (
 request_id BIGINT PRIMARY KEY REFERENCES invoice_requests(id),
 content BYTEA NOT NULL CHECK (octet_length(content) BETWEEN 10 AND 10485760),
 sha256 TEXT NOT NULL,
 uploaded_by BIGINT NOT NULL,
 uploaded_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
