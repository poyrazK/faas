-- adr: 430
-- migration-compat: expand
-- +goose Up
SET LOCAL lock_timeout = '5s';
CREATE TABLE IF NOT EXISTS commit_receipt_account_usage (
 account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 receipt_count bigint NOT NULL CHECK (receipt_count >= 0)
);
CREATE TABLE IF NOT EXISTS commit_changes_receipt_usage (
 account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 receipt_count bigint NOT NULL CHECK (receipt_count >= 0),
 payload_bytes bigint NOT NULL CHECK (payload_bytes >= 0)
);
ALTER TABLE commit_receipts ADD COLUMN IF NOT EXISTS counts_toward_commit_limit boolean;

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION commit_classify_receipt_capacity() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp AS $$
BEGIN
 PERFORM set_config('search_path',format('pg_catalog, %I, pg_temp',TG_TABLE_SCHEMA),true);
 IF TG_OP = 'UPDATE' THEN
  IF (NEW.account_id,NEW.source_id) IS DISTINCT FROM (OLD.account_id,OLD.source_id)
    OR (OLD.counts_toward_commit_limit IS NOT NULL
      AND NEW.counts_toward_commit_limit IS DISTINCT FROM OLD.counts_toward_commit_limit) THEN
   RAISE EXCEPTION 'Commit receipt quota scope is immutable';
  END IF;
  IF NEW.counts_toward_commit_limit IS NOT DISTINCT FROM OLD.counts_toward_commit_limit THEN
   RETURN NEW;
  END IF;
 END IF;
 NEW.counts_toward_commit_limit := COALESCE((SELECT queue_name IS NULL FROM commit_sources
   WHERE account_id=NEW.account_id AND id=NEW.source_id), true);
 RETURN NEW;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER commit_classify_receipt_capacity
 BEFORE INSERT OR UPDATE OF account_id,source_id,counts_toward_commit_limit ON commit_receipts
 FOR EACH ROW EXECUTE FUNCTION commit_classify_receipt_capacity();

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION commit_adjust_receipt_capacity() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp AS $$
BEGIN
 PERFORM set_config('search_path',format('pg_catalog, %I, pg_temp',TG_TABLE_SCHEMA),true);
 IF TG_OP = 'INSERT' THEN
  INSERT INTO commit_receipt_account_usage AS usage(account_id,receipt_count)
   SELECT account_id,count(*) FROM inserted WHERE counts_toward_commit_limit GROUP BY account_id ORDER BY account_id
   ON CONFLICT(account_id) DO UPDATE SET receipt_count=usage.receipt_count+excluded.receipt_count;
  INSERT INTO commit_changes_receipt_usage AS usage(account_id,receipt_count,payload_bytes)
   SELECT account_id,count(*),sum(octet_length(convert_to(payload::text,'UTF8')))
    FROM inserted WHERE NOT counts_toward_commit_limit GROUP BY account_id ORDER BY account_id
   ON CONFLICT(account_id) DO UPDATE SET receipt_count=usage.receipt_count+excluded.receipt_count,
     payload_bytes=usage.payload_bytes+excluded.payload_bytes;
 ELSIF TG_OP='UPDATE' THEN
  INSERT INTO commit_receipt_account_usage AS usage(account_id,receipt_count)
   SELECT n.account_id,count(*) FROM inserted n WHERE n.counts_toward_commit_limit
     AND EXISTS (SELECT 1 FROM removed o WHERE o.id=n.id AND o.counts_toward_commit_limit IS NULL)
   GROUP BY n.account_id ORDER BY n.account_id
   ON CONFLICT(account_id) DO UPDATE SET receipt_count=usage.receipt_count+excluded.receipt_count;
  INSERT INTO commit_changes_receipt_usage AS usage(account_id,receipt_count,payload_bytes)
   SELECT n.account_id,count(*),sum(octet_length(convert_to(n.payload::text,'UTF8')))
    FROM inserted n WHERE NOT n.counts_toward_commit_limit
     AND EXISTS (SELECT 1 FROM removed o WHERE o.id=n.id AND o.counts_toward_commit_limit IS NULL)
   GROUP BY n.account_id ORDER BY n.account_id
   ON CONFLICT(account_id) DO UPDATE SET receipt_count=usage.receipt_count+excluded.receipt_count,
     payload_bytes=usage.payload_bytes+excluded.payload_bytes;
 ELSE
  UPDATE commit_receipt_account_usage usage SET receipt_count=usage.receipt_count-deleted.n
   FROM (SELECT account_id,count(*) AS n FROM removed WHERE counts_toward_commit_limit GROUP BY account_id) deleted
   WHERE usage.account_id=deleted.account_id;
  UPDATE commit_changes_receipt_usage usage SET receipt_count=usage.receipt_count-deleted.n,payload_bytes=usage.payload_bytes-deleted.bytes
   FROM (SELECT account_id,count(*) AS n,sum(octet_length(convert_to(payload::text,'UTF8'))) AS bytes
     FROM removed WHERE NOT counts_toward_commit_limit GROUP BY account_id) deleted
   WHERE usage.account_id=deleted.account_id;
 END IF;
 RETURN NULL;
END;
$$;
-- +goose StatementEnd
CREATE OR REPLACE TRIGGER commit_receipt_capacity_add AFTER INSERT ON commit_receipts
 REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION commit_adjust_receipt_capacity();
CREATE OR REPLACE TRIGGER commit_receipt_capacity_backfill AFTER UPDATE ON commit_receipts
 REFERENCING NEW TABLE AS inserted OLD TABLE AS removed FOR EACH STATEMENT EXECUTE FUNCTION commit_adjust_receipt_capacity();
CREATE OR REPLACE TRIGGER commit_receipt_capacity_remove AFTER DELETE ON commit_receipts
 REFERENCING OLD TABLE AS removed FOR EACH STATEMENT EXECUTE FUNCTION commit_adjust_receipt_capacity();

-- +goose Down
DROP TRIGGER commit_receipt_capacity_remove ON commit_receipts;
DROP TRIGGER commit_receipt_capacity_backfill ON commit_receipts;
DROP TRIGGER commit_receipt_capacity_add ON commit_receipts;
DROP TRIGGER commit_classify_receipt_capacity ON commit_receipts;
DROP FUNCTION commit_adjust_receipt_capacity();
DROP FUNCTION commit_classify_receipt_capacity();
ALTER TABLE commit_receipts DROP COLUMN counts_toward_commit_limit;
DROP TABLE commit_changes_receipt_usage;
DROP TABLE commit_receipt_account_usage;
