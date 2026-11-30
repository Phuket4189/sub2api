-- Native invoice application ledger. Payments alone are not invoice entitlement.
-- Balance consumption is automatically checked against verified
-- net CNY payments; the operator defines one balance unit as one CNY.
CREATE TABLE IF NOT EXISTS invoice_settings (
    id SMALLINT PRIMARY KEY CHECK (id = 1),
    enabled BOOLEAN NOT NULL DEFAULT FALSE,
    planned_provider VARCHAR(32) NOT NULL DEFAULT 'baiwang' CHECK (planned_provider = 'baiwang'),
    seller_name VARCHAR(200) NOT NULL DEFAULT '',
    seller_tax_id VARCHAR(32) NOT NULL DEFAULT '',
    notice VARCHAR(1000) NOT NULL DEFAULT '',
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
INSERT INTO invoice_settings (id) VALUES (1) ON CONFLICT (id) DO NOTHING;

CREATE TABLE IF NOT EXISTS invoice_titles (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL,
    kind VARCHAR(16) NOT NULL CHECK (kind IN ('enterprise', 'personal')),
    name VARCHAR(200) NOT NULL,
    tax_id VARCHAR(32) NOT NULL DEFAULT '',
    email VARCHAR(254) NOT NULL DEFAULT '',
    archived BOOLEAN NOT NULL DEFAULT FALSE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS invoice_titles_owner ON invoice_titles (user_id, archived, id);

CREATE TABLE IF NOT EXISTS invoice_sources (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL,
    reference VARCHAR(100) NOT NULL,
    description VARCHAR(500) NOT NULL,
    evidence_ref VARCHAR(300) NOT NULL,
    currency VARCHAR(3) NOT NULL DEFAULT 'CNY' CHECK (currency = 'CNY'),
    amount_fen BIGINT NOT NULL CHECK (amount_fen >= 0 AND amount_fen <= 1000000000000),
    reserved_fen BIGINT NOT NULL DEFAULT 0 CHECK (reserved_fen >= 0),
    issued_fen BIGINT NOT NULL DEFAULT 0 CHECK (issued_fen >= 0),
    status VARCHAR(16) NOT NULL DEFAULT 'active' CHECK (status IN ('active', 'revoked')),
    created_by BIGINT NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, reference),
    CHECK (reserved_fen <= amount_fen AND issued_fen <= amount_fen - reserved_fen),
    CHECK (status = 'active' OR (reserved_fen = 0 AND issued_fen = 0))
);
CREATE INDEX IF NOT EXISTS invoice_sources_owner ON invoice_sources (user_id, id DESC);

CREATE TABLE IF NOT EXISTS invoice_requests (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL,
    request_no VARCHAR(64) NOT NULL UNIQUE,
    idempotency_key VARCHAR(80) NOT NULL,
    payload_hash VARCHAR(64) NOT NULL,
    title_snapshot JSONB NOT NULL,
    seller_snapshot JSONB NOT NULL,
    currency VARCHAR(3) NOT NULL DEFAULT 'CNY' CHECK (currency = 'CNY'),
    amount_fen BIGINT NOT NULL CHECK (amount_fen > 0 AND amount_fen <= 1000000000000),
    status VARCHAR(32) NOT NULL DEFAULT 'pending_review' CHECK (status IN
        ('pending_review', 'approved_waiting_provider', 'cancelled', 'rejected',
         'submitting', 'processing', 'result_unknown', 'issued', 'red_pending', 'red_issued')),
    review_note VARCHAR(1000) NOT NULL DEFAULT '',
    reviewed_by BIGINT,
    reviewed_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (user_id, idempotency_key)
);
CREATE INDEX IF NOT EXISTS invoice_requests_owner ON invoice_requests (user_id, id DESC);
CREATE INDEX IF NOT EXISTS invoice_requests_status ON invoice_requests (status, id DESC);

CREATE TABLE IF NOT EXISTS invoice_allocations (
    request_id BIGINT NOT NULL REFERENCES invoice_requests(id),
    source_id BIGINT NOT NULL REFERENCES invoice_sources(id),
    amount_fen BIGINT NOT NULL CHECK (amount_fen > 0 AND amount_fen <= 1000000000000),
    PRIMARY KEY (request_id, source_id)
);

-- Fiscal records and immutable snapshots deliberately survive account deletion.
CREATE TABLE IF NOT EXISTS invoice_audit_events (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT,
    actor_id BIGINT NOT NULL,
    action VARCHAR(40) NOT NULL,
    object_id BIGINT,
    detail JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS invoice_audit_owner ON invoice_audit_events (user_id, id DESC);
