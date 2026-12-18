//go:build !no_pg

package state_test

import (
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPRPreviewFixTrackingPinsAcrossConcurrentDeploymentAndRebuild(t *testing.T) {
	ctx := t.Context()
	store := state.NewPgStore(pgtest.OpenMigrated(t))
	owner, err := store.CreateAccount(ctx, "fix-tracking-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: owner.ID, Slug: "pr-42-track-fix", Type: state.AppTypeApp,
		Status: state.AppActive, PreviewOfSlug: "track-fix", PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen})
	if err != nil {
		t.Fatal(err)
	}
	create := func(commit string) (state.Deployment, error) {
		return store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindPreview, PRNumber: 42, CommitSHA: commit})
	}
	before, err := create(strings.Repeat("a", 40))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateDeploymentStatus(ctx, before.ID, state.DeployFailed, "fixture failure"); err != nil {
		t.Fatal(err)
	}
	commit := strings.Repeat("b", 40)
	request := state.PRPreviewFixTrack{AppID: app.ID, FailedDeploymentID: before.ID, FixCommitSHA: commit}
	type created struct {
		deployment state.Deployment
		err        error
	}
	fixReady := make(chan created, 1)
	go func() {
		dep, err := create(commit)
		fixReady <- created{dep, err}
	}()
	track, trackErr := store.TrackPRPreviewFix(ctx, request)
	fix := <-fixReady
	if fix.err != nil || trackErr != nil {
		t.Fatalf("create fix: %v, register tracking: %v", fix.err, trackErr)
	}
	if track.FailedDeploymentID != before.ID || track.FixDeploymentID != "" && track.FixDeploymentID != fix.deployment.ID {
		t.Fatalf("first registration chose a different deployment: %+v", track)
	}
	rebuild, err := create(commit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := create(strings.Repeat("c", 40)); err != nil {
		t.Fatal(err)
	}
	got, err := store.PRPreviewFixTrack(ctx, app.ID, before.ID, commit)
	if err != nil || got.FixDeploymentID != fix.deployment.ID || got.FixDeploymentID == rebuild.ID {
		t.Fatalf("tracking pin changed after rebuild and later push: %+v (%v)", got, err)
	}
	repeated, err := store.TrackPRPreviewFix(ctx, request)
	if err != nil || repeated != got {
		t.Fatalf("repeated registration changed tracking: %+v (%v)", repeated, err)
	}
}
