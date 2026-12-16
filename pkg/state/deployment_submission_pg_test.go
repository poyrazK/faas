//go:build !no_pg

package state_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDeploymentSubmissionPG(t *testing.T) {
	store, _ := pgStore(t)
	testDeploymentSubmissions(t, store)
}

func TestDeploymentSubmissionPGScheduleFailureRollsBack(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, err := store.CreateAccount(ctx, "scheduled-submission@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "scheduled-submission"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = pool.Exec(ctx, `CREATE FUNCTION reject_schedule_insert() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'schedule storage fault'; END $$;
	CREATE TRIGGER reject_schedule_insert BEFORE INSERT ON scheduled_releases FOR EACH ROW EXECUTE FUNCTION reject_schedule_insert();`)
	if err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("b", 32)
	input := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindTarball, TrafficPercentExplicit: true}
	schedule := state.ScheduledRelease{
		AccountID: acct.ID, AppID: app.ID, ReleaseAt: time.Now().UTC().Add(time.Hour),
		ScheduledBy: acct.Email, ScheduledByAccountID: acct.ID,
	}
	commit := func() (state.Deployment, error) {
		commitCtx, _ := state.ContextWithDeploymentSchedule(state.ContextWithDeploymentSubmission(ctx, attempt), schedule, "replaced", "")
		return store.CreateDeployment(commitCtx, input)
	}
	if _, err := commit(); err == nil || !strings.Contains(err.Error(), "schedule storage fault") {
		t.Fatalf("create with schedule write fault: %v", err)
	}
	if _, err := store.DeploymentSubmission(ctx, app.ID, attempt); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("failed transaction left a receipt: %v", err)
	}
	deployments, err := store.ListDeploymentsForApp(ctx, app.ID, 10, 0)
	if err != nil || len(deployments) != 0 {
		t.Fatalf("failed transaction left deployments: %v, err=%v", deployments, err)
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER reject_schedule_insert ON scheduled_releases`); err != nil {
		t.Fatal(err)
	}
	created, err := commit()
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := store.DeploymentSubmission(ctx, app.ID, attempt)
	if err != nil || receipt.DeploymentID != created.ID {
		t.Fatalf("retry receipt = %+v, err=%v", receipt, err)
	}
	sr, err := store.LatestScheduledRelease(ctx, created.ID)
	if err != nil || sr.State != state.ScheduledReleasePending {
		t.Fatalf("retry schedule = %+v, err=%v", sr, err)
	}
}

func TestDeploymentSubmissionPGReceiptFailureRollsBack(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, err := store.CreateAccount(ctx, "receipt-rollback@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "receipt-rollback"})
	if err != nil {
		t.Fatal(err)
	}
	prior, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("d", 64)})
	if err != nil {
		t.Fatal(err)
	}
	// Fault only the receipt insert after the new deployment and supersede writes.
	_, err = pool.Exec(ctx, `CREATE FUNCTION reject_submission_receipt() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'receipt storage fault'; END $$;
	CREATE TRIGGER reject_submission_receipt BEFORE INSERT ON deployment_submission_receipts FOR EACH ROW EXECUTE FUNCTION reject_submission_receipt();`)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("c", 32)
	if _, err := store.CreateDeployment(state.ContextWithDeploymentSubmission(ctx, id), state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("d", 64)}); err == nil {
		t.Fatal("receipt fault allowed a deployment")
	}
	deps, err := store.ListDeploymentsForApp(ctx, app.ID, 10, 0)
	if err != nil || len(deps) != 1 || deps[0].ID != prior.ID || deps[0].Status != state.DeployPending {
		t.Fatalf("rollback deployments=%+v err=%v", deps, err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deployment_submission_receipts`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("receipts=%d err=%v", count, err)
	}
}

func TestDeploymentSubmissionPGRenewsReviewedPreviewAtomically(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, err := store.CreateAccount(ctx, "reviewed-preview@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	expired := time.Now().UTC().Add(-time.Hour).Truncate(time.Microsecond)
	app, err := store.CreateApp(ctx, state.App{
		AccountID: acct.ID, Slug: "reviewed-preview-pr-42", Visibility: api.AppVisibilityInternal,
		PreviewOfSlug: "reviewed-preview", PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen, PreviewExpiresAt: &expired,
	})
	if err != nil {
		t.Fatal(err)
	}
	attempt := strings.Repeat("d", 32)
	submit := state.ContextWithDeploymentSubmission(ctx, attempt)
	limits := api.MustLimitsFor(acct.Plan)
	input := state.Deployment{AppID: app.ID, Kind: state.DeploymentKindPreview, PRNumber: 42}
	inFlight := state.ContextWithReviewedPRPreview(submit, app, time.Hour, limits)
	refreshed, err := store.RefreshPRPreview(ctx, app.ID, expired.Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateDeployment(inFlight, input); !errors.Is(err, state.ErrReviewedPRPreviewChanged) {
		t.Fatalf("in-flight submission overwrote a changed expiry: %v", err)
	}

	// The close webhook commits after an apply looked up the open lease.
	inFlight = state.ContextWithReviewedPRPreview(submit, refreshed, time.Hour, limits)
	closeDeadline := time.Now().UTC().Add(state.PRPreviewClosedGrace).Truncate(time.Microsecond)
	closed, err := store.ClosePRPreview(ctx, app.ID, closeDeadline)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateDeployment(inFlight, input); !errors.Is(err, state.ErrReviewedPRPreviewChanged) {
		t.Fatalf("in-flight submission reopened a closed preview: %v", err)
	}

	// The next apply observed an already-closed lease while GitHub reported
	// the PR open. A new close can land before the reopen delivery.
	inFlight = state.ContextWithReviewedPRPreview(submit, closed, time.Hour, limits)
	closedAgain, err := store.ClosePRPreview(ctx, app.ID, closeDeadline.Add(time.Minute))
	if err != nil || closedAgain.PreviewPrState != closed.PreviewPrState || closedAgain.PreviewExpiresAt == nil ||
		!closedAgain.PreviewExpiresAt.Equal(closeDeadline) || closedAgain.PreviewCloseRevision <= closed.PreviewCloseRevision {
		t.Fatalf("second close should change only the close revision: %+v, %v", closedAgain, err)
	}
	if _, err := store.CreateDeployment(inFlight, input); !errors.Is(err, state.ErrReviewedPRPreviewChanged) {
		t.Fatalf("in-flight submission ignored a second close: %v", err)
	}

	// Run after lease renewal. A late transactional failure must roll back
	// the lease, the deployment, and the receipt together.
	_, err = pool.Exec(ctx, `CREATE FUNCTION reject_preview_renewal() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN RAISE EXCEPTION 'preview renewal commit fault'; END $$;
	CREATE CONSTRAINT TRIGGER reject_preview_renewal AFTER UPDATE OF preview_expires_at ON apps
	DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_preview_renewal();`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateDeployment(state.ContextWithReviewedPRPreview(submit, closedAgain, 0, limits), input); !errors.Is(err, state.ErrReviewedPRPreviewChanged) {
		t.Fatalf("review without renewal permission accepted a closed preview: %v", err)
	}
	renew := state.ContextWithReviewedPRPreview(submit, closedAgain, time.Hour, limits)
	if _, err := store.CreateDeployment(renew, input); err == nil || !strings.Contains(err.Error(), "preview renewal commit fault") {
		t.Fatalf("acceptance with a deferred write failure: %v", err)
	}
	unchanged, err := store.AppByID(ctx, app.ID)
	if err != nil || unchanged.PreviewPrState != state.PreviewPrStateClosed || unchanged.PreviewExpiresAt == nil ||
		!unchanged.PreviewExpiresAt.Equal(closeDeadline) {
		t.Fatalf("failed acceptance changed the lease: %s, %v, %v", unchanged.PreviewPrState, unchanged.PreviewExpiresAt, err)
	}
	if _, err := store.DeploymentSubmission(ctx, app.ID, attempt); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("failed acceptance retained a receipt: %v", err)
	}
	if deps, err := store.ListDeploymentsForApp(ctx, app.ID, 10, 0); err != nil || len(deps) != 0 {
		t.Fatalf("failed acceptance retained deployments: %v, %v", deps, err)
	}
	if _, err := pool.Exec(ctx, `DROP TRIGGER reject_preview_renewal ON apps`); err != nil {
		t.Fatal(err)
	}
	dep, err := store.CreateDeployment(renew, input)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := store.DeploymentSubmission(ctx, app.ID, attempt)
	if err != nil || receipt.DeploymentID != dep.ID {
		t.Fatalf("renewed preview receipt: %+v, %v", receipt, err)
	}
	reopened, err := store.AppByID(ctx, app.ID)
	if err != nil || reopened.PreviewPrState != state.PreviewPrStateOpen || reopened.PreviewExpiresAt == nil ||
		!reopened.PreviewExpiresAt.After(time.Now()) {
		t.Fatalf("acceptance did not renew the lease: %s, %v, %v", reopened.PreviewPrState, reopened.PreviewExpiresAt, err)
	}

	resumeBuild := state.ContextWithReviewedPRPreviewBuild(ctx, reopened)
	buildID := uuid.NewString()
	queue := func(ctx context.Context) (state.Build, error) {
		return store.CreateBuildWithID(ctx, buildID, dep.ID, dep.Kind, 100, "")
	}
	if _, err := store.ClosePRPreview(ctx, app.ID, closeDeadline); err != nil {
		t.Fatal(err)
	}
	if _, err := queue(resumeBuild); !errors.Is(err, state.ErrReviewedPRPreviewChanged) {
		t.Fatalf("resume queued a build after close: %v", err)
	}
	fresh, err := store.RefreshPRPreview(ctx, app.ID, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queue(resumeBuild); !errors.Is(err, state.ErrReviewedPRPreviewChanged) {
		t.Fatalf("resume ignored a close followed by reopen: %v", err)
	}
	if _, err := queue(renew); !errors.Is(err, state.ErrReviewedPRPreviewChanged) {
		t.Fatalf("initial queue ignored a close after acceptance: %v", err)
	}
	if _, err := store.BuildByDeployment(ctx, dep.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("stale queue attempts left a build: %v", err)
	}
	pending, err := store.DeploymentByID(ctx, dep.ID)
	if err != nil || pending.Status != state.DeployPending || pending.BuildID != "" {
		t.Fatalf("stale queue attempts changed the deployment: %s %s, %v", pending.Status, pending.BuildID, err)
	}
	build, err := queue(state.ContextWithReviewedPRPreviewBuild(ctx, fresh))
	if err != nil || build.ID != buildID || build.DeploymentID != dep.ID || build.Status != state.BuildQueued {
		t.Fatalf("resume under the current lease did not queue the same deployment: %+v, %v", build, err)
	}
}

func TestDeploymentSubmissionPGReceiptPurge(t *testing.T) {
	store, pool, ctx := pgStoreWithPool(t)
	acct, err := store.CreateAccount(ctx, "receipt-purge@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "receipt-purge"})
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("e", 32)
	dep, err := store.CreateDeployment(state.ContextWithDeploymentSubmission(ctx, id), state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:" + strings.Repeat("a", 64)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM deployments WHERE id=$1`, dep.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DeploymentSubmission(ctx, app.ID, id); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("purged receipt remained available: %v", err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM deployment_submission_receipts WHERE app_id=$1`, app.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("retained receipts=%d err=%v", count, err)
	}
}
