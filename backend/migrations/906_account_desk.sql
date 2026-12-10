CREATE TABLE account_desk_entries (
    id BIGSERIAL PRIMARY KEY,
    owner_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name VARCHAR(128) NOT NULL,
    identity_hash CHAR(64) NOT NULL UNIQUE,
    status TEXT NOT NULL CHECK (status IN ('staged','checked','expired','error','reauth_required','published')),
    error_code TEXT NOT NULL DEFAULT '',
    ciphertext TEXT NOT NULL DEFAULT '',
    checked_at TIMESTAMPTZ,
    -- Keep the receipt even if the account is subsequently deleted.
    published_account_id BIGINT,
    revision BIGINT NOT NULL DEFAULT 1,
    CHECK ((status='published') = (published_account_id IS NOT NULL)),
    CHECK (status NOT IN ('published','reauth_required') OR ciphertext='')
);
CREATE INDEX account_desk_owner_idx ON account_desk_entries(owner_id,id DESC);
