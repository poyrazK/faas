package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type rollbackHoldServer interface {
	RollbackHoldForTest(context.Context, state.App, state.Deployment, string) (bool, *api.Problem)
	HoldRollbackForTest(http.ResponseWriter, *http.Request, state.App, state.Deployment, string)
	ProjectRollbackHoldProblemForTest(context.Context, []api.ProjectRollbackStep) *api.Problem
	UseRollbackApprovalForTest(context.Context, state.App, state.Deployment, string, bool) *api.Problem
	RollbackRefusalForTest(context.Context, state.App, state.Deployment, string) *api.Problem
}

// A developer's rollback in a protected production waits for approval
// (ADR-20261205155648 slice 2, amendment 6). Once approved the developer's
// repeat runs it, once, while the release it replaces still serves; a
// repeat that fails gives the approval back, and it never stands for a
// rollback that restores databases. Owners, admins and background
// rollbacks never wait, and with the flag off nothing changes.
func TestProtectedEnvironmentHoldsDevelopersRollbacks(t *testing.T) {
	f, as := newHeldEnvironmentFixture(t, true)
	srv := f.srv.(rollbackHoldServer)
	ctx := t.Context()
	deploy := func(revision int) state.Deployment {
		t.Helper()
		d, err := f.store.CreateDeployment(ctx, state.Deployment{AppID: f.app.ID, Scope: "production", Kind: state.DeploymentKindImage,
			Status: state.DeployLive, Revision: revision})
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	target, current, later := deploy(1), deploy(2), deploy(3)
	dev, admin := as(f.developer, nil, f.asDevMem), as(f.admin, nil, f.asAdmin)

	for _, tc := range []struct {
		name string
		ctx  context.Context
		held bool
	}{
		{"developer", dev.Context(), true},
		{"admin", admin.Context(), false},
		{"background rollback", context.Background(), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			held, p := srv.RollbackHoldForTest(tc.ctx, f.app, target, current.ID)
			if p != nil || held != tc.held {
				t.Fatalf("held = %v (%+v), want %v", held, p, tc.held)
			}
		})
	}

	w := httptest.NewRecorder()
	srv.HoldRollbackForTest(w, dev, f.app, target, current.ID)
	if w.Code != http.StatusPreconditionRequired {
		t.Fatalf("held rollback answered %d, want 428 so older clients report it as not done: %s", w.Code, w.Body)
	}
	var resp api.Problem
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Code != api.CodeEnvironmentChangeApprovalRequired || resp.EnvironmentChangePath == "" {
		t.Fatalf("held rollback problem = %+v", resp)
	}
	change := resp.EnvironmentChange
	if change == nil || change.Kind != "rollback" || change.RollbackTo != target.ID || change.Deployment != "" ||
		change.State != api.EnvironmentChangePending || change.ApproveCommand == "" {
		t.Fatalf("held change = %+v", change)
	}
	var summary struct{ From, FromDeployment, To string }
	if err := json.Unmarshal(change.Summary, &summary); err != nil || summary.From != "v2" || summary.To != "v1" {
		t.Fatalf("summary = %s (%v)", change.Summary, err)
	}

	// A pending rollback does not let the developer through.
	if held, _ := srv.RollbackHoldForTest(dev.Context(), f.app, target, current.ID); !held {
		t.Fatal("pending rollback let the developer roll back")
	}
	if _, err := f.store.DecideEnvironmentChange(ctx, state.EnvironmentChangeDecision{ID: change.ID, Approve: true,
		DecidedByAccountID: f.admin.ID, DecidedByPrincipal: "admin", Now: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if held, p := srv.RollbackHoldForTest(dev.Context(), f.app, target, current.ID); held || p != nil {
		t.Fatalf("approved rollback held = %v (%+v), want it to run", held, p)
	}
	if p := srv.RollbackRefusalForTest(dev.Context(), f.app, target, current.ID); p == nil {
		t.Fatal("an approved plain rollback let the developer restore databases")
	}
	if p := srv.UseRollbackApprovalForTest(dev.Context(), f.app, target, current.ID, false); p != nil {
		t.Fatalf("approved rollback that fails = %+v, want it let through", p)
	}
	if p := srv.UseRollbackApprovalForTest(dev.Context(), f.app, target, current.ID, true); p != nil {
		t.Fatalf("approved rollback after a failed one = %+v, want it to run: a failure gives the approval back", p)
	}
	if p := srv.UseRollbackApprovalForTest(dev.Context(), f.app, target, current.ID, true); p == nil {
		t.Fatal("an approved rollback ran twice")
	}
	// Once another release serves, the approval no longer applies.
	if held, _ := srv.RollbackHoldForTest(dev.Context(), f.app, target, later.ID); !held {
		t.Fatal("approved rollback replayed while another release serves")
	}

	// A project rollback cannot be held yet: it is refused to a developer.
	steps := []api.ProjectRollbackStep{{AppID: f.app.ID, Status: "planned", Scope: "production", TargetID: later.ID, CurrentID: current.ID}}
	if p := srv.ProjectRollbackHoldProblemForTest(dev.Context(), steps); p == nil || p.Code != api.CodeProjectEnvironmentApprovalRequired {
		t.Fatalf("developer's project rollback = %+v, want approval required", p)
	}
	if p := srv.ProjectRollbackHoldProblemForTest(admin.Context(), steps); p != nil {
		t.Fatalf("admin's project rollback = %+v", p)
	}

	off, offAs := newHeldEnvironmentFixture(t, false)
	if held, p := off.srv.(rollbackHoldServer).RollbackHoldForTest(offAs(off.developer, nil, off.asDevMem).Context(), off.app, target, current.ID); held || p != nil {
		t.Fatalf("flag off: held = %v (%+v)", held, p)
	}
}
