//go:build !no_pg

package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestRequiredEnvironmentBrowserCheckTracksSelectedReleases(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	account, err := store.CreateAccount(ctx, "browser-set@example.test", api.PlanPro)
	must(err)
	ctx = githubscope.WithAccount(ctx, account.ID)
	project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "browser-set", ProductionBranch: "main"})
	must(err)
	policy := state.DefaultGitHubDeployPolicy(project.ID, account.ID)
	policy.PreviewBrowserSpec = "tests/preview.spec.ts"
	_, err = store.UpsertGitHubDeployPolicy(ctx, policy)
	must(err)
	create := func(parent string) state.App {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, ProjectID: project.ID,
			Slug: "pr-42-" + parent, WorkloadName: parent, Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128,
			PreviewOfSlug: parent, PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
		must(err)
		return app
	}
	frontend, backend := create("web"), create("api")
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/api", PRNumber: 42, CommitSHA: strings.Repeat("a", 40),
		RootAppID: frontend.ID, MemberAppIDs: []string{frontend.ID, backend.ID}}
	must(store.PutPRPreviewSet(ctx, set))
	insert := func(app state.App, providerID int64) string {
		t.Helper()
		_, err := pool.Exec(ctx, "update deployments set status = 'superseded', traffic_percent = 0 where app_id = $1 and status = 'live'", app.ID)
		must(err)
		id := uuid.NewString()
		_, err = pool.Exec(ctx, `insert into deployments (id, app_id, image_digest, kind, status, commit_sha, pr_number)
          values ($1, $2, 'preview-fixture', 'preview', 'live', $3, 42)`, id, app.ID, set.CommitSHA)
		must(err)
		_, err = pool.Exec(ctx, `insert into github_deployments (deployment_id, github_deployment_id) values ($1, $2)`, id, providerID)
		must(err)
		return id
	}
	web := insert(frontend, 701)
	broken := insert(backend, 702)
	read := func(phase githubdgrpc.CheckPhase, expected ...string) previewSetCheck {
		t.Helper()
		check, err := loadPRPreviewSetCheck(ctx, pool, set.InstallationID, set.RepoFullName, set.PRNumber, set.CommitSHA)
		must(err)
		if check.Phase != phase || !check.CurrentHead {
			t.Fatalf("unexpected check: %+v", check)
		}
		for _, value := range expected {
			if !strings.Contains(check.Summary, value) {
				t.Fatalf("missing %q in %q", value, check.Summary)
			}
		}
		return check
	}
	start := func(anchor, run string, providerID int64) (state.PreviewBrowserSelection, api.PreviewBrowserCheck) {
		t.Helper()
		env, err := store.PRPreviewEnvironmentByRoot(ctx, frontend.ID)
		must(err)
		selection := state.SelectPreviewBrowserWorkloads(env.Set, env.Members)
		now := time.Now().UTC()
		check := api.PreviewBrowserCheck{CommitSHA: set.CommitSHA, Repository: set.RepoFullName, DeploymentID: anchor,
			Spec: policy.PreviewBrowserSpec, SpecSHA256: strings.Repeat("1", 64), Workloads: selection.Workloads, WorkflowRunID: run, RunAttempt: 1,
			Outcome: api.PreviewBrowserCheckRunning, UpdatedAt: now}
		var grants []state.PreviewBrowserGrant
		for appID, deployment := range selection.Deployments {
			grants = append(grants, state.PreviewBrowserGrant{AppID: appID, DeploymentID: deployment,
				TokenDigest: strings.Repeat("c", 64), ExpiresAt: now.Add(time.Minute)})
		}
		if _, err := store.RecordPreviewEnvironmentBrowserCheck(ctx, selection, providerID+999, check, grants); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("accepted wrong GitHub deployment: %v", err)
		}
		check, err = store.RecordPreviewEnvironmentBrowserCheck(ctx, selection, providerID, check, grants)
		must(err)
		return selection, check
	}

	read(githubdgrpc.CheckPhaseBuilding, "required preview browser check")
	selection, failed := start(broken, "101", 702)
	if _, err := store.AuthorizePreviewBrowserGrant(ctx, frontend.ID, web, strings.Repeat("c", 64), time.Now()); err != nil {
		t.Fatal(err)
	}
	backendURL := "https://" + hostidentity.BuildDeploymentHost(hostidentity.DeploySuffix(), 1, backend.Slug)
	failure := api.PreviewRequestURLLookup{URL: backendURL, RequestID: wire.NewRequestID()}
	must(store.RecordPreviewBrowserRequestFailure(ctx, backend.ID, broken, strings.Repeat("d", 64),
		api.PreviewRequestURLLookup{URL: backendURL, RequestID: wire.NewRequestID()}, 502))
	must(store.RecordPreviewBrowserRequestFailure(ctx, backend.ID, broken, strings.Repeat("c", 64), failure, 500))
	must(store.RecordPreviewBrowserRequestFailure(ctx, backend.ID, broken, strings.Repeat("c", 64),
		api.PreviewRequestURLLookup{URL: backendURL, RequestID: wire.NewRequestID()}, 503))
	pending, err := store.CurrentPreviewEnvironmentBrowserCheck(ctx, selection)
	must(err)
	if pending == nil || pending.FailedRequest != nil {
		t.Fatal("an in-progress check published its browser request")
	}
	read(githubdgrpc.CheckPhaseBuilding, "Required browser check running", web, broken)
	failed.Outcome, failed.FirstFailure, failed.ObservedWorkloads = api.PreviewBrowserCheckFailed, "Catalog renders", []string{web, broken}
	_, err = store.RecordPreviewEnvironmentBrowserCheck(ctx, selection, 702, failed, nil)
	must(err)
	if _, err := store.AuthorizePreviewBrowserGrant(ctx, frontend.ID, web, strings.Repeat("c", 64), time.Now()); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("completed check still authorizes a browser grant: %v", err)
	}
	checks, runs := recordingChecks(t)
	result := read(githubdgrpc.CheckPhaseFailed, "Catalog renders", failed.WorkflowURL(set.RepoFullName), web, broken,
		"HTTP 500", "Diagnose failed request", "diagnose_browser="+failed.ID, "Reproduce locally", "reproduce_browser="+failed.ID)
	if strings.Contains(result.Summary, failure.RequestID) {
		t.Fatal("the public check exposed a protected diagnostic lookup")
	}
	must(checks.WritePreviewCheckForInstallation(ctx, set.InstallationID, set.RepoFullName, set.CommitSHA, result.Phase, "", result.Summary))
	original := set.CommitSHA
	set.CommitSHA = strings.Repeat("b", 40)
	must(store.PutPRPreviewSet(ctx, set))
	must(store.PinPRPreviewMembers(ctx, state.PRPreviewHead{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
		PRNumber: set.PRNumber, CommitSHA: set.CommitSHA}, map[string]string{frontend.ID: original}))
	fixed := insert(backend, 703)
	read(githubdgrpc.CheckPhaseBuilding, "required preview browser check")
	if _, err := store.RecordPreviewEnvironmentBrowserCheck(ctx, selection, 702, failed, nil); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("accepted a stale result for another head: %v", err)
	}
	refreshed, passed := start(fixed, "102", 703)
	if passed.Workloads[0].DeploymentID != web || passed.Workloads[0].CommitSHA != original {
		t.Fatalf("lost the pinned frontend: %+v", passed.Workloads)
	}
	passed.Outcome, passed.ObservedWorkloads = api.PreviewBrowserCheckPassed, []string{web, fixed}
	_, err = store.RecordPreviewEnvironmentBrowserCheck(ctx, refreshed, 703, passed, nil)
	must(err)
	result = read(githubdgrpc.CheckPhaseLive, "Required browser check passed", web, fixed,
		"Compare with previous failed browser check", "failed_browser_check="+failed.ID, "fix_browser_check="+passed.ID)
	must(checks.WritePreviewCheckForInstallation(ctx, set.InstallationID, set.RepoFullName, set.CommitSHA, result.Phase, "", result.Summary))
	if len(*runs) != 2 || (*runs)[0].Conclusion != "failure" || (*runs)[1].Conclusion != "success" {
		t.Fatalf("unexpected GitHub checks: %+v", *runs)
	}
	set.CommitSHA = strings.Repeat("d", 40)
	must(store.PutPRPreviewSet(ctx, set))
	saved, err := store.PreviewEnvironmentBrowserCheck(ctx, frontend.ID, failed.ID)
	must(err)
	if saved == nil || saved.Outcome != api.PreviewBrowserCheckFailed || saved.Workloads[1].DeploymentID != broken ||
		saved.WorkflowURL(set.RepoFullName) == "" || saved.FailedRequest == nil ||
		saved.FailedRequest.Lookup.RequestID != failure.RequestID || saved.FailedRequest.DeploymentID != broken ||
		saved.FailedRequest.HTTPStatus != 500 {
		t.Fatalf("failed run was not retained: %+v", saved)
	}
	must(store.PinPRPreviewMembers(ctx, state.PRPreviewHead{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
		PRNumber: set.PRNumber, CommitSHA: set.CommitSHA}, map[string]string{frontend.ID: original}))
	assertionDeployment := insert(backend, 704)
	assertionSelection, assertion := start(assertionDeployment, "103", 704)
	assertion.Outcome, assertion.FirstFailure = api.PreviewBrowserCheckFailed, "Catalog heading matches"
	_, err = store.RecordPreviewEnvironmentBrowserCheck(ctx, assertionSelection, 704, assertion, nil)
	must(err)
	result = read(githubdgrpc.CheckPhaseFailed, "Catalog heading matches", assertion.WorkflowURL(set.RepoFullName))
	if strings.Contains(result.Summary, "Diagnose failed request") {
		t.Fatal("an assertion-only failure displayed request diagnostics")
	}
	outbox := githubd.NewPGCheckUpdateStore(pool)
	update, err := outbox.Claim(ctx)
	must(err)
	must(outbox.Complete(ctx, update))
}
