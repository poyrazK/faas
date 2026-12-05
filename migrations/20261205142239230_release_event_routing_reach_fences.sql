-- migration-compat: expand

-- +goose Up
-- +goose StatementBegin
SET LOCAL lock_timeout = '5s';

CREATE OR REPLACE TRIGGER release_event_routing_membership_fence
    AFTER INSERT OR DELETE OR UPDATE OF account_id, org_id, role, removed_at ON org_memberships
    FOR EACH ROW EXECUTE FUNCTION advance_release_event_routing_fence();
CREATE OR REPLACE TRIGGER release_event_routing_org_fence
    AFTER UPDATE OF personal_org, deleted_pending, status ON orgs
    FOR EACH ROW WHEN ((OLD.personal_org, OLD.deleted_pending, OLD.status)
        IS DISTINCT FROM (NEW.personal_org, NEW.deleted_pending, NEW.status))
    EXECUTE FUNCTION advance_release_event_routing_fence();
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER release_event_routing_org_fence ON orgs;
DROP TRIGGER release_event_routing_membership_fence ON org_memberships;
-- +goose StatementEnd
