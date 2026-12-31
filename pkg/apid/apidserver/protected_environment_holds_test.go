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
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// heldEnvironmentFixture is a company project whose production environment
// is protected, with an admin and a developer.
type heldServer interface {
	DeploymentHoldForTest(*http.Request, state.App, *api.CreateDeploymentRequest) (state.EnvironmentChange, bool, *api.Problem)
	GitHubPushHoldForTest(context.Context, state.App, string) (state.EnvironmentChange, bool, *api.Problem)
	ApprovalTrafficProblemForTest(context.Context, state.App, state.Deployment) *api.Problem
	StageHeldManifestForTest(*http.Request, state.Account, state.App, *gregalemanifest.Manifest) (bool, *api.Problem)
	ApplyBridgeSettingsForTest(context.Context, state.Account, state.App, *gregalemanifest.Manifest, string) *api.Problem
	ApplyBridgeScopeForTest(context.Context, state.Account, state.App, *gregalemanifest.Manifest, string) *api.Problem
	CaptureMailForTest() func() []string
	AnnounceHeldForTest(context.Context, state.App, state.DeploymentHoldResult)
	RecordEnvironmentDecisionForTest(context.Context, state.Account, state.EnvironmentChange, string, bool)
	SweepExpiredEnvironmentChangesForTest(context.Context, time.Time) int
	EnablePlatformFlagForAll(string)
	SeedPlatformFlag(string, platformflags.Definition)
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
	// The key `gregale login` mints is bound to its holder's personal
	// organization and acts as its holder; other keys bound there, the MCP
	// login key included, do not (ADR-20261129100000 amendment 1).
	adminPersonal := f.personalOrg(t, f.admin)
	devPersonal := f.personalOrg(t, f.developer)
	adminLoginKey := &state.APIKey{ID: "k-login-admin", AccountID: f.admin.ID, OrgID: adminPersonal.ID, Label: api.CLILoginKeyLabel, Scopes: []string{api.ScopeDeployWrite}}
	adminMCPKey := &state.APIKey{ID: "k-mcp-admin", AccountID: f.admin.ID, OrgID: adminPersonal.ID, Label: api.MCPLoginKeyLabel, Scopes: []string{api.ScopeDeployWrite}}
	devLoginKey := &state.APIKey{ID: "k-login-dev", AccountID: f.developer.ID, OrgID: devPersonal.ID, Label: api.CLILoginKeyLabel, Scopes: []string{api.ScopeDeployWrite}}
	adminAccountKey := &state.APIKey{ID: "k-account-admin", AccountID: f.admin.ID, Scopes: []string{api.ScopeDeployWrite}}
	for _, tc := range []struct {
		name string
		r    *http.Request
		held bool
	}{
		{"developer", as(f.developer, nil, f.asDevMem), true},
		{"admin", as(f.admin, nil, f.asAdmin), false},
		{"admin key", as(f.admin, adminKey, f.asAdmin), true},
		{"admin key with the direct scope", as(f.admin, directKey, f.asAdmin), false},
		{"admin's CLI login key", as(f.admin, adminLoginKey, f.asAdmin), false},
		{"admin's account key", as(f.admin, adminAccountKey, f.asAdmin), false},
		{"admin's MCP login key", as(f.admin, adminMCPKey, f.asAdmin), true},
		{"developer's CLI login key", as(f.developer, devLoginKey, f.asDevMem), true},
		{"admin's login key used by someone else", as(f.developer, adminLoginKey, f.asDevMem), true},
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
	push, held, _ := srv.GitHubPushHoldForTest(t.Context(), f.app, "")
	if !held {
		t.Fatal("a GitHub push into a protected production was not held")
	}
	if push.RequestedByPrincipal != "github:octocat" || !strings.Contains(string(push.Summary), "abc123") {
		t.Fatalf("held push = principal %q summary %s, want the pusher and commit", push.RequestedByPrincipal, push.Summary)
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
	if p := srv.ApprovalTrafficProblemForTest(dev.Context(), f.app, first); p == nil || p.Code != api.CodeEnvironmentChangeHeld || !strings.Contains(p.Detail, "superseded") {
		t.Fatalf("superseded release traffic = %+v", p)
	}
	// A background re-check (a database switch's worker) carries no caller:
	// the request that started it met the check.
	if p := srv.ApprovalTrafficProblemForTest(context.Background(), f.app, second); p != nil {
		t.Fatalf("background re-check of a held release = %+v, want nil", p)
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

	// Turning the flag off approves nothing: a rejected or superseded release
	// still waits, an approved one does not.
	third, thirdChange := stage()
	if _, err := f.store.DecideEnvironmentChange(t.Context(), state.EnvironmentChangeDecision{
		ID: thirdChange.ID, DecidedByAccountID: f.admin.ID, DecidedByPrincipal: f.admin.Email, Comment: "not now", Now: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	srv.SeedPlatformFlag(platformflags.ProtectedEnvironmentApprovals, platformflags.FromAccountList(false, false, nil))
	for _, d := range []state.Deployment{first, third} {
		if p := srv.ApprovalTrafficProblemForTest(dev.Context(), f.app, d); p == nil {
			t.Fatalf("flag off: release %s with an unapproved change took traffic", d.ID)
		}
	}
	if p := srv.ApprovalTrafficProblemForTest(as(f.admin, nil, f.asAdmin).Context(), f.app, third); p != nil {
		t.Fatalf("flag off: admin giving a rejected release traffic = %+v, want direct", p)
	}
}

// A held deploy's gregale.yaml may not change the app's settings: they
// would apply before the approval. Unchanged settings pass, and a direct
// deploy applies them (ADR-20261205155648 amendment 1).
func TestHeldDeployRefusesManifestSettingChanges(t *testing.T) {
	f, as := newHeldEnvironmentFixture(t, true)
	ctx := t.Context()
	owner, err := f.store.AccountByID(ctx, f.app.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	dev := as(f.developer, nil, f.asDevMem)
	retry := func(attempts int) *gregalemanifest.Manifest {
		return &gregalemanifest.Manifest{RetryPolicy: &gregalemanifest.RetryPolicyConfig{MaxAttempts: attempts, BaseSeconds: 1, MaxSeconds: 10}}
	}
	retryPolicy := func() string {
		t.Helper()
		app, err := f.store.AppByID(ctx, f.app.ID)
		if err != nil {
			t.Fatal(err)
		}
		// An unset policy reads as "" or, after a rollback, "{}".
		if got := string(app.RetryPolicyJSON); got != "{}" && got != "null" {
			return got
		}
		return ""
	}
	held, p := f.srv.StageHeldManifestForTest(dev, owner, f.app, retry(3))
	if !held || p == nil || p.Code != api.CodeProjectEnvironmentApprovalRequired || !strings.Contains(p.Detail, "retry policy") {
		t.Fatalf("held deploy changing the retry policy: held %v, problem %+v", held, p)
	}
	if got := retryPolicy(); got != "" {
		t.Fatalf("a refused held deploy left the retry policy %s", got)
	}
	if held, p := f.srv.StageHeldManifestForTest(as(f.admin, nil, f.asAdmin), owner, f.app, retry(3)); held || p != nil {
		t.Fatalf("admin deploy: held %v, problem %+v", held, p)
	}
	applied := retryPolicy()
	if applied == "" {
		t.Fatal("an admin's deploy did not apply the retry policy")
	}
	app, err := f.store.AppByID(ctx, f.app.ID)
	if err != nil {
		t.Fatal(err)
	}
	if held, p := f.srv.StageHeldManifestForTest(dev, owner, app, retry(3)); !held || p != nil {
		t.Fatalf("held deploy with unchanged settings: held %v, problem %+v", held, p)
	}

	// A held GitHub push is refused the same way; one applied at once is not.
	if p := f.srv.ApplyBridgeSettingsForTest(ctx, owner, app, retry(5), "production"); p == nil || !strings.Contains(p.Detail, "retry policy") {
		t.Fatalf("held push changing the retry policy = %+v", p)
	}
	if got := retryPolicy(); got != applied {
		t.Fatalf("a refused held push changed the retry policy to %s", got)
	}
	if p := f.srv.ApplyBridgeSettingsForTest(ctx, owner, app, retry(3), "production"); p != nil {
		t.Fatalf("held push with unchanged settings = %+v", p)
	}
	if p := f.srv.ApplyBridgeSettingsForTest(ctx, owner, app, retry(5), ""); p != nil || retryPolicy() == applied {
		t.Fatalf("direct push = %+v, retry policy %s", p, retryPolicy())
	}

	// Every environment reads the app's volumes, so a push to another one
	// leaves them alone; they are off here, so touching them is refused.
	volumes := &gregalemanifest.Manifest{Volumes: []gregalemanifest.VolumeMount{{Volume: "models", Path: "/models"}}}
	if p := f.srv.ApplyBridgeScopeForTest(ctx, owner, app, volumes, "staging"); p != nil {
		t.Fatalf("staging push touched the app's volumes: %+v", p)
	}
	for _, scope := range []string{"", state.DefaultEnvScope} {
		if p := f.srv.ApplyBridgeScopeForTest(ctx, owner, app, volumes, scope); p == nil || p.Code != api.CodeAppVolumesUnavailable {
			t.Fatalf("production push (scope %q) = %+v", scope, p)
		}
	}
}

// An environment's own expiry and channels apply to its held changes: the
// channels hear a change held, decided and expired, each once, and the
// requester is mailed the decision and the expiry (ADR-20261205155648
// slice 1b).
func TestHeldChangeExpiryAndNotices(t *testing.T) {
	f, as := newHeldEnvironmentFixture(t, true)
	ctx := t.Context()
	channel := "22222222-2222-4222-8222-222222222222"
	if _, err := f.store.SetEnvironmentChangePolicy(ctx, f.app.AccountID, f.app.ProjectID, "production",
		state.EnvironmentChangePolicy{TTL: 2 * time.Hour, NotifyChannelIDs: []string{channel}}); err != nil {
		t.Fatal(err)
	}
	mail := f.srv.CaptureMailForTest()
	dev := as(f.developer, nil, f.asDevMem)
	hold := func() state.EnvironmentChange {
		t.Helper()
		change, held, p := f.srv.DeploymentHoldForTest(dev, f.app, &api.CreateDeploymentRequest{})
		if !held || p != nil {
			t.Fatalf("held = %v (%+v)", held, p)
		}
		if until := time.Until(change.ExpiresAt); until < 2*time.Hour-time.Minute || until > 2*time.Hour+time.Minute {
			t.Fatalf("held change expires in %s, want the environment's 2h", until)
		}
		hctx, result := state.ContextWithDeploymentHold(ctx, change)
		if _, err := f.store.CreateDeployment(hctx, state.Deployment{AppID: f.app.ID, Kind: state.DeploymentKindImage,
			Status: state.DeployLive, TrafficPercent: 0, TrafficPercentExplicit: true}); err != nil {
			t.Fatal(err)
		}
		f.srv.AnnounceHeldForTest(ctx, f.app, *result)
		return result.Created
	}
	events := func(deploymentID string) map[string]string {
		t.Helper()
		due, err := f.store.DueReleaseApprovalEvents(ctx, time.Now().Add(time.Hour), 100)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, ev := range due {
			if ev.DeploymentID == deploymentID {
				if len(ev.ChannelIDs) != 1 || ev.ChannelIDs[0] != channel {
					t.Fatalf("event %s went to %v, want the environment's channel", ev.Event, ev.ChannelIDs)
				}
				out[ev.Event] = string(ev.Payload)
			}
		}
		return out
	}

	first := hold()
	if got := events(first.DeploymentID)[state.ReleaseApprovalEventEnvironmentChangeRequested]; !strings.Contains(got, `"environment":"production"`) ||
		!strings.Contains(got, `"event":"environment_change_requested"`) {
		t.Fatalf("requested notice = %s", got)
	}
	decided, err := f.store.DecideEnvironmentChange(ctx, state.EnvironmentChangeDecision{
		ID: first.ID, Approve: true, DecidedByAccountID: f.admin.ID, DecidedByPrincipal: f.admin.Email, Now: time.Now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.srv.RecordEnvironmentDecisionForTest(ctx, f.admin, decided, f.app.Slug, true)
	if got := events(first.DeploymentID)[state.ReleaseApprovalEventEnvironmentChangeApproved]; !strings.Contains(got, f.admin.Email) {
		t.Fatalf("approved notice = %q, want the approver", got)
	}

	second := hold()
	if n := f.srv.SweepExpiredEnvironmentChangesForTest(ctx, second.ExpiresAt.Add(time.Minute)); n != 1 {
		t.Fatalf("expiry sweep announced %d changes, want 1", n)
	}
	if n := f.srv.SweepExpiredEnvironmentChangesForTest(ctx, second.ExpiresAt.Add(2*time.Minute)); n != 0 {
		t.Fatalf("second expiry sweep announced %d changes, want 0", n)
	}
	if _, ok := events(second.DeploymentID)[state.ReleaseApprovalEventEnvironmentChangeExpired]; !ok {
		t.Fatal("expired change was not announced")
	}
	sent := strings.Join(mail(), "\n")
	for _, want := range []string{
		f.developer.Email + ": [Gregale] Approved: held-shop-api in production",
		f.developer.Email + ": [Gregale] Approval timed out: held-shop-api in production",
	} {
		if !strings.Contains(sent, want) {
			t.Fatalf("mail sent:\n%s\nwant %q", sent, want)
		}
	}
}

func (f heldEnvironmentFixture) personalOrg(t *testing.T, acct state.Account) state.Org {
	t.Helper()
	id := acct.ID
	org, err := f.store.CreateOrg(t.Context(), state.Org{Slug: "personal-" + acct.ID, Name: "Personal", Personal: true,
		PersonalOwnerAccountID: &id, Plan: api.PlanFree, Status: state.OrgStatusActive})
	if err != nil {
		t.Fatal(err)
	}
	return org
}
