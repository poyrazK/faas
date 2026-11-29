-- +goose Up
ALTER TABLE canary_cache_preparations
    ADD COLUMN checks_passed_at timestamptz,
    ADD COLUMN prestaged boolean NOT NULL DEFAULT false;
UPDATE canary_cache_preparations SET checks_passed_at = requested_at;
DROP INDEX canary_cache_preparations_requested_idx;
CREATE INDEX canary_cache_preparations_checks_passed_idx ON canary_cache_preparations (checks_passed_at)
    WHERE checks_passed_at IS NOT NULL;

DROP TRIGGER canary_cache_hold_notice ON canary_cache_preparations;
CREATE TRIGGER canary_cache_hold_notice AFTER UPDATE OF state ON canary_cache_preparations
    FOR EACH ROW WHEN (NEW.state = 'failed' AND OLD.state <> 'failed' AND NEW.policy = 'hold'
        AND NEW.checks_passed_at IS NOT NULL AND NOT NEW.prestaged)
    EXECUTE FUNCTION enqueue_canary_cache_hold_notice();

-- +goose Down
DROP TRIGGER canary_cache_hold_notice ON canary_cache_preparations;
CREATE TRIGGER canary_cache_hold_notice AFTER UPDATE OF state ON canary_cache_preparations
    FOR EACH ROW WHEN (NEW.state = 'failed' AND OLD.state <> 'failed' AND NEW.policy = 'hold')
    EXECUTE FUNCTION enqueue_canary_cache_hold_notice();
DELETE FROM canary_cache_preparations WHERE checks_passed_at IS NULL;
DROP INDEX canary_cache_preparations_checks_passed_idx;
CREATE INDEX canary_cache_preparations_requested_idx ON canary_cache_preparations (requested_at);
ALTER TABLE canary_cache_preparations DROP COLUMN checks_passed_at, DROP COLUMN prestaged;
