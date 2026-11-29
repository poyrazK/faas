-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';

-- +goose StatementBegin
DO $$ BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint
        WHERE conrelid = 'object_storage_multipart_uploads'::regclass
          AND conname = 'object_multipart_completion_conditions_v2'
    ) THEN
        ALTER TABLE object_storage_multipart_uploads
            ADD CONSTRAINT object_multipart_completion_conditions_v2 CHECK (
                octet_length(completion_if_match)<=256 AND completion_if_match !~ '[[:cntrl:]]'
                AND completion_if_none_match IN ('','*')
                AND (completion_if_match='' OR completion_if_none_match='')
                AND (state NOT IN ('initiating','active','completing') OR (completion_if_match='' AND completion_if_none_match=''))
                AND (state<>'completing_conditional' OR (
                    (part_count=0 OR fixed_admission) AND (completion_if_match<>'' OR completion_if_none_match<>'')
                ))
                AND (NOT fixed_admission OR
                    (state IN ('initiating','active','aborting','aborted') AND completion_if_match='' AND completion_if_none_match='') OR
                    (completion_if_match=coalesce(object_metadata->>'if_match','')
                        AND completion_if_none_match=coalesce(object_metadata->>'if_none_match',''))
                )
            ) NOT VALID;
    END IF;
END $$;
-- +goose StatementEnd

-- +goose Down
SET LOCAL lock_timeout = '5s';

ALTER TABLE object_storage_multipart_uploads
    DROP CONSTRAINT object_multipart_completion_conditions_v2;
