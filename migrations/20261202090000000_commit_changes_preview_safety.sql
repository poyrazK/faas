-- adr: 20261112140000
-- +goose Up
ALTER TABLE commit_sources ADD COLUMN changes_manifest_managed boolean NOT NULL DEFAULT false;
CREATE TABLE commit_changes_receipt_usage (
 account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 receipt_count bigint NOT NULL CHECK (receipt_count >= 0),
 payload_bytes bigint NOT NULL CHECK (payload_bytes >= 0)
);
INSERT INTO commit_changes_receipt_usage(account_id,receipt_count,payload_bytes)
 SELECT account_id,count(*),sum(octet_length(convert_to(payload::text,'UTF8'))) FROM commit_receipts WHERE NOT counts_toward_commit_limit GROUP BY account_id;

-- +goose StatementBegin
CREATE FUNCTION commit_changes_receipt_capacity() RETURNS trigger LANGUAGE plpgsql
SET search_path = pg_catalog, pg_temp AS $usage$
BEGIN
 IF TG_OP = 'INSERT' THEN
  INSERT INTO public.commit_changes_receipt_usage AS usage(account_id,receipt_count,payload_bytes)
   SELECT account_id,count(*),sum(octet_length(convert_to(payload::text,'UTF8'))) FROM inserted WHERE NOT counts_toward_commit_limit GROUP BY account_id ORDER BY account_id
   ON CONFLICT(account_id) DO UPDATE SET receipt_count=usage.receipt_count+excluded.receipt_count,
     payload_bytes=usage.payload_bytes+excluded.payload_bytes;
 ELSE
  UPDATE public.commit_changes_receipt_usage usage SET receipt_count=usage.receipt_count-deleted.n,payload_bytes=usage.payload_bytes-deleted.bytes
  FROM (SELECT account_id,count(*) AS n,sum(octet_length(convert_to(payload::text,'UTF8'))) AS bytes
        FROM removed WHERE NOT counts_toward_commit_limit GROUP BY account_id) deleted
  WHERE usage.account_id=deleted.account_id;
 END IF;
 RETURN NULL;
END;
$usage$;
-- +goose StatementEnd

CREATE TRIGGER commit_changes_receipt_capacity_add AFTER INSERT ON commit_receipts
 REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION commit_changes_receipt_capacity();
CREATE TRIGGER commit_changes_receipt_capacity_remove AFTER DELETE ON commit_receipts
 REFERENCING OLD TABLE AS removed FOR EACH STATEMENT EXECUTE FUNCTION commit_changes_receipt_capacity();

-- +goose Down
DROP TRIGGER commit_changes_receipt_capacity_remove ON commit_receipts;
DROP TRIGGER commit_changes_receipt_capacity_add ON commit_receipts;
DROP FUNCTION commit_changes_receipt_capacity();
DROP TABLE commit_changes_receipt_usage;
ALTER TABLE commit_sources DROP COLUMN changes_manifest_managed;
