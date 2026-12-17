//go:build !no_pg

package state_test

import (
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPgDeploymentCreationRetriesAbortedCommit(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	accountID, appID, _ := seedLiveDeploy(t, s, ctx, "deploy-serialization", "deploy-serialization")
	// The deferred trigger runs after both writes. A sequence survives a
	// rollback, so only the first COMMIT fails and the test needs no sleeps.
	_, err := pool.Exec(ctx, `
		CREATE SEQUENCE deployment_attempts;
		CREATE FUNCTION abort_first_deployment() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF nextval('deployment_attempts') = 1 THEN
				RAISE EXCEPTION 'deployment concurrent update' USING ERRCODE = '40001';
			END IF;
			RETURN NEW;
		END $$;
		CREATE CONSTRAINT TRIGGER abort_first_deployment
			AFTER INSERT ON deployments DEFERRABLE INITIALLY DEFERRED
			FOR EACH ROW EXECUTE FUNCTION abort_first_deployment();`)
	if err != nil {
		t.Fatal(err)
	}
	orgID, actor := uuid.New(), uuid.MustParse(accountID)
	input := state.Deployment{ID: uuid.NewString(), AppID: appID, Kind: state.DeploymentKindTarball}
	entry := state.OrgActivity{
		OrgID: orgID, Kind: "deploy.requested", ActorType: state.OrgActivityActorUser,
		ActorAccountID: &actor, ActorLabel: "person@example.com",
		ResourceType: "app", ResourceID: appID, ResourceLabel: "deploy-serialization",
		SourceType: "deployment.requested", Data: []byte(`{"source":"tarball","phase":"requested"}`),
	}
	created, outboxID, err := s.CreateDeploymentWithActivity(ctx, input, entry)
	if err != nil || created.ID != input.ID || outboxID == 0 {
		t.Fatalf("deployment=%q outbox=%d err=%v", created.ID, outboxID, err)
	}
	var attempts, deployments, events int
	err = pool.QueryRow(ctx, `SELECT last_value,
		(SELECT count(*) FROM deployments WHERE id = $1::uuid),
		(SELECT count(*) FROM org_activity_outbox WHERE org_id = $2 AND source_id = $1::uuid::text)
		FROM deployment_attempts`, input.ID, orgID).Scan(&attempts, &deployments, &events)
	if err != nil || attempts != 2 || deployments != 1 || events != 1 {
		t.Fatalf("attempts=%d deployments=%d events=%d err=%v", attempts, deployments, events, err)
	}
}
