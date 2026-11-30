-- Existing tickets remain private. Publication is explicit for newly created issues.
ALTER TABLE support_tickets ADD COLUMN IF NOT EXISTS is_public BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE support_tickets ADD COLUMN IF NOT EXISTS kind VARCHAR(16) NOT NULL DEFAULT 'question';
CREATE INDEX IF NOT EXISTS idx_support_tickets_public_updated ON support_tickets(updated_at DESC, id DESC) WHERE is_public;
