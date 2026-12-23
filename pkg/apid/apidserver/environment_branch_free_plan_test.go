// adr: 20261031193635
package apidserver_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// Amendment 2026-12-22: Free has one branch at a time. It lives at most 24
// hours, carries no data, and is the only environment Free can add; pull
// requests keep their app previews.
func TestEnvironmentBranchFreePlan(t *testing.T) {
	e := apidserver.Setup(t, api.PlanFree)
	srv, store, acct := *e.S(), *e.Store(), *e.Acct()
	ctx := t.Context()
	for _, key := range []string{apidserver.RuntimeConfigEnvironmentBranches, apidserver.RuntimeConfigEnvironmentBranchPRPreviews} {
		if err := (*srv.RuntimeConfig()).Apply(key, json.RawMessage("true")); err != nil {
			t.Fatal(err)
		}
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop", ProductionBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, ProjectID: project.ID, Slug: "shop-web", WorkloadName: "web", Type: state.AppTypeApp, Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	parent, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Scope: "production", Kind: state.DeploymentKindImage, ImageDigest: "sha256:web"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetDeploymentRootfs(ctx, parent.ID, "/web.ext4", "layers/web.ext4", 4096); err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	// The plan's one cron would be over its limit with a copy in the branch.
	if _, err := store.CreateCron(ctx, app.ID, "0 4 * * *", "/nightly", true); err != nil {
		t.Fatal(err)
	}
	const base = "/v1/projects/shop/environments"
	refused := func(t *testing.T, path string, body any, status int, code string) api.Problem {
		t.Helper()
		rec := e.Do(t, http.MethodPost, base+path, body, nil)
		var problem api.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || rec.Code != status || problem.Code != code {
			t.Fatalf("POST %s = %d %s; want %d %s", path, rec.Code, rec.Body, status, code)
		}
		return problem
	}

	// A pull request never takes the plan's only branch.
	if out, err := srv.EnsurePullRequestBranch(ctx, acct.ID, project.ID, 7, time.Now().Add(time.Hour)); err != nil || out.GetReady() || out.GetFallbackReason() != "" {
		t.Fatalf("pull request branch = %+v, %v; want a plain app preview", out, err)
	}
	// A permanent environment has its own concurrency and no count limit.
	refused(t, "", api.CreateProjectEnvironmentRequest{Slug: "staging"}, http.StatusPaymentRequired, api.CodePlanFeatureGated)

	day := int64(24 * time.Hour / time.Second)
	problem := refused(t, "/production/branches", api.CreateProjectEnvironmentBranchRequest{Slug: "try", TTL: "48h"}, http.StatusConflict, api.CodeEnvironmentBranchLifetime)
	if problem.Limit == nil || *problem.Limit != day || problem.Observed == nil || *problem.Observed != 2*day {
		t.Fatalf("48h branch = %+v; want limit %d and observed %d", problem, day, 2*day)
	}

	rec := e.Do(t, http.MethodPost, base+"/production/branches", api.CreateProjectEnvironmentBranchRequest{Slug: "try"}, nil)
	var created api.ProjectEnvironmentResponse
	if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &created) != nil || created.Branch == nil {
		t.Fatalf("branch = %d %s", rec.Code, rec.Body)
	}
	expires, err := time.Parse(time.RFC3339Nano, created.Branch.ExpiresAt)
	if left := time.Until(expires); err != nil || left < 23*time.Hour || left > 24*time.Hour {
		t.Fatalf("default expiry = %q, %v; want 24h", created.Branch.ExpiresAt, err)
	}
	problem = refused(t, "/production/branches", api.CreateProjectEnvironmentBranchRequest{Slug: "second"}, http.StatusForbidden, api.CodePlanLimitApps)
	if problem.Limit == nil || *problem.Limit != 1 {
		t.Fatalf("second branch = %+v; want limit 1", problem)
	}
	refused(t, "/try/branch/extend", api.ExtendProjectEnvironmentBranchRequest{TTL: "48h"}, http.StatusConflict, api.CodeEnvironmentBranchLifetime)

	// An extend with no TTL takes what is left of the branch's lifetime.
	if rec := e.Do(t, http.MethodPost, base+"/try/branch/extend", api.ExtendProjectEnvironmentBranchRequest{}, nil); rec.Code != http.StatusOK {
		t.Fatalf("extend by the default = %d %s", rec.Code, rec.Body)
	}
	protect := true
	if rec := e.Do(t, http.MethodPatch, base+"/try", api.UpdateProjectEnvironmentRequest{Protected: &protect}, nil); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "deleted at its expiry") {
		t.Fatalf("protect the branch = %d %s; want 409", rec.Code, rec.Body)
	}

	if rec := e.Do(t, http.MethodPost, base+"/try/branch/reset", nil, nil); rec.Code != http.StatusOK {
		t.Fatalf("reset without data = %d %s", rec.Code, rec.Body)
	}
	before, err := store.ProjectEnvironmentBranchBySlug(ctx, acct.ID, project.ID, "try")
	if err != nil {
		t.Fatal(err)
	}

	// Once production binds data, neither a reset nor a create goes ahead,
	// and the refused reset leaves the branch in place.
	if err := store.PutManagedObjectStorageSecret(ctx, state.AppSecret{AccountID: acct.ID, AppID: app.ID, Scope: "production",
		Key: "FILES_BUCKET", Ciphertext: []byte("sealed"), ManagedObjectStorageCredentialID: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	// No binding or bucket stands behind the secret: a resource that is not
	// ready must not turn the refusal into a retryable error.
	refused(t, "/try/branch/reset", nil, http.StatusConflict, api.CodeEnvironmentBranchManagedData)
	after, err := store.ProjectEnvironmentBranchBySlug(ctx, acct.ID, project.ID, "try")
	if err != nil || after.EnvironmentID != before.EnvironmentID {
		t.Fatalf("branch after the refused reset = %+v, %v; want %s untouched", after, err, before.EnvironmentID)
	}
	if err := store.DeleteProjectEnvironmentBranch(ctx, acct.ID, project.ID, "try"); err != nil {
		t.Fatal(err)
	}
	problem = refused(t, "/production/branches", api.CreateProjectEnvironmentBranchRequest{Slug: "try"}, http.StatusConflict, api.CodeEnvironmentBranchManagedData)
	if !strings.Contains(problem.Detail, "free plan") {
		t.Fatalf("data refusal = %q; want it to name the plan", problem.Detail)
	}
	if _, err := store.ProjectEnvironmentBranchBySlug(ctx, acct.ID, project.ID, "try"); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("refused branch lookup = %v; want none", err)
	}
}

// A reset of a branch whose parent binds a bucket is refused before the
// branch is deleted, naming the plan: an account that moved to Free keeps
// its branch until it expires.
func TestEnvironmentBranchFreePlanResetKeepsBranchWithData(t *testing.T) {
	_, restore := apidserver.WithTestIdentities(t)
	defer restore()
	f := newBranchObjectFixture(t)
	acct := f.acct
	acct.Plan = api.PlanFree
	req, rec := apidserver.ProjectRequest(http.MethodPost, "/v1/projects/shop/environments/pr-9/branch/reset", "shop", nil)
	req.SetPathValue("environment", "pr-9")
	f.srv.ResetProjectEnvironmentBranch(rec, req, acct)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), api.CodeEnvironmentBranchManagedData) {
		t.Fatalf("reset = %d %s; want 409 %s", rec.Code, rec.Body, api.CodeEnvironmentBranchManagedData)
	}
	if _, err := f.store.ProjectEnvironmentBranchBySlug(t.Context(), f.acct.ID, f.project.ID, "pr-9"); err != nil {
		t.Fatalf("branch after the refused reset: %v", err)
	}
}

// An account that moved to a smaller plan may hold more branches than it
// allows. A reset is refused before it deletes one, since it could not make
// it again.
func TestEnvironmentBranchResetOverPlanLimitKeepsBranch(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	srv, store, acct := *e.S(), *e.Store(), *e.Acct()
	ctx := t.Context()
	if err := (*srv.RuntimeConfig()).Apply(apidserver.RuntimeConfigEnvironmentBranches, json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	project, err := store.CreateProject(ctx, state.Project{AccountID: acct.ID, Slug: "shop", ProductionBranch: "main"})
	if err != nil {
		t.Fatal(err)
	}
	for _, slug := range []string{"pr-1", "pr-2"} {
		if rec := e.Do(t, http.MethodPost, "/v1/projects/shop/environments/production/branches", api.CreateProjectEnvironmentBranchRequest{Slug: slug}, nil); rec.Code != http.StatusCreated {
			t.Fatalf("branch %s = %d %s", slug, rec.Code, rec.Body)
		}
	}
	before, err := store.ProjectEnvironmentBranchBySlug(ctx, acct.ID, project.ID, "pr-1")
	if err != nil {
		t.Fatal(err)
	}
	acct.Plan = api.PlanFree
	req, rec := apidserver.ProjectRequest(http.MethodPost, "/v1/projects/shop/environments/pr-1/branch/reset", "shop", nil)
	req.SetPathValue("environment", "pr-1")
	srv.ResetProjectEnvironmentBranch(rec, req, acct)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), api.CodePlanLimitApps) {
		t.Fatalf("reset = %d %s; want 403 %s", rec.Code, rec.Body, api.CodePlanLimitApps)
	}
	if after, err := store.ProjectEnvironmentBranchBySlug(ctx, acct.ID, project.ID, "pr-1"); err != nil || after.EnvironmentID != before.EnvironmentID {
		t.Fatalf("branch after the refused reset = %+v, %v; want it untouched", after, err)
	}
}

// A branch made on a larger plan may outlive a smaller plan's lifetime. A
// closed pull request still shortens it to its grace; it cannot grow.
func TestEnvironmentBranchShortensPastPlanLifetime(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	branch := state.ProjectEnvironmentBranch{Slug: "pr-7", CreatedAt: now.Add(-72 * time.Hour), ExpiresAt: now.Add(96 * time.Hour)}
	grace := now.Add(time.Hour)
	for _, hasCopies := range []bool{false, true} {
		if got := apidserver.EnvironmentBranchLifetimeEnd(api.PlanFree, branch, hasCopies, grace); !got.Equal(grace) {
			t.Fatalf("clamped grace = %s; want %s", got, grace)
		}
		if problem := apidserver.EnvironmentBranchLifetimeProblem(api.PlanFree, branch, hasCopies, grace); problem != nil {
			t.Fatalf("shortening refused: %+v", problem)
		}
		later := branch.ExpiresAt.Add(time.Hour)
		if got := apidserver.EnvironmentBranchLifetimeEnd(api.PlanFree, branch, hasCopies, later); !got.Equal(branch.ExpiresAt) {
			t.Fatalf("clamped extension = %s; want the current expiry %s", got, branch.ExpiresAt)
		}
		if problem := apidserver.EnvironmentBranchLifetimeProblem(api.PlanFree, branch, hasCopies, later); problem == nil {
			t.Fatal("an extension past the plan's lifetime was allowed")
		}
	}
}
