//go:build !no_pg

package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type replayDraftFixtureTransport func(*http.Request) (*http.Response, error)

func (f replayDraftFixtureTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func testReplayComparisonDraft(ctx context.Context, t *testing.T, f productionDiagnosisFixture, probe *productionReplayProbe, artifacts productionReplayComparisonArtifacts,
	comparison api.ProductionReplayComparison, repo, checkout, localEnv string, deploy func(state.Deployment) state.Deployment) confirmedProductionDraft {
	t.Helper()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		return previewRepairGit(ctx, t, dir, append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
	}
	serving, err := f.store.DeploymentByID(ctx, probe.serving)
	must(err)
	if git(repo, "rev-parse", "HEAD") != serving.CommitSHA {
		t.Fatal("the production branch must contain the fourth release")
	}
	root := t.TempDir()
	remote := filepath.Join(root, "private.git")
	git(repo, "clone", "--quiet", "--bare", repo, remote)
	git(repo, "--git-dir", remote, "update-ref", "refs/heads/main", serving.CommitSHA)
	// Keep the fourth release's changes. Rerun the check on the rebased fix.
	git(checkout, "commit", "-qm", "Repair the catalog")
	git(checkout, "fetch", "--quiet", remote, "refs/heads/main")
	candidate, err := f.store.DeploymentByID(ctx, comparison.Candidate.DeploymentID)
	must(err)
	git(checkout, "checkout", "--detach", "--quiet", serving.CommitSHA)
	source := filepath.Join(checkout, productionRepairWorkload, "main.py")
	raw, err := os.ReadFile(source)
	must(err)
	fixed := bytes.Replace(raw, []byte("status = 500 if True"), []byte("status = 500 if False"), 1)
	if bytes.Equal(raw, fixed) || !bytes.Contains(fixed, []byte("release-4")) {
		t.Fatal("the repair must preserve the fourth release")
	}
	must(os.WriteFile(source, fixed, 0600))
	git(checkout, "add", productionRepairWorkload+"/main.py")
	git(checkout, "commit", "-qm", "Repair the catalog on the production base")
	fixCommit := git(checkout, "rev-parse", "HEAD")
	tree := git(checkout, "rev-parse", "HEAD^{tree}")
	if fixCommit == candidate.CommitSHA {
		t.Fatal("the fix must have its own commit")
	}
	installProductionDraftGitHub(t, root, remote)

	draftFile := filepath.Join(root, "draft.json")
	probe.server.replayDraftGitHubTransport = replayDraftFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Scheme != "https" || r.URL.Host != "api.github.com" || r.URL.Path != "/repos/octo/fastapi/pulls" ||
			r.URL.Query().Get("head") != "octo:"+api.ProductionReplayDraftBranch(comparison.ID, fixCommit) ||
			r.URL.Query().Get("state") != "all" || r.Header.Get("Authorization") != "Bearer comparison-fixture" {
			return nil, errors.New("unexpected comparison draft lookup")
		}
		raw, err := os.ReadFile(draftFile)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("[" + string(raw) + "]"))}, nil
	})
	selection := []string{"--app", f.app.Slug, "--from-comparison", comparison.ID}
	submit := append([]string{"release", "submit-fix"}, selection...)
	check := append([]string{"release", "repair", "--path", checkout, "--env-file", localEnv, "--check-fix"}, selection...)
	run := func(out any, args ...string) {
		t.Helper()
		data, stderr, err := f.runCLI(args...)
		if err != nil {
			t.Fatalf("comparison draft CLI: %s %s (%v)", data, stderr, err)
		}
		must(json.Unmarshal(data, out))
	}
	var local struct {
		Status  string `json:"status"`
		Tree    string `json:"tested_source_tree"`
		Command string `json:"submit_fix_command"`
	}
	run(&local, check...)
	if local.Status != "passed" || local.Tree != tree || !strings.Contains(local.Command, "--from-comparison "+comparison.ID) {
		t.Fatalf("local check did not pin the rebased fix for review: %+v", local)
	}
	type submission struct {
		api.ProductionReplayDraftPlan
		Status          string `json:"status"`
		ComparisonID    string `json:"comparison_id"`
		PlanHash        string `json:"plan_hash"`
		ApplyCommand    string `json:"apply_command"`
		TrackingCommand string `json:"tracking_command"`
		PullRequestURL  string `json:"pull_request_url"`
	}
	status := append(submit, "--status")
	var before api.ProductionReplayDraft
	run(&before, status...)
	if before.Status != "not_submitted" {
		t.Fatalf("unexpected draft before review: %+v", before)
	}
	review := append(submit, "--path", checkout)
	var plan submission
	run(&plan, review...)
	want := api.ProductionReplayDraftPlan{BaseBranch: "main", BaseCommit: serving.CommitSHA,
		FixCommit: fixCommit, TestedSourceTree: tree, FixtureSHA256: comparison.FixtureSHA256}
	if plan.Status != "review_required" || plan.ProductionReplayDraftPlan != want || plan.ComparisonID != comparison.ID ||
		plan.PlanHash == "" || !strings.Contains(plan.ApplyCommand, "--apply "+plan.PlanHash) {
		t.Fatalf("review did not pin the fix, base, tree and fixture: %+v", plan)
	}
	run(&before, status...)
	if before.Status != "not_submitted" {
		t.Fatal("review changed the saved draft")
	}
	apply := append(review, "--fix-commit", fixCommit, "--expected-base", serving.CommitSHA, "--apply", plan.PlanHash)
	raw, stderr, err := f.runCLI(apply...)
	if err == nil || !strings.Contains(string(raw)+stderr, "GitHub did not confirm the draft") {
		detail, _ := os.ReadFile(filepath.Join(root, "push-error"))
		t.Fatalf("expected an interrupted draft response: %s %s (%v) %s", raw, stderr, err, detail)
	}

	type action struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	}
	type draftResult struct {
		api.ProductionReplayDraft
		Verify *action `json:"verify"`
	}
	args := map[string]any{"app": f.app.Slug, "comparison_id": comparison.ID}
	lookup := func(wantStatus string) draftResult {
		t.Helper()
		var hosted draftResult
		var cli api.ProductionReplayDraft
		f.call("gregale_get_production_comparison_draft", args, &hosted)
		run(&cli, status...)
		if hosted.Status != wantStatus || !reflect.DeepEqual(hosted.ProductionReplayDraft, cli) {
			t.Fatalf("draft lookup wanted %s, CLI %+v, MCP %+v", wantStatus, cli, hosted)
		}
		return hosted
	}
	f.reconnect()
	recovered := lookup("pending_preview")
	if recovered.Plan == nil || *recovered.Plan != want || recovered.PullRequestURL != "https://github.com/octo/fastapi/pull/43" {
		t.Fatalf("lookup did not recover the reviewed draft: %+v", recovered)
	}
	changedPlan := want
	changedPlan.TestedSourceTree = strings.Repeat("a", 40)
	var conflict *api.APIError
	err = f.admin.PrepareProductionReplayDraft(ctx, f.app.Slug, comparison.ID, changedPlan)
	if !errors.As(err, &conflict) || conflict.Problem.Code != api.CodeReleaseReviewChanged {
		t.Fatalf("a different reviewed tree replaced the saved plan: %v", err)
	}
	for range 2 {
		var submitted submission
		run(&submitted, apply...)
		if submitted.Status != "tracking" || submitted.PullRequestURL != recovered.PullRequestURL ||
			!strings.Contains(submitted.TrackingCommand, "--status") {
			t.Fatalf("apply retry did not recover the same draft: %+v", submitted)
		}
	}
	creates, err := os.ReadFile(filepath.Join(root, "creates"))
	must(err)
	if string(creates) != "create\n" {
		t.Fatalf("expected one draft creation, got %q", creates)
	}

	previewSlug, err := api.PRPreviewSlug(f.app.Slug, 43)
	must(err)
	private, err := f.store.CreateApp(ctx, state.App{Slug: previewSlug, AccountID: f.app.AccountID, OrgID: f.app.OrgID,
		Type: state.AppTypeApp, Status: state.AppActive, RAMMB: 128, PreviewOfSlug: f.app.Slug,
		PreviewPrNumber: 43, PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	must(err)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/fastapi", PRNumber: 43,
		RootAppID: private.ID, MemberAppIDs: []string{private.ID}, CommitSHA: fixCommit}
	must(f.store.PutPRPreviewSet(ctx, set))
	makePreview := func(commit string) state.Deployment {
		return deploy(state.Deployment{AppID: private.ID, Kind: state.DeploymentKindPreview, CommitSHA: commit, PRNumber: 43,
			SourceRoot: productionRepairWorkload, TrafficPercent: 100})
	}
	recordArtifact := func(d state.Deployment) state.Deployment {
		t.Helper()
		artifact := archiveProductionReplaySource(t, checkout, d.ID, "release-4", false)
		must(f.store.SetDeploymentRootfs(ctx, d.ID, artifact.key, artifact.key, 4096))
		d, err := f.store.DeploymentByID(ctx, d.ID)
		must(err)
		artifacts[d.ID] = artifact
		probe.sources[d.ID] = productionReplayFixtureRelease{Deployment: d, artifact: artifact}
		return d
	}
	exact := recordArtifact(makePreview(fixCommit))
	waiting := lookup("awaiting_verification")
	if waiting.DeploymentID != exact.ID || waiting.Preview != private.Slug || waiting.Verify == nil ||
		waiting.Verify.Tool != "gregale_verify_production_comparison_preview" || waiting.Verify.Arguments["deployment_id"] != exact.ID {
		t.Fatalf("verification action did not select the exact private preview: %+v", waiting)
	}
	var started draftResult
	f.call(waiting.Verify.Tool, waiting.Verify.Arguments, &started)
	pending := lookup("verifying")
	if started.Status != "verifying" || pending.Verification == nil || pending.Verification.ID == "" {
		t.Fatalf("could not recover pending preview check: %+v %+v", started, pending)
	}
	verify := append(submit, "--verify-preview", exact.ID)
	var retry api.ProductionReplayDraft
	run(&retry, verify...)
	if retry.Verification == nil || retry.Verification.ID != pending.Verification.ID {
		t.Fatalf("verification retry did not recover the same run: %+v", retry)
	}
	probe.drive(ctx, t, pending.Verification.ID)
	result := lookup("verified")
	proof := result.Verification
	if proof == nil || proof.DeploymentID != exact.ID || proof.IsolatedDeploymentID == "" || proof.IsolatedDeploymentID == exact.ID ||
		proof.ArtifactPin != state.APISandboxArtifactPin(exact) || proof.Method != http.MethodGet || proof.Path != "/catalog" ||
		proof.HTTPStatus != 200 || proof.CheckedAt == nil || result.Plan == nil || *result.Plan != want {
		t.Fatalf("verification lost the exact preview artifact and fixture: %+v", result)
	}
	sandbox, err := f.store.AppBySlugIncludingDeleted(ctx, apiSandboxSlug(proof.ID))
	must(err)
	operation, err := f.store.GetAPISandboxOperation(ctx, sandbox.ID)
	must(err)
	if operation.Scenario == nil {
		t.Fatal("the preview sandbox has no saved scenario")
	}
	seed, digest, problem := productionReplayFixture(operation.Scenario.Seed)
	if problem != nil || digest != comparison.FixtureSHA256 ||
		string(seed) != `{"catalog_failure":true,"order_id":9007199254740993}` {
		t.Fatal("the preview sandbox did not receive the exact retained synthetic fixture")
	}

	replacement := makePreview(fixCommit)
	replaced := lookup("awaiting_verification")
	if replaced.DeploymentID != replacement.ID || replaced.Verification != nil {
		t.Fatalf("the replacement preview reused obsolete evidence: %+v", replaced)
	}
	refused := f.callRaw(waiting.Verify.Tool, waiting.Verify.Arguments)
	if !refused.IsError {
		t.Fatal("MCP accepted the superseded preview deployment")
	}
	raw, stderr, err = f.runCLI(verify...)
	if err == nil || !strings.Contains(string(raw)+stderr, "select the current exact private preview") {
		t.Fatalf("CLI accepted the superseded preview: %s %s (%v)", raw, stderr, err)
	}
	raw, err = os.ReadFile(draftFile)
	must(err)
	var changed replayDraftGitHubPR
	must(json.Unmarshal(raw, &changed))
	changed.Head.SHA = strings.Repeat("f", 40)
	raw, err = json.Marshal(changed)
	must(err)
	must(os.WriteFile(draftFile, raw, 0600))
	if changed := lookup("commit_changed"); changed.Verification != nil || changed.DeploymentID != "" {
		t.Fatalf("the new head exposed stale evidence: %+v", changed)
	}
	current, err := probe.server.soleProductionDeployment(ctx, f.app.ID)
	must(err)
	if current != serving.ID || probe.calls.Load() != 3 {
		t.Fatalf("draft verification changed production or ran extra checks: %s (%d checks)", current, probe.calls.Load())
	}
	t.Logf("One draft %s recovered through CLI and MCP. GET /catalog returned HTTP 200 from isolated deployment %s booted from private preview %s. Production kept serving %s.", recovered.PullRequestURL, proof.IsolatedDeploymentID, exact.ID, current)
	changed.Head.SHA, changed.Draft = fixCommit, false
	raw, err = json.Marshal(changed)
	must(err)
	must(os.WriteFile(draftFile, raw, 0600))
	replacement = recordArtifact(replacement)
	ready := lookup("awaiting_verification")
	f.call(ready.Verify.Tool, ready.Verify.Arguments, &started)
	pending = lookup("verifying")
	if pending.Verification == nil {
		t.Fatal("the ready-for-review PR did not retain the new exact verification")
	}
	probe.drive(ctx, t, pending.Verification.ID)
	if verified := lookup("verified"); verified.Verification == nil || verified.Verification.DeploymentID != replacement.ID {
		t.Fatalf("the ready-for-review PR lost its exact preview proof: %+v", verified)
	}
	return confirmedProductionDraft{App: private, Set: set, FixCommit: fixCommit}

}
