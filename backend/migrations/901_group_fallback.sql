-- Local group fallback uses versioned metadata in existing model_routing JSONB.
-- Native migrations (including 251_intelligent_quality_guard.sql) remain intact.
-- Missing key disables fallback. Admin DTO exposes a separate fallback object.
-- Layout: "__group_fallback_v1__": [account_id, response_start_timeout_seconds].
-- Current membership, quality/availability, model and protocol checks remain in
-- the normal scheduler; this constraint validates only persisted configuration.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'groups'::regclass AND conname = 'groups_fallback_v1_shape'
    ) THEN
        ALTER TABLE groups ADD CONSTRAINT groups_fallback_v1_shape CHECK (
          CASE WHEN model_routing ? '__group_fallback_v1__' THEN
            CASE WHEN jsonb_typeof(model_routing -> '__group_fallback_v1__') = 'array' THEN
              CASE WHEN jsonb_array_length(model_routing -> '__group_fallback_v1__') = 2
                AND (model_routing -> '__group_fallback_v1__' -> 0)::text ~ '^[1-9][0-9]*$'
                AND (model_routing -> '__group_fallback_v1__' -> 1)::text ~ '^[0-9]+$'
              THEN (model_routing -> '__group_fallback_v1__' ->> 0)::numeric <= 9223372036854775807
                AND (model_routing -> '__group_fallback_v1__' ->> 1)::numeric <= 600
              ELSE FALSE END
            ELSE FALSE END
          ELSE TRUE END
        );
    END IF;
END $$;
