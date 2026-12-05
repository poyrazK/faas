package apidserver_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/authz"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// heldEnvironmentFixture is a company project whose production environment
// is protected, with an admin and a developer.
type heldServer interface {
	DeploymentHoldForTest(*http.Request, state.App, *api.CreateDeploymentRequest) (state.EnvironmentChange, bool, *api.Problem)
	GitHubPushHoldForTest(context.Context, state.App, string) (state.EnvironmentChange, bool, *api.Problem)
	ApprovalTrafficProblemForTest(context.Context, state.App, state.Deployment) *api.Problem
	EnablePlatformFlagForAll(string)
}

type heldEnvironmentFixture struct {
	srv               heldServer
	store             *state.MemStore
	org               state.Org
	app               state.App
	admin, developer  state.Account
	asAdmin, asDevMem state.OrgMembership
}

func newHeldEnvironmentFixture(t *testing.T, on bool) (heldEnvironmentFixture, func(acct state.Account, key *state.APIKey, mem state.OrgMembership) *http.Request) {
	t.Helper()
	srv, store, _, _, _ := apidserver.NewProjectLifecycleFixture(t)
	if on {
		srv.EnablePlatformFlagForAll(platformflags.ProtectedEnvironmentApprovals)
	}
	ctx := t.Context()
	f := heldEnvironmentFixture{srv: srv, store: store}
	owner, err := store.CreateAccount(ctx, "held-owner@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	if f.org, err = store.CreateOrg(ctx, state.Org{Slug: "held-team", Name: "Held", Plan: api.PlanPro}); err != nil {
		t.Fatal(err)
	}
	if f.admin, err = store.CreateAccount(ctx, "held-admin@example.com", api.PlanFree); err != nil {
		t.Fatal(err)
	}
	if f.developer, err = store.CreateAccount(ctx, "held-dev@example.com", api.PlanFree); err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]state.OrgRole{owner.ID: state.OrgRoleOwner, f.admin.ID: state.OrgRoleAdmin, f.developer.ID: state.OrgRoleDeveloper} {
		if err := store.AddOrgMember(ctx, f.org.ID, id, role, nil); err != nil {
			t.Fatal(err)
		}
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: owner.ID, OrgID: f.org.ID, Slug: "held-shop", ProductionBranch: "main", ScanSource: state.ProjectScanSourceCompose})
	if err != nil {
		t.Fatal(err)
	}
	if f.app, err = store.CreateApp(ctx, state.App{AccountID: owner.ID, OrgID: f.org.ID, ProjectID: project.ID, Slug: "held-shop-api",
		WorkloadName: "api", Type: state.AppTypeApp, Status: state.AppActive}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ProjectEnvironmentBySlug(ctx, owner.ID, project.ID, "production"); err != nil {
		if _, err := store.CreateProjectEnvironment(ctx, state.ProjectEnvironment{AccountID: owner.ID, ProjectID: project.ID, Slug: "production"}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.UpdateProjectEnvironmentProtection(ctx, owner.ID, project.ID, "production", true); err != nil {
		t.Fatal(err)
	}
	f.asAdmin = state.OrgMembership{OrgID: f.org.ID, AccountID: f.admin.ID, Role: state.OrgRoleAdmin}
	f.asDevMem = state.OrgMembership{OrgID: f.org.ID, AccountID: f.developer.ID, Role: state.OrgRoleDeveloper}
	as := func(acct state.Account, key *state.APIKey, mem state.OrgMembership) *http.Request {
		r := httptest.NewRequest(http.MethodPost, "/v1/apps/held-shop-api/deployments", nil)
		ctx := authmw.WithPrincipal(r.Context(), acct, key, &mem)
		r = r.WithContext(ctx)
		return r.WithContext(authz.WithRequestOnContext(ctx, r))
	}
	return f, as
}

// A developer's or plain key's deploy into a protected production is staged
// without traffic and held; owners, admins and keys they gave the direct
// scope deploy at once (ADR-20261205155648 decisions 3, 4 and 6).
func TestProtectedEnvironmentHoldsDevelopersDeploys(t *testing.T) {
	f, as := newHeldEnvironmentFixture(t, true)
	srv := f.srv
	adminKey := &state.APIKey{ID: "k-admin", AccountID: f.admin.ID, OrgID: f.org.ID, OrgRole: state.OrgRoleAdmin, Scopes: []string{api.ScopeDeployWrite}}
	directKey := &state.APIKey{ID: "k-direct", AccountID: f.admin.ID, OrgID: f.org.ID, OrgRole: state.OrgRoleAdmin,
		Scopes: []string{api.ScopeDeployWrite, api.ScopeProtectedEnvironmentDirect}}
	for _, tc := range []struct {
		name string
		r    *http.Request
		held bool
	}{
		{"developer", as(f.developer, nil, f.asDevMem), true},
		{"admin", as(f.admin, nil, f.asAdmin), false},
		{"admin key", as(f.admin, adminKey, f.asAdmin), true},
		{"admin key with the direct scope", as(f.admin, directKey, f.asAdmin), false},
		{"direct key whose creator is now a developer", as(f.admin, directKey, state.OrgMembership{OrgID: f.org.ID, AccountID: f.admin.ID, Role: state.OrgRoleDeveloper}), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hundred := 100
			req := &api.CreateDeploymentRequest{TrafficPercent: &hundred}
			change, held, p := srv.DeploymentHoldForTest(tc.r, f.app, req)
			if p != nil || held != tc.held {
				t.Fatalf("held = %v (%+v), want %v", held, p, tc.held)
			}
			if held && (req.TrafficPercent == nil || *req.TrafficPercent != 0 || change.AppID != f.app.ID || change.RequestedByPrincipal == "" ||
				change.ExpiresAt.Sub(time.Now()) < api.ProtectedChangeTTLDefault-time.Minute) {
				t.Fatalf("held deploy: traffic %v, change %+v", req.TrafficPercent, change)
			}
			if !held && *req.TrafficPercent != 100 {
				t.Fatalf("a direct deploy lost its traffic: %d", *req.TrafficPercent)
			}
		})
	}
	if _, held, _ := srv.GitHubPushHoldForTest(t.Context(), f.app, ""); !held {
		t.Fatal("a GitHub push into a protected production was not held")
	}

	off, asOff := newHeldEnvironmentFixture(t, false)
	if _, held, p := off.srv.DeploymentHoldForTest(asOff(off.developer, nil, off.asDevMem), off.app, &api.CreateDeploymentRequest{}); held || p != nil {
		t.Fatalf("flag off: held = %v (%+v), want production unaffected", held, p)
	}
}

// A held release takes traffic from a developer only once approved; an
// admin starts it directly. A newer held deploy supersedes the pending one.
func TestHeldReleaseTrafficWaitsForApproval(t *testing.T) {
	f, as := newHeldEnvironmentFixture(t, true)
	srv := f.srv
	dev := as(f.developer, nil, f.asDevMem)
	stage := func() (state.Deployment, state.EnvironmentChange) {
		t.Helper()
		change, held, p := srv.DeploymentHoldForTest(dev, f.app, &api.CreateDeploymentRequest{})
		if !held || p != nil {
			t.Fatalf("held = %v (%+v)", held, p)
		}
		ctx, result := state.ContextWithDeploymentHold(t.Context(), change)
		d, err := f.store.CreateDeployment(ctx, state.Deployment{AppID: f.app.ID, Kind: state.DeploymentKindImage,
			Status: state.DeployLive, TrafficPercent: 0, TrafficPercentExplicit: true})
		if err != nil {
			t.Fatal(err)
		}
		if result.Created.ID == "" || result.Created.DeploymentID != d.ID || result.Created.State != state.EnvironmentChangePending {
			t.Fatalf("hold result = %+v", result)
		}
		return d, result.Created
	}
	first, firstChange := stage()
	second, secondChange := stage()
	if old, err := f.store.EnvironmentChange(t.Context(), firstChange.ID); err != nil || old.State != state.EnvironmentChangeSuperseded {
		t.Fatalf("older pending change = %+v %v, want superseded", old, err)
	}
	if p := srv.ApprovalTrafficProblemForTest(dev.Context(), f.app, first); p == nil || p.Code != api.CodeEnvironmentChangeHeld || strings.Contains(p.Hint, firstChange.ID) {
		t.Fatalf("superseded release traffic = %+v", p)
	}
	p := srv.ApprovalTrafficProblemForTest(dev.Context(), f.app, second)
	if p == nil || p.Code != api.CodeEnvironmentChangeHeld || !strings.Contains(p.Hint, secondChange.ID) {
		t.Fatalf("pending release traffic = %+v, want held naming %s", p, secondChange.ID)
	}
	if p := srv.ApprovalTrafficProblemForTest(as(f.admin, nil, f.asAdmin).Context(), f.app, second); p != nil {
		t.Fatalf("admin giving a held release traffic = %+v, want direct", p)
	}
	if _, err := f.store.DecideEnvironmentChange(t.Context(), state.EnvironmentChangeDecision{
		ID: secondChange.ID, Approve: true, DecidedByAccountID: f.admin.ID, DecidedByPrincipal: f.admin.Email, Now: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	if p := srv.ApprovalTrafficProblemForTest(dev.Context(), f.app, second); p != nil {
		t.Fatalf("approved release traffic = %+v, want allowed", p)
	}
	if _, err := f.store.DecideEnvironmentChange(t.Context(), state.EnvironmentChangeDecision{
		ID: secondChange.ID, Approve: false, DecidedByAccountID: f.admin.ID, DecidedByPrincipal: f.admin.Email, Comment: "late", Now: time.Now(),
	}); err == nil {
		t.Fatal("deciding an approved change twice succeeded")
	}
}
