-- +goose Up
ALTER TABLE object_storage_multipart_uploads
    DROP CONSTRAINT object_multipart_completion_conditions,
    ADD CONSTRAINT object_multipart_completion_conditions CHECK (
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
    );

-- +goose Down
-- +goose StatementBegin
DO $$ BEGIN
    IF EXISTS (SELECT 1 FROM object_storage_multipart_uploads WHERE fixed_admission
        AND (object_metadata ? 'if_match' OR object_metadata ? 'if_none_match')
        AND state NOT IN ('completed','aborted')) THEN
        RAISE EXCEPTION 'Settle guarded management multipart uploads before rollback';
    END IF;
END $$;
-- +goose StatementEnd
ALTER TABLE object_storage_multipart_uploads
    DROP CONSTRAINT object_multipart_completion_conditions,
    ADD CONSTRAINT object_multipart_completion_conditions CHECK (
        octet_length(completion_if_match)<=256 AND completion_if_match !~ '[[:cntrl:]]'
        AND completion_if_none_match IN ('','*')
        AND (completion_if_match='' OR completion_if_none_match='')
        AND (state NOT IN ('initiating','active','completing') OR (completion_if_match='' AND completion_if_none_match=''))
        AND (state<>'completing_conditional' OR (part_count=0 AND (completion_if_match<>'' OR completion_if_none_match<>'')))
    );
