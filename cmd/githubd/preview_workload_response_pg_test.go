//go:build !no_pg

package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestGitHubCheckRequiresMultiWorkloadPreviewResponses(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	store := state.NewPgStore(pool)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	account, err := store.CreateAccount(ctx, "workload-http@example.test", api.PlanPro)
	must(err)
	ctx = githubscope.WithAccount(ctx, account.ID)
	create := func(slug string) state.App {
		t.Helper()
		app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "pr-42-" + slug,
			Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128,
			PreviewOfSlug: slug, PreviewPrNumber: 42, PreviewPrState: state.PreviewPrStateOpen})
		must(err)
		return app
	}
	frontend, backend := create("web"), create("api")
	fixtures := workloadHTTPDeploymentFixtures(t)
	for i := range fixtures {
		id, err := uuid.Parse(fixtures[i].ID)
		must(err)
		fixtures[i].ID = id.String()
	}
	insert := func(fixture state.Deployment, app state.App) {
		t.Helper()
		receipt, err := apihostingreceipt.Decode(fixture.APIHostingReceipt)
		must(err)
		receipt.AppID, receipt.DeploymentID, receipt.Smoke.DeploymentID = app.ID, fixture.ID, fixture.ID
		receipt.Source.CommitSHA = fixture.CommitSHA
		raw, err := apihostingreceipt.Encode(receipt)
		must(err)
		_, err = pool.Exec(ctx, `insert into deployments
			(id, app_id, image_digest, kind, status, commit_sha, pr_number, stage_state, api_hosting_receipt)
			values ($1, $2, 'sha256:preview-fixture', 'preview', $3, $4, 42, $5, $6)`,
			fixture.ID, app.ID, fixture.Status, fixture.CommitSHA, fixture.StageState, raw)
		must(err)
	}
	insert(fixtures[0], frontend)
	insert(fixtures[1], backend)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/api", PRNumber: 42, CommitSHA: fixtures[1].CommitSHA,
		RootAppID: frontend.ID, MemberAppIDs: []string{frontend.ID, backend.ID}}
	must(store.PutPRPreviewSet(ctx, set))
	read := func() previewSetCheck {
		t.Helper()
		check, err := loadPRPreviewSetCheck(ctx, pool, set.InstallationID, set.RepoFullName, set.PRNumber, set.CommitSHA)
		must(err)
		if !check.CurrentHead {
			t.Fatal("check did not represent the current preview set")
		}
		return check
	}

	checks, runs := recordingChecks(t)
	failed := read()
	if failed.Phase != githubdgrpc.CheckPhaseFailed || failed.Verified ||
		!strings.Contains(failed.Summary, "`web` · Application response verification verified (HTTP 200)") ||
		!strings.Contains(failed.Summary, "`api` · Application response verification failed (HTTP 503)") ||
		!strings.Contains(failed.Summary, fixtures[1].ID) {
		t.Fatalf("backend did not fail the aggregate check: %+v", failed)
	}
	if os.Getenv("GREGALE_TEST_WORKLOAD_HTTP_RECEIPTS") != "" {
		deployment, err := store.DeploymentByID(ctx, fixtures[1].ID)
		must(err)
		proof := state.NativePRPreviewDeploymentVerification(deployment, backend.Slug, githubd.PlatformDomain())
		if proof == nil || proof.Diagnostics == nil || !strings.Contains(failed.Summary, proof.Diagnostics.URL) {
			t.Fatalf("GitHub check lost the failed deployment's diagnostic link: %s", failed.Summary)
		}
	}
	must(checks.WritePreviewCheckForInstallation(ctx, set.InstallationID, set.RepoFullName, set.CommitSHA, failed.Phase, "", failed.Summary))
	if len(*runs) != 1 || (*runs)[0].Conclusion != "failure" {
		t.Fatalf("unexpected GitHub check: %+v", *runs)
	}

	set.CommitSHA = fixtures[2].CommitSHA
	must(store.PutPRPreviewSet(ctx, set))
	must(store.PinPRPreviewMembers(ctx, state.PRPreviewHead{InstallationID: set.InstallationID, RepoFullName: set.RepoFullName,
		PRNumber: set.PRNumber, CommitSHA: set.CommitSHA}, map[string]string{frontend.ID: fixtures[0].CommitSHA}))
	if pending := read(); pending.Phase != githubdgrpc.CheckPhaseBuilding || pending.Verified || strings.Contains(pending.Summary, "HTTP 503") {
		t.Fatalf("new head inherited the old backend check: %+v", pending)
	}
	insert(fixtures[2], backend)
	passed := read()
	if passed.Phase != githubdgrpc.CheckPhaseLive || !passed.Verified || !strings.Contains(passed.Summary, fixtures[2].ID) ||
		strings.Contains(passed.Summary, fixtures[1].ID) || strings.Count(passed.Summary, "HTTP 200") != 2 {
		t.Fatalf("new head did not verify the replacement and pinned frontend: %+v", passed)
	}
	must(checks.WritePreviewCheckForInstallation(ctx, set.InstallationID, set.RepoFullName, set.CommitSHA, passed.Phase, "", passed.Summary))
	if len(*runs) != 2 || (*runs)[0].Conclusion != "failure" || (*runs)[1].Conclusion != "success" {
		t.Fatalf("unexpected GitHub check results: %+v", *runs)
	}

	_, err = pool.Exec(ctx, "update deployments set api_hosting_receipt = '{}'::jsonb where id = $1", fixtures[2].ID)
	must(err)
	if missing := read(); missing.Phase != githubdgrpc.CheckPhaseFailed || missing.Verified ||
		!strings.Contains(missing.Summary, "`api` · Application response verification unavailable") {
		t.Fatalf("a serving backend bypassed its required check: %+v", missing)
	}
}

func workloadHTTPDeploymentFixtures(t *testing.T) []state.Deployment {
	t.Helper()
	if file := os.Getenv("GREGALE_TEST_WORKLOAD_HTTP_RECEIPTS"); file != "" {
		raw, err := os.ReadFile(file)
		var fixtures []state.Deployment
		if err != nil || json.Unmarshal(raw, &fixtures) != nil || len(fixtures) != 3 {
			t.Fatalf("could not load the three workload check receipts: %v", err)
		}
		return fixtures
	}
	native := previewPublicationFixtures(t)
	fromFixture := func(d api.DeploymentResponse, status state.DeploymentStatus) state.Deployment {
		return state.Deployment{ID: d.ID, AppID: d.AppID, CommitSHA: d.CommitSHA, Kind: state.DeploymentKindPreview,
			Status: status, PRNumber: 42, StageState: d.StageState, APIHostingReceipt: d.APIHostingReceipt}
	}
	web := fromFixture(native[1], state.DeployLive)
	web.ID, web.CommitSHA = uuid.NewString(), native[0].CommitSHA
	return []state.Deployment{web, fromFixture(native[0], state.DeployFailed), fromFixture(native[1], state.DeployLive)}
}
