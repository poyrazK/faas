-- adr: 430
-- +goose Up
ALTER TABLE commit_sources
 ALTER COLUMN app_id DROP NOT NULL,
 DROP CONSTRAINT commit_sources_app_id_fkey,
 ADD CONSTRAINT commit_sources_app_id_fkey FOREIGN KEY (app_id) REFERENCES apps(id) ON DELETE SET NULL,
 ADD CONSTRAINT commit_sources_detached_paused CHECK
   (app_id IS NOT NULL OR (NOT enabled AND sealed_connection IS NULL AND relay_poll_token IS NULL));

-- +goose StatementBegin
CREATE FUNCTION commit_pause_detached_source() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 NEW.enabled := false;
 NEW.sealed_connection := NULL;
 NEW.credential_revision := OLD.credential_revision + 1;
 NEW.relay_poll_token := NULL;
 NEW.relay_status := 'unconfigured';
 NEW.last_checked_at := NULL;
 NEW.pending_events := NULL;
 NEW.blocked_events := NULL;
 NEW.oldest_pending_at := NULL;
 NEW.cleanup_eligible_events := NULL;
 NEW.cleanup_observed_at := NULL;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER commit_pause_detached_source BEFORE UPDATE OF app_id ON commit_sources
 FOR EACH ROW WHEN (OLD.app_id IS NOT NULL AND NEW.app_id IS NULL) EXECUTE FUNCTION commit_pause_detached_source();

ALTER TABLE commit_receipts ADD COLUMN counts_toward_commit_limit boolean NOT NULL DEFAULT true;
UPDATE commit_receipts r SET counts_toward_commit_limit=false
 FROM commit_sources s WHERE (s.account_id,s.id)=(r.account_id,r.source_id) AND s.queue_name IS NOT NULL;

CREATE TABLE commit_receipt_account_usage (
 account_id uuid PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
 receipt_count bigint NOT NULL CHECK (receipt_count >= 0)
);
INSERT INTO commit_receipt_account_usage(account_id,receipt_count)
 SELECT account_id,count(*) FROM commit_receipts WHERE counts_toward_commit_limit GROUP BY account_id;

-- +goose StatementBegin
CREATE FUNCTION commit_classify_receipt_capacity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP = 'INSERT' THEN
  NEW.counts_toward_commit_limit := COALESCE((SELECT queue_name IS NULL FROM public.commit_sources
   WHERE account_id=NEW.account_id AND id=NEW.source_id), true);
 ELSIF (NEW.account_id,NEW.source_id,NEW.counts_toward_commit_limit)
    IS DISTINCT FROM (OLD.account_id,OLD.source_id,OLD.counts_toward_commit_limit) THEN
  RAISE EXCEPTION 'Commit receipt quota scope is immutable';
 END IF;
 RETURN NEW;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER commit_classify_receipt_capacity
 BEFORE INSERT OR UPDATE OF account_id,source_id,counts_toward_commit_limit ON commit_receipts
 FOR EACH ROW EXECUTE FUNCTION commit_classify_receipt_capacity();

-- +goose StatementBegin
CREATE FUNCTION commit_account_receipt_capacity() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
 IF TG_OP = 'INSERT' THEN
  INSERT INTO public.commit_receipt_account_usage AS usage(account_id,receipt_count)
   SELECT account_id,count(*) FROM inserted WHERE counts_toward_commit_limit GROUP BY account_id ORDER BY account_id
   ON CONFLICT(account_id) DO UPDATE SET receipt_count=usage.receipt_count+excluded.receipt_count;
 ELSE
  UPDATE public.commit_receipt_account_usage usage SET receipt_count=usage.receipt_count-deleted.count
  FROM (SELECT account_id,count(*) FROM removed WHERE counts_toward_commit_limit GROUP BY account_id) deleted
  WHERE usage.account_id=deleted.account_id;
 END IF;
 RETURN NULL;
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER commit_account_receipt_capacity_add AFTER INSERT ON commit_receipts
 REFERENCING NEW TABLE AS inserted FOR EACH STATEMENT EXECUTE FUNCTION commit_account_receipt_capacity();
CREATE TRIGGER commit_account_receipt_capacity_remove AFTER DELETE ON commit_receipts
 REFERENCING OLD TABLE AS removed FOR EACH STATEMENT EXECUTE FUNCTION commit_account_receipt_capacity();

-- +goose Down
DROP TRIGGER commit_account_receipt_capacity_remove ON commit_receipts;
DROP TRIGGER commit_account_receipt_capacity_add ON commit_receipts;
DROP TRIGGER commit_classify_receipt_capacity ON commit_receipts;
DROP FUNCTION commit_account_receipt_capacity();
DROP FUNCTION commit_classify_receipt_capacity();
DROP TABLE commit_receipt_account_usage;
ALTER TABLE commit_receipts DROP COLUMN counts_toward_commit_limit;

-- A downgrade requires restoring detached sources first. Setting NOT NULL
-- fails atomically if any source history would otherwise be lost.
DROP TRIGGER commit_pause_detached_source ON commit_sources;
DROP FUNCTION commit_pause_detached_source();
ALTER TABLE commit_sources
 DROP CONSTRAINT commit_sources_detached_paused,
 ALTER COLUMN app_id SET NOT NULL,
 DROP CONSTRAINT commit_sources_app_id_fkey,
 ADD CONSTRAINT commit_sources_app_id_fkey FOREIGN KEY (app_id) REFERENCES apps(id) ON DELETE CASCADE;
