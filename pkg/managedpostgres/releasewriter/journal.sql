-- Install explicitly in the isolated control plane used by this workflow.
-- Do not run DDL on the managed customer database.
CREATE TABLE single_writer_release_intents (
    id uuid PRIMARY KEY,
    app_id uuid NOT NULL,
    database_id uuid NOT NULL,
    phase text NOT NULL CHECK (phase IN ('reserved','fenced','retired','delivered','published')),
    receipt jsonb NOT NULL CHECK (jsonb_typeof(receipt) = 'object')
);
CREATE UNIQUE INDEX single_writer_release_active_app
    ON single_writer_release_intents (app_id) WHERE phase <> 'published';
CREATE UNIQUE INDEX single_writer_release_active_database
    ON single_writer_release_intents (database_id) WHERE phase <> 'published';
