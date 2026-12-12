//go:build !no_pg

package main

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestLoadPRPreviewSetCheck_CurrentHeadAndFullClosure(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	accountID, projectID := uuid.NewString(), uuid.NewString()
	rootID, workerID := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into accounts (id, email) values ($1, $2)`, accountID, "preview-set-"+uuid.NewString()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	// Projects belong to an organization since #4882; a raw account insert
	// has none, so seed the personal org the store would have created.
	if _, err := pool.Exec(ctx, `insert into orgs (id, slug, name, personal_org, personal_owner_account_id, plan, status)
		select gen_random_uuid(), 'u-' || substring(replace(a.id::text, '-', '') from 1 for 12), 'Personal', true, a.id, a.plan, a.status
		from accounts a where a.id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into projects (id, account_id, slug) values ($1, $2, $3)`, projectID, accountID, "preview-set-"+uuid.NewString()[:8]); err != nil {
		t.Fatal(err)
	}
	for _, app := range []struct{ id, slug, workload, parent string }{
		{rootID, "pr-42-preview-set-api", "api", "preview-set-api"},
		{workerID, "pr-42-preview-set-worker", "worker", "preview-set-worker"},
	} {
		if _, err := pool.Exec(ctx, `insert into apps
			(id, account_id, slug, ram_mb, max_concurrency, project_id, workload_name,
			 preview_of_slug, preview_pr_number, preview_pr_state)
			values ($1, $2, $3, 256, 1, $4, $5, $6, 42, 'open')`,
			app.id, accountID, app.slug, projectID, app.workload, app.parent); err != nil {
			t.Fatal(err)
		}
	}
	shaA, shaB := strings.Repeat("a", 40), strings.Repeat("b", 40)
	sets := state.NewPgStore(pool)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/preview-set", PRNumber: 42,
		CommitSHA: shaA, RootAppID: rootID, MemberAppIDs: []string{workerID, rootID}}
	if err := sets.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	insertDeployment := func(appID, sha, status string, createdAt time.Time) {
		t.Helper()
		if _, err := pool.Exec(ctx, `insert into deployments (id, app_id, image_digest, kind, status, commit_sha, created_at)
			values ($1, $2, 'sha256:preview-set-fixture', 'preview', $3, $4, $5)`,
			uuid.NewString(), appID, status, sha, createdAt); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now().UTC()
	insertDeployment(rootID, shaA, "live", now)
	insertDeployment(workerID, shaA, "building", now)
	check, err := loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaA)
	if err != nil || !check.CurrentHead || check.Phase != githubdgrpc.CheckPhaseBuilding || check.RootSlug != "pr-42-preview-set-api" {
		t.Fatalf("partial set check = (%+v, %v)", check, err)
	}
	if _, err := pool.Exec(ctx, `update deployments set status = 'failed' where app_id = $1 and commit_sha = $2`, workerID, shaA); err != nil {
		t.Fatal(err)
	}
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaA)
	if err != nil || check.Phase != githubdgrpc.CheckPhaseFailed || !strings.Contains(check.Summary, "worker") {
		t.Fatalf("failed sibling check = (%+v, %v)", check, err)
	}
	insertDeployment(workerID, shaA, "live", now.Add(time.Second))
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaA)
	if err != nil || check.Phase != githubdgrpc.CheckPhaseLive {
		t.Fatalf("all-live set check = (%+v, %v)", check, err)
	}
	environment, err := sets.PRPreviewEnvironmentByRoot(ctx, rootID)
	if err != nil || environment.Set.CommitSHA != shaA || len(environment.Members) != 2 ||
		environment.Members[0].DeploymentStatus != "live" || environment.Members[0].DeploymentID == "" {
		t.Fatalf("customer environment projection = (%+v, %v)", environment, err)
	}
	proof := api.PreviewVerificationResponse{RootSlug: "pr-42-preview-set-api", CommitSHA: shaA,
		DeploymentID: environment.Members[1].DeploymentID, HTTPStatus: 200, Verified: true, CheckedAt: now}
	var generation int64
	if err := pool.QueryRow(ctx, "select generation from github_check_updates where deployment_id = $1", proof.DeploymentID).Scan(&generation); err != nil {
		t.Fatal(err)
	}
	if err := sets.RecordPRPreviewVerification(ctx, accountID, set, proof); err != nil {
		t.Fatal(err)
	}
	storedEnvironment, err := sets.PRPreviewEnvironmentByRoot(ctx, rootID)
	if err != nil || !storedEnvironment.Set.ResponseVerification.Matches(proof.RootSlug, shaA, proof.DeploymentID) {
		t.Fatalf("environment read missing exact receipt: %+v, %v", storedEnvironment.Set.ResponseVerification, err)
	}
	var recordedGeneration int64
	if err := pool.QueryRow(ctx, "select generation from github_check_updates where deployment_id = $1", proof.DeploymentID).Scan(&recordedGeneration); err != nil || recordedGeneration != generation+1 {
		t.Fatalf("recorded check generation = %d, want %d: %v", recordedGeneration, generation+1, err)
	}
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaA)
	if err != nil || !check.Verified || !strings.Contains(check.Summary, "Application response verified (HTTP 200)") ||
		!strings.Contains(check.Summary, "/deployments/"+proof.DeploymentID+")") || !strings.Contains(check.Summary, shaA) {
		t.Fatalf("current preview verification = (%+v, %v)", check, err)
	}
	// An enrolled parent must fail a live preview that only has a manual
	// receipt. Both the native requirement and the exact native receipt are
	// needed before the GitHub App check can succeed.
	parentID := uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into apps (id, account_id, slug, ram_mb, max_concurrency, project_id)
		values ($1, $2, 'preview-set-api', 256, 1, $3)`, parentID, accountID, projectID); err != nil {
		t.Fatal(err)
	}
	if err := sets.UpsertGithubInstallBinding(ctx, state.GitHubBinding{AccountID: accountID, AppID: parentID,
		InstallID: 77, RepoFullName: set.RepoFullName, BindingID: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	policy, err := sets.GetGitHubDeployPolicy(ctx, projectID, accountID)
	if err != nil {
		t.Fatal(err)
	}
	policy.PreviewMode = state.PreviewModeApp
	var latestID string
	var originalGeneration int64
	if err := pool.QueryRow(ctx, `select d.id::text, u.generation from deployments d
		join github_check_updates u on u.deployment_id=d.id
		where d.app_id=$1 and d.commit_sha=$2 order by d.created_at desc, d.id desc limit 1`, workerID, shaA).
		Scan(&latestID, &originalGeneration); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `update github_check_updates set status='succeeded' where deployment_id=$1`, latestID); err != nil {
		t.Fatal(err)
	}
	required := true
	policy, err = sets.UpdateGitHubDeployPolicyWithNativePreview(ctx, policy, parentID, &required)
	if err != nil {
		t.Fatal(err)
	}
	var queuedGeneration int64
	var queuedStatus string
	if err := pool.QueryRow(ctx, `select generation, status from github_check_updates where deployment_id=$1`, latestID).
		Scan(&queuedGeneration, &queuedStatus); err != nil || queuedStatus != "pending" || queuedGeneration != originalGeneration+1 {
		t.Fatalf("existing check was not requeued: %d %q (%v)", queuedGeneration, queuedStatus, err)
	}
	branch := policy
	branch.PreviewMode = state.PreviewModeBranch
	if _, err := sets.UpdateGitHubDeployPolicyWithNativePreview(ctx, branch, parentID, nil); !errors.Is(err, state.ErrNativePreviewRequiresAppMode) {
		t.Fatalf("enrolled project switched to branch mode: %v", err)
	}
	if _, err := sets.UpdateGitHubDeployPolicyWithNativePreview(ctx, policy, uuid.NewString(), &required); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("enrollment with a missing binding = %v", err)
	}
	// Failed policy changes must leave the current version available for
	// the subsequent opt-out below.
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaA)
	if err != nil || check.Verified || check.Phase != githubdgrpc.CheckPhaseFailed ||
		!strings.Contains(check.Summary, "verification unavailable") {
		t.Fatalf("required native preview accepted a manual receipt = (%+v, %v)", check, err)
	}
	required = false
	if _, err := sets.UpdateGitHubDeployPolicyWithNativePreview(ctx, policy, parentID, &required); err != nil {
		t.Fatal(err)
	}
	failedProof := proof
	failedProof.HTTPStatus, failedProof.Verified = 503, false
	if err := sets.RecordPRPreviewVerification(ctx, accountID, set, failedProof); err != nil {
		t.Fatal(err)
	}
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaA)
	if err != nil || check.Verified || check.Phase != githubdgrpc.CheckPhaseLive ||
		!strings.Contains(check.Summary, "Application response check returned HTTP 503") ||
		!strings.Contains(check.Summary, "/deployments/"+proof.DeploymentID+")") {
		t.Fatalf("failed response with a ready preview = (%+v, %v)", check, err)
	}
	// GitHub keys the static check by repository and commit, not PR. A second
	// PR pointing at the same SHA must hold the shared check until it is live.
	otherRootID := uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into apps
		(id, account_id, slug, ram_mb, max_concurrency, project_id, workload_name,
		 preview_of_slug, preview_pr_number, preview_pr_state)
		values ($1, $2, 'pr-43-preview-set-api', 256, 1, $3, 'api', 'preview-set-api', 43, 'open')`,
		otherRootID, accountID, projectID); err != nil {
		t.Fatal(err)
	}
	otherSet := state.PRPreviewSet{InstallationID: 77, RepoFullName: set.RepoFullName, PRNumber: 43,
		CommitSHA: shaA, RootAppID: otherRootID, MemberAppIDs: []string{otherRootID}}
	if err := sets.PutPRPreviewSet(ctx, otherSet); err != nil {
		t.Fatal(err)
	}
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaA)
	if err != nil || check.Phase != githubdgrpc.CheckPhaseBuilding || !strings.Contains(check.Summary, "1/2 PR environments") || !strings.Contains(check.CommentSummary, "all 2 workloads") {
		t.Fatalf("shared SHA with unfinished PR = (%+v, %v)", check, err)
	}
	insertDeployment(otherRootID, shaA, "live", now)
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaA)
	if err != nil || check.Phase != githubdgrpc.CheckPhaseLive || !strings.Contains(check.Summary, "all 2 PR environments") {
		t.Fatalf("shared SHA with both PRs live = (%+v, %v)", check, err)
	}
	set.CommitSHA, set.MemberAppIDs = shaB, []string{rootID}
	if err := sets.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	if err := sets.RecordPRPreviewVerification(ctx, accountID, set, proof); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("old preview verification wrote after a new head: %v", err)
	}
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaA)
	if err != nil || check.CurrentHead {
		t.Fatalf("old head may overwrite new check: (%+v, %v)", check, err)
	}
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaB)
	if err != nil || !check.CurrentHead || check.Phase != githubdgrpc.CheckPhaseBuilding {
		t.Fatalf("new head with no deployment = (%+v, %v)", check, err)
	}
	environment, err = sets.PRPreviewEnvironmentByRoot(ctx, rootID)
	if err != nil || environment.Set.CommitSHA != shaB || len(environment.Members) != 1 || environment.Members[0].DeploymentStatus != "missing" {
		t.Fatalf("new head inherited old deployment: (%+v, %v)", environment, err)
	}
	if err := sets.ClosePRPreviewSet(ctx, 77, set.RepoFullName, 42); err != nil {
		t.Fatal(err)
	}
	check, err = loadPRPreviewSetCheck(ctx, pool, 77, set.RepoFullName, 42, shaB)
	if err != nil || check.CurrentHead {
		t.Fatalf("closed PR may overwrite check: (%+v, %v)", check, err)
	}
	if _, err := pool.Exec(ctx, `update apps set status = 'deleted' where id = $1`, rootID); err != nil {
		t.Fatal(err)
	}
	if _, err := sets.GetPRPreviewSet(ctx, 77, set.RepoFullName, 42); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("tombstoned root retained preview set: %v", err)
	}
}

// A push that skips a member pins it to the commit its live deployment was
// built from; the check and the customer projection read that member there,
// and the next head drops the pins (ADR-20261108150000).
func TestLoadPRPreviewSetCheck_PinnedMemberReadAtItsCommit(t *testing.T) {
	ctx := context.Background()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	accountID, projectID := uuid.NewString(), uuid.NewString()
	rootID, workerID := uuid.NewString(), uuid.NewString()
	if _, err := pool.Exec(ctx, `insert into accounts (id, email) values ($1, $2)`, accountID, "preview-pin-"+uuid.NewString()+"@example.test"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into orgs (id, slug, name, personal_org, personal_owner_account_id, plan, status)
		select gen_random_uuid(), 'u-' || substring(replace(a.id::text, '-', '') from 1 for 12), 'Personal', true, a.id, a.plan, a.status
		from accounts a where a.id = $1`, accountID); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `insert into projects (id, account_id, slug) values ($1, $2, $3)`, projectID, accountID, "preview-pin-"+uuid.NewString()[:8]); err != nil {
		t.Fatal(err)
	}
	for _, app := range []struct{ id, slug, workload, parent string }{
		{rootID, "pr-42-preview-pin-api", "api", "preview-pin-api"},
		{workerID, "pr-42-preview-pin-worker", "worker", "preview-pin-worker"},
	} {
		if _, err := pool.Exec(ctx, `insert into apps
			(id, account_id, slug, ram_mb, max_concurrency, project_id, workload_name,
			 preview_of_slug, preview_pr_number, preview_pr_state)
			values ($1, $2, $3, 256, 1, $4, $5, $6, 42, 'open')`,
			app.id, accountID, app.slug, projectID, app.workload, app.parent); err != nil {
			t.Fatal(err)
		}
	}
	insertDeployment := func(appID, sha, status string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `insert into deployments (id, app_id, image_digest, kind, status, commit_sha, created_at)
			values ($1, $2, 'sha256:preview-pin-fixture', 'preview', $3, $4, now())`,
			uuid.NewString(), appID, status, sha); err != nil {
			t.Fatal(err)
		}
	}
	shaA, shaB, shaC := strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)
	sets := state.NewPgStore(pool)
	set := state.PRPreviewSet{InstallationID: 78, RepoFullName: "octo/preview-pin", PRNumber: 42,
		CommitSHA: shaB, RootAppID: rootID, MemberAppIDs: []string{workerID, rootID}}
	if err := sets.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	insertDeployment(workerID, shaA, "live")
	insertDeployment(rootID, shaB, "live")
	check, err := loadPRPreviewSetCheck(ctx, pool, 78, set.RepoFullName, 42, shaB)
	if err != nil || check.Phase != githubdgrpc.CheckPhaseBuilding {
		t.Fatalf("unpinned worker at old commit = (%+v, %v), want building", check, err)
	}
	head := state.PRPreviewHead{InstallationID: 78, RepoFullName: set.RepoFullName, PRNumber: 42, CommitSHA: shaB}
	stale := head
	stale.CommitSHA = shaA
	if err := sets.PinPRPreviewMembers(ctx, stale, map[string]string{workerID: shaC}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("pin for a superseded head = %v, want not found", err)
	}
	if err := sets.PinPRPreviewMembers(ctx, head, map[string]string{uuid.NewString(): shaA}); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("pin for a non-member = %v, want not found", err)
	}
	if err := sets.PinPRPreviewMembers(ctx, head, map[string]string{workerID: shaA}); err != nil {
		t.Fatal(err)
	}
	check, err = loadPRPreviewSetCheck(ctx, pool, 78, set.RepoFullName, 42, shaB)
	if err != nil || !check.CurrentHead || check.Phase != githubdgrpc.CheckPhaseLive {
		t.Fatalf("pinned worker check = (%+v, %v), want live", check, err)
	}
	environment, err := sets.PRPreviewEnvironmentByRoot(ctx, rootID)
	if err != nil || environment.Set.MemberCommit(workerID) != shaA || len(environment.Members) != 2 ||
		environment.Members[0].DeploymentStatus != "live" || environment.Members[1].DeploymentStatus != "live" {
		t.Fatalf("pinned customer projection = (%+v, %v)", environment, err)
	}
	// The previous release moves commit_sha without knowing the pins; they
	// must not apply to that new head.
	if _, err := pool.Exec(ctx, `update pr_preview_sets set commit_sha = $1 where root_app_id = $2`, shaC, rootID); err != nil {
		t.Fatal(err)
	}
	got, err := sets.GetPRPreviewSet(ctx, 78, set.RepoFullName, 42)
	if err != nil || got.MemberCommitSHAs != nil || got.MemberCommit(workerID) != shaC {
		t.Fatalf("pins leaked to an old-release head = (%+v, %v)", got, err)
	}
	set.CommitSHA = shaC
	if err := sets.PutPRPreviewSet(ctx, set); err != nil {
		t.Fatal(err)
	}
	var pins, pinsHead *string
	if err := pool.QueryRow(ctx, `select member_pins::text, member_pins_head from pr_preview_sets where root_app_id = $1`, rootID).Scan(&pins, &pinsHead); err != nil || pins != nil || pinsHead != nil {
		t.Fatalf("new head kept pins: %v %v %v", pins, pinsHead, err)
	}
}

func TestPreviewBrowserCheck_ExactDeployment(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "browser-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	const repo, slug = "octo/fastapi", "pr-42-browser-fastapi"
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: slug, Type: state.AppTypeApp,
		Status: state.AppActive, PreviewOfSlug: "browser-fastapi", PreviewPrNumber: 42,
		PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.Repeat("a", 40)
	target := state.PreviewBrowserCheckTarget{PRPreviewSet: state.PRPreviewSet{InstallationID: 77, RepoFullName: repo,
		PRNumber: 42, CommitSHA: sha, RootAppID: app.ID, MemberAppIDs: []string{app.ID}}, RunAttempt: 1}
	if err := store.PutPRPreviewSet(ctx, target.PRPreviewSet); err != nil {
		t.Fatal(err)
	}
	insertRelease := func(head string, providerID int64) string {
		t.Helper()
		if _, err := pool.Exec(ctx, "update deployments set status = 'superseded', traffic_percent = 0 where app_id = $1 and status = 'live'", app.ID); err != nil {
			t.Fatal(err)
		}
		id := uuid.NewString()
		if _, err := pool.Exec(ctx, `
			insert into deployments (id, app_id, image_digest, kind, status, commit_sha)
			values ($1, $2, 'sha256:preview-fixture', 'preview', 'live', $3)`, id, app.ID, head); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, `insert into github_deployments (deployment_id, github_deployment_id) values ($1, $2)`, id, providerID); err != nil {
			t.Fatal(err)
		}
		return id
	}
	requireSummary := func(head, expected, unwanted string) {
		t.Helper()
		check, err := loadPRPreviewSetCheck(ctx, pool, 77, repo, 42, head)
		if err != nil || check.Phase != githubdgrpc.CheckPhaseLive || !strings.Contains(check.Summary, expected) ||
			unwanted != "" && strings.Contains(check.Summary, unwanted) {
			t.Fatalf("check = (%+v, %v)", check, err)
		}
	}
	now := time.Now().UTC()
	first := insertRelease(sha, 707)
	failed := api.PreviewBrowserCheck{CommitSHA: sha, DeploymentID: first, WorkflowRunID: "101",
		Outcome: api.PreviewBrowserCheckFailed, FirstFailure: "FastAPI renders docs", ObservedDeployment: first, UpdatedAt: now}
	digest := strings.Repeat("a", 64)
	grant := state.PreviewBrowserGrant{AppID: app.ID, DeploymentID: first, TokenDigest: digest, ExpiresAt: now.Add(time.Minute)}
	target.GitHubDeploymentID = 708
	if err := store.BeginPreviewBrowserCheck(ctx, target, failed, grant); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("mismatched GitHub deployment accepted: %v", err)
	}
	target.GitHubDeploymentID = 707
	if err := store.BeginPreviewBrowserCheck(ctx, target, failed, grant); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AuthorizePreviewBrowserGrant(ctx, app.ID, first, digest, now); err != nil {
		t.Fatal(err)
	}
	requireSummary(sha, "Browser check running", "")
	if err := store.FinishPreviewBrowserCheck(ctx, target, failed); err != nil {
		t.Fatal(err)
	}
	requireSummary(sha, "FastAPI renders docs", "")
	if _, err := store.AuthorizePreviewBrowserGrant(ctx, app.ID, first, digest, now); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("completed job retained browser access: %v", err)
	}
	target.RunAttempt++
	if err := store.BeginPreviewBrowserCheck(ctx, target, failed, grant); err != nil {
		t.Fatal(err)
	}
	rebuild := insertRelease(sha, 708)
	requireSummary(sha, "", first)
	if err := store.FinishPreviewBrowserCheck(ctx, target, failed); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale same-SHA check accepted: %v", err)
	}
	if check, err := store.PreviewBrowserCheck(ctx, rebuild); err != nil || check != nil {
		t.Fatalf("rebuild inherited a browser check: %v, %v", check, err)
	}
	target.CommitSHA = strings.Repeat("b", 40)
	if err := store.PutPRPreviewSet(ctx, target.PRPreviewSet); err != nil {
		t.Fatal(err)
	}
	fixed := insertRelease(target.CommitSHA, 709)
	target.GitHubDeploymentID, target.RunAttempt = 709, 1
	passed := api.PreviewBrowserCheck{CommitSHA: target.CommitSHA, DeploymentID: fixed, WorkflowRunID: "102",
		Outcome: api.PreviewBrowserCheckPassed, ObservedDeployment: fixed, UpdatedAt: now}
	grant.DeploymentID = fixed
	if err := store.BeginPreviewBrowserCheck(ctx, target, passed, grant); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishPreviewBrowserCheck(ctx, target, passed); err != nil {
		t.Fatal(err)
	}
	requireSummary(target.CommitSHA, "Browser check passed for deployment `"+fixed+"`", "FastAPI renders docs")
	if proof, err := store.PreviewBrowserCheck(ctx, fixed); err != nil || proof == nil || proof.ObservedDeployment != fixed {
		t.Fatalf("browser proof = %+v, error = %v", proof, err)
	}
}

func TestStagedProductionBrowserCheckGuardsTraffic(t *testing.T) {
	ctx := t.Context()
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(ctx, pool); err != nil {
		t.Fatal(err)
	}
	store := state.NewPgStore(pool)
	account, err := store.CreateAccount(ctx, "production-browser-"+uuid.NewString()+"@example.test", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	app, err := store.CreateApp(ctx, state.App{AccountID: account.ID, Slug: "staged-fastapi", Type: state.AppTypeApp,
		Status: state.AppActive, RAMMB: 256, MaxConcurrency: 1, RequireAuthn: true})
	if err != nil {
		t.Fatal(err)
	}
	base, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
		Scope: api.DefaultEnvScope, ImageDigest: "sha256:baseline"})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.MarkDeploymentLive(ctx, base.ID); err != nil {
		t.Fatal(err)
	}

	const repo, spec = "octo/fastapi", "tests/production.spec.ts"
	makeCandidate := func(sha string, githubID int64) (state.StagedBrowserCheckTarget, api.PreviewBrowserCheck) {
		t.Helper()
		stateJSON, err := json.Marshal(state.StageState{
			StagedResponsePath: "/healthz", StagedPredecessorID: base.ID, StagedBrowserCheckSpec: spec,
		})
		if err != nil {
			t.Fatal(err)
		}
		d, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindGitHub,
			Scope: api.DefaultEnvScope, ImageDigest: "sha256:candidate", CommitSHA: sha,
			SourceURL: "github://" + repo + "@" + sha, StageState: stateJSON, TrafficPercentExplicit: true})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, "insert into github_deployments (deployment_id, github_deployment_id) values ($1, $2)", d.ID, githubID); err != nil {
			t.Fatal(err)
		}
		target := state.StagedBrowserCheckTarget{AppID: app.ID, Repository: repo, Spec: spec, GitHubDeploymentID: githubID, RunAttempt: 1}
		check := api.PreviewBrowserCheck{CommitSHA: sha, DeploymentID: d.ID, WorkflowRunID: strconv.FormatInt(githubID, 10),
			Outcome: api.PreviewBrowserCheckRunning, UpdatedAt: time.Now().UTC()}
		return target, check
	}
	assertBlocked := func(id string) {
		t.Helper()
		if _, err := store.UpdateDeploymentTraffic(ctx, id, 100, base.ID); !errors.Is(err, state.ErrStagedBrowserCheckRequired) {
			t.Fatalf("promotion of %s without its passing check returned %v", id, err)
		}
		current, err := store.LiveDeploymentForScope(ctx, app.ID, api.DefaultEnvScope)
		if err != nil || current.ID != base.ID || current.TrafficPercent != 100 {
			t.Fatalf("blocked promotion moved traffic: %+v, %v", current, err)
		}
	}

	sha := strings.Repeat("a", 40)
	target, check := makeCandidate(sha, 614)
	grant := state.PreviewBrowserGrant{AppID: app.ID, DeploymentID: check.DeploymentID,
		TokenDigest: strings.Repeat("a", 64), ExpiresAt: check.UpdatedAt.Add(time.Minute)}
	assertBlocked(check.DeploymentID)
	wrong := target
	wrong.Spec = "tests/other.spec.ts"
	if _, err := store.RecordStagedBrowserCheck(ctx, wrong, check, grant); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("wrong spec accepted: %v", err)
	}
	if _, err := store.RecordStagedBrowserCheck(ctx, target, check, grant); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AuthorizePreviewBrowserGrant(ctx, app.ID, check.DeploymentID, grant.TokenDigest, check.UpdatedAt); err != nil {
		t.Fatal(err)
	}
	check.Outcome, check.ObservedDeployment, check.FirstFailure = api.PreviewBrowserCheckFailed, check.DeploymentID, "FastAPI renders docs"
	if _, err := store.RecordStagedBrowserCheck(ctx, target, check, state.PreviewBrowserGrant{}); err != nil {
		t.Fatal(err)
	}
	assertBlocked(check.DeploymentID)
	if _, err := store.AuthorizePreviewBrowserGrant(ctx, app.ID, check.DeploymentID, grant.TokenDigest, check.UpdatedAt); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("failed check retained access: %v", err)
	}
	target.RunAttempt++
	check.Outcome, check.ObservedDeployment, check.FirstFailure = api.PreviewBrowserCheckRunning, "", ""
	if _, err := store.RecordStagedBrowserCheck(ctx, target, check, grant); err != nil {
		t.Fatal(err)
	}
	_, rebuild := makeCandidate(sha, 615)
	assertBlocked(rebuild.DeploymentID)
	check.Outcome, check.ObservedDeployment = api.PreviewBrowserCheckPassed, check.DeploymentID
	if _, err := store.RecordStagedBrowserCheck(ctx, target, check, state.PreviewBrowserGrant{}); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("superseded same-SHA report accepted: %v", err)
	}

	fixedTarget, fixed := makeCandidate(strings.Repeat("b", 40), 616)
	grant.DeploymentID = fixed.DeploymentID
	assertBlocked(fixed.DeploymentID)
	if _, err := store.RecordStagedBrowserCheck(ctx, fixedTarget, fixed, grant); err != nil {
		t.Fatal(err)
	}
	fixed.Outcome, fixed.ObservedDeployment = api.PreviewBrowserCheckPassed, fixed.DeploymentID
	if _, err := store.RecordStagedBrowserCheck(ctx, fixedTarget, fixed, state.PreviewBrowserGrant{}); err != nil {
		t.Fatal(err)
	}
	result, err := store.UpdateDeploymentTraffic(ctx, fixed.DeploymentID, 100, base.ID)
	if err != nil || result.ID != fixed.DeploymentID || result.TrafficPercent != 100 {
		t.Fatalf("passing deployment did not receive traffic: %+v %v", result, err)
	}
}
