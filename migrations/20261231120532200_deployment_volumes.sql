-- filename: 20261231120532200_deployment_volumes.sql
-- migration-compat: expand

-- +goose Up
-- The foreign keys lock the tables they name briefly.
SET LOCAL lock_timeout = '5s';

-- ADR-20261228093500 §2: the versions a deployment reads, fixed when it was
-- created. The volume and version have no foreign key: a deployment too old
-- to be rolled back to outlives them.
CREATE TABLE IF NOT EXISTS deployment_volume_attachments (
 deployment_id uuid NOT NULL REFERENCES deployments(id) ON DELETE CASCADE,
 volume_id uuid NOT NULL,
 account_id uuid NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
 version_id uuid NOT NULL,
 mount_path text NOT NULL CHECK (char_length(mount_path) BETWEEN 2 AND 255 AND mount_path ~ '^/'),
 position smallint NOT NULL CHECK (position BETWEEN 0 AND 15),
 created_at timestamptz NOT NULL DEFAULT now(),
 PRIMARY KEY (deployment_id, volume_id),
 UNIQUE (deployment_id, mount_path)
);
CREATE INDEX IF NOT EXISTS deployment_volume_attachments_version ON deployment_volume_attachments (version_id);
CREATE INDEX IF NOT EXISTS deployment_volume_attachments_volume ON deployment_volume_attachments (volume_id);
COMMENT ON TABLE deployment_volume_attachments IS 'ADR-20261228093500 §2: the volume versions a deployment reads, fixed at its creation.';

-- §2: every path that makes a deployment (a deploy, a retry, a runtime
-- upgrade, a promotion) resolves its versions here, in the transaction that
-- creates it. The share lock and the sweep's own lock on the version keep a
-- resolved version from being deleted meanwhile.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION resolve_deployment_volumes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 a record;
 resolved uuid;
BEGIN
 FOR a IN SELECT x.volume_id, x.mount_path, x.position, p.account_id, v.name, coalesce(x.version_id, v.latest_version_id) AS version_id
            FROM app_volume_attachments x JOIN apps p ON p.id=x.app_id JOIN sandbox_named_volumes v ON v.id=x.volume_id
           WHERE x.app_id=NEW.app_id ORDER BY x.position LOOP
  SELECT r.id INTO resolved FROM sandbox_named_volume_versions r
   WHERE r.id=a.version_id AND r.volume_id=a.volume_id AND r.account_id=a.account_id AND r.state='stored' FOR SHARE;
  IF resolved IS NULL THEN
   RAISE EXCEPTION 'volume % has no stored version to deploy with', a.name
    USING ERRCODE='check_violation', CONSTRAINT='deployment_volume_version_missing', DETAIL=a.name;
  END IF;
  INSERT INTO deployment_volume_attachments (deployment_id, volume_id, account_id, version_id, mount_path, position)
   VALUES (NEW.id, a.volume_id, a.account_id, resolved, a.mount_path, a.position);
 END LOOP;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER deployment_resolve_volumes AFTER INSERT ON deployments FOR EACH ROW EXECUTE FUNCTION resolve_deployment_volumes();

-- A superseded deployment serves again only with the versions it had.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION require_deployment_volumes() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
 a record;
BEGIN
 FOR a IN SELECT x.version_id, x.volume_id FROM deployment_volume_attachments x WHERE x.deployment_id=NEW.id ORDER BY x.version_id LOOP
  PERFORM 1 FROM sandbox_named_volume_versions r WHERE r.id=a.version_id AND r.state='stored' FOR SHARE;
  IF NOT FOUND THEN
   RAISE EXCEPTION 'a volume version deployment % reads is gone', NEW.id
    USING ERRCODE='check_violation', CONSTRAINT='deployment_volume_version_gone',
     DETAIL=coalesce((SELECT v.name FROM sandbox_named_volumes v WHERE v.id=a.volume_id), a.volume_id::text);
  END IF;
 END LOOP;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER deployment_require_volumes BEFORE UPDATE OF status ON deployments FOR EACH ROW
 WHEN (OLD.status='superseded' AND NEW.status NOT IN ('superseded', 'failed', 'cancelled'))
 EXECUTE FUNCTION require_deployment_volumes();

-- +goose Down
DROP TRIGGER IF EXISTS deployment_require_volumes ON deployments;
DROP FUNCTION IF EXISTS require_deployment_volumes();
DROP TRIGGER IF EXISTS deployment_resolve_volumes ON deployments;
DROP FUNCTION IF EXISTS resolve_deployment_volumes();
DROP TABLE IF EXISTS deployment_volume_attachments;
