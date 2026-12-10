CREATE TABLE account_desk_platform_credentials (
    id BIGSERIAL PRIMARY KEY,
    owner_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    label VARCHAR(128) NOT NULL,
    redacted_value VARCHAR(128) NOT NULL,
    projects JSONB NOT NULL DEFAULT '[]'::jsonb,
    sealed_key TEXT NOT NULL CHECK (sealed_key <> ''),
    verified_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (jsonb_typeof(projects) = 'array')
);
CREATE INDEX account_desk_platform_cred_owner_idx
    ON account_desk_platform_credentials(owner_id, id DESC);

CREATE TABLE account_desk_project_keys (
    id BIGSERIAL PRIMARY KEY,
    owner_id BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    credential_id BIGINT NOT NULL REFERENCES account_desk_platform_credentials(id) ON DELETE CASCADE,
    project_id VARCHAR(128) NOT NULL,
    name VARCHAR(64) NOT NULL,
    redacted_value VARCHAR(128) NOT NULL,
    sealed_key TEXT NOT NULL CHECK (sealed_key <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX account_desk_project_keys_owner_idx
    ON account_desk_project_keys(owner_id, id DESC);
