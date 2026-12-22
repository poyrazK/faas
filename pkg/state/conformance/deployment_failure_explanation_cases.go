// adr: 20261123230000
package conformance

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// testDeploymentFailuresAreExplained pins that a failed deployment tells its
// owner what to do whichever writer failed it: a writer with only a code gets
// the catalog's copy with this app's name in it, and one with its own prose
// keeps it.
func testDeploymentFailuresAreExplained(t *testing.T, fx *Fixture) {
	create := func() state.Deployment {
		t.Helper()
		dep, err := fx.Store.CreateDeployment(fx.Ctx, state.Deployment{
			AppID: fx.App.ID, Kind: state.DeploymentKindTarball, Status: state.DeployPending,
		})
		if err != nil {
			t.Fatalf("CreateDeployment: %v", err)
		}
		return dep
	}
	read := func(id string) state.Deployment {
		t.Helper()
		dep, err := fx.Store.DeploymentByID(fx.Ctx, id)
		if err != nil {
			t.Fatalf("DeploymentByID: %v", err)
		}
		return dep
	}

	dep := create()
	if _, err := fx.Store.SetDeploymentFailed(fx.Ctx, dep.ID, api.CodeDeploymentSmokeFailed, "health probe returned HTTP 502"); err != nil {
		t.Fatalf("SetDeploymentFailed: %v", err)
	}
	if got := read(dep.ID); got.ErrorHint == "" || got.ErrorWhy == "" || !strings.Contains(got.ErrorFix, "gregale logs "+fx.App.Slug) {
		t.Fatalf("coded failure: hint %q why %q fix %q", got.ErrorHint, got.ErrorWhy, got.ErrorFix)
	}

	dep = create()
	if _, err := fx.Store.SetDeploymentFailedEx(fx.Ctx, dep.ID, api.CodeBuildFailed, "exit 1", "", "own why", "see <slug> <id>", nil); err != nil {
		t.Fatalf("SetDeploymentFailedEx: %v", err)
	}
	if got := read(dep.ID); got.ErrorHint != "" || got.ErrorWhy != "own why" || got.ErrorFix != "see "+fx.App.Slug+" "+dep.ID {
		t.Fatalf("explained failure: hint %q why %q fix %q", got.ErrorHint, got.ErrorWhy, got.ErrorFix)
	}

	dep = create()
	if err := fx.Store.FailSourceDeployment(fx.Ctx, dep.ID, "create build: refused"); err != nil {
		t.Fatalf("FailSourceDeployment: %v", err)
	}
	if got := read(dep.ID); got.Status != state.DeployFailed || got.ErrorCode != api.CodeDeployFailed || got.ErrorFix == "" {
		t.Fatalf("source failure: status %q code %q fix %q", got.Status, got.ErrorCode, got.ErrorFix)
	}

	build := seedQueuedBuild(t, fx)
	if _, err := fx.Store.ClaimQueuedBuild(fx.Ctx, build.ID); err != nil {
		t.Fatalf("ClaimQueuedBuild: %v", err)
	}
	if n, err := fx.Store.SweepStuckRunningBuilds(fx.Ctx, time.Now().Add(time.Minute)); err != nil || n != 1 {
		t.Fatalf("SweepStuckRunningBuilds = %d, %v", n, err)
	}
	got := read(build.DeploymentID)
	if got.ErrorCode != api.CodeBuildTimeout || got.ErrorHint == "" || got.ErrorWhy == "" || got.ErrorFix == "" ||
		strings.Contains(got.ErrorHint+got.ErrorWhy+got.ErrorFix, "<") {
		t.Fatalf("stuck build: code %q hint %q why %q fix %q", got.ErrorCode, got.ErrorHint, got.ErrorWhy, got.ErrorFix)
	}
}
