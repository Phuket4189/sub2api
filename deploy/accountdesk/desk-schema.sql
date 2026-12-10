-- Executed in one transaction by accountdesk migrate, only on a new private DB.
DO $$ BEGIN
    IF current_database() <> 'accountdesk' OR EXISTS (
        SELECT FROM pg_catalog.pg_class c JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
        WHERE c.relkind IN ('r','p','f','v','m') AND left(n.nspname, 3) <> 'pg_'
          AND n.nspname <> 'information_schema'
    ) THEN RAISE EXCEPTION 'expected an empty dedicated accountdesk database'; END IF;
END $$;

CREATE TABLE public.account_desk_intake (
    id BIGSERIAL PRIMARY KEY,
    owner_id BIGINT NOT NULL CHECK (owner_id > 0),
    account VARCHAR(256) NOT NULL,
    account_key TEXT COLLATE "C" NOT NULL,
    note TEXT NOT NULL DEFAULT '',
    has_mailbox BOOLEAN NOT NULL,
    sealed_material TEXT NOT NULL CHECK (sealed_material <> ''),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner_id, account_key)
);
CREATE INDEX account_desk_intake_owner_id_idx ON public.account_desk_intake(owner_id, id DESC);
CREATE TABLE public.accountdesk_schema_version (
    singleton BOOLEAN PRIMARY KEY CHECK (singleton),
    version INTEGER NOT NULL CHECK (version > 0)
);
INSERT INTO public.accountdesk_schema_version VALUES (true, 1);
