//go:build !no_pg

package apidserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestPreviewProductionSubmitFixFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewSubmitFix)
}

func TestProductionRegressionSubmitFixFastAPI(t *testing.T) {
	testPreviewProductionHandoffFastAPI(t, true, false, previewRegressionSubmitFix)
}

type productionDraftTestInput struct {
	fixture                          productionRepairFixture
	attempt, incident, checkout, env string
	newer                            state.Deployment
}

type productionDraftProbe struct {
	AppID, DeploymentID, Runtime string
	stagedGETs                   *atomic.Int32
	observeServing               func(context.Context, string, string) (routeprobe.ServingResult, error)
	otherDeploymentID            string
	useOtherDeploymentOnce       *atomic.Bool
}

func (p productionDraftProbe) serve(t *testing.T, w http.ResponseWriter, r *http.Request, id, path string) {
	if id != p.DeploymentID || (path != "/catalog" && path != "/health") {
		t.Errorf("unexpected production fix probe %s %s", id, path)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, p.Runtime+path, nil)
	if err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	if p.stagedGETs != nil && path == "/catalog" {
		p.stagedGETs.Add(1)
	}
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(res.Body, 2048))
	if err != nil {
		t.Error(err)
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	_ = json.NewEncoder(w).Encode(api.DeploymentResponseCheckResult{AppID: p.AppID, DeploymentID: id,
		Scope: api.DefaultEnvScope, InstanceID: uuid.NewString(), HTTPStatus: res.StatusCode, Body: string(body)})
}

func testProductionDraftSubmission(ctx context.Context, t *testing.T, in productionDraftTestInput, store *state.PgStore, accountID string,
	deploy func(state.Deployment) state.Deployment, probe *atomic.Pointer[productionDraftProbe], github *previewProductionGitHub) confirmedProductionDraft {
	t.Helper()
	f := in.fixture
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	root := t.TempDir()
	remote := filepath.Join(root, "private.git")
	previewRepairGit(ctx, t, f.source, "clone", "--quiet", "--bare", f.source, remote)
	installProductionDraftGitHub(t, root, remote)
	draftFile := filepath.Join(root, "draft.json")
	github.draftFile.Store(&draftFile)
	if in.incident != "" {
		github.failDraftReadOnce.Store(true)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		return previewRepairGit(ctx, t, dir, append([]string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.test"}, args...)...)
	}
	git(in.checkout, "commit", "-qm", "Fix the production catalog")
	selector := []string{"--app", f.app.Slug, "--from-promotion", in.attempt}
	if in.incident != "" {
		selector = []string{"--from-incident", in.incident}
	}
	submit := append([]string{"release", "submit-fix", "--path", in.checkout}, selector...)
	check := append([]string{"release", "repair", "--path", in.checkout, "--env-file", in.env, "--check-fix"}, selector...)
	fail := func(reason string, args ...string) []byte {
		t.Helper()
		data, stderr, err := f.runCLI(args...)
		if err == nil || !strings.Contains(string(data)+stderr, reason) {
			t.Fatalf("expected %q, got %s %s (%v)", reason, data, stderr, err)
		}
		return data
	}
	pass := func(args ...string) []byte {
		t.Helper()
		data, stderr, err := f.runCLI(args...)
		if err != nil {
			t.Fatalf("CLI %s failed: %s %s (%v)", args[1], data, stderr, err)
		}
		return data
	}
	rebase := func(previous string) {
		git(in.checkout, "fetch", "--quiet", "--no-tags", remote, "refs/heads/main")
		git(in.checkout, "rebase", "--onto", "FETCH_HEAD", previous)
	}
	fail("based on the current production branch", submit...)
	rebase(f.commit)
	fail("committed tree differs", submit...)
	pass(check...)

	type submission struct {
		Status      string `json:"status"`
		Base        string `json:"base_commit"`
		Commit      string `json:"fix_commit"`
		Plan        string `json:"plan_hash"`
		Tree        string `json:"tested_source_tree"`
		Diff        string `json:"diff_stat"`
		URL         string `json:"tracking_url"`
		PullRequest string `json:"pull_request_url"`
	}
	review := func() submission {
		t.Helper()
		var result submission
		must(json.Unmarshal(pass(submit...), &result))
		if result.Status != "review_required" || result.Commit != git(in.checkout, "rev-parse", "HEAD") ||
			result.Tree != git(in.checkout, "rev-parse", "HEAD^{tree}") || !strings.Contains(result.Diff, "main.py") {
			t.Fatalf("wrong draft plan: %+v", result)
		}
		return result
	}
	apply := func(plan submission) []string {
		return append(append([]string(nil), submit...), "--fix-commit", plan.Commit, "--expected-base", plan.Base, "--apply", plan.Plan)
	}
	stale := review()
	git(f.source, "commit", "--allow-empty", "-qm", "Production advanced after approval")
	git(f.source, "push", "--quiet", remote, "HEAD:refs/heads/main")
	fail("based on the current production branch", apply(stale)...)
	rebase(stale.Base)
	fail("based on the current production branch", submit...)
	pass(check...)
	plan := review()
	interrupted := fail("did not confirm the draft pull request", apply(plan)...)
	var pending submission
	must(json.Unmarshal(interrupted, &pending))
	if pending.Status != "submission_pending" || pending.Plan != plan.Plan {
		t.Fatalf("lost response did not return a resumable submission: %s", interrupted)
	}
	if in.incident != "" {
		notAttached := fail("Retry to attach it to the incident", apply(plan)...)
		var registration submission
		must(json.Unmarshal(notAttached, &registration))
		if registration.Status != "registration_pending" || registration.PullRequest != "https://github.com/octo/fastapi/pull/43" {
			t.Fatalf("failed registration lost the draft receipt: %s", notAttached)
		}
	}
	var submitted, repeated submission
	must(json.Unmarshal(pass(apply(plan)...), &submitted))
	must(json.Unmarshal(pass(apply(plan)...), &repeated))
	calls, err := os.ReadFile(filepath.Join(root, "creates"))
	must(err)
	if submitted != repeated || submitted.Commit != plan.Commit || submitted.Status != "tracking" ||
		submitted.PullRequest != "https://github.com/octo/fastapi/pull/43" || submitted.URL == "" || string(calls) != "create\n" {
		t.Fatalf("submission did not resume one exact draft: %+v %+v %q", submitted, repeated, calls)
	}
	if in.incident != "" {
		detail, err := f.agent.GetIncident(ctx, in.incident)
		must(err)
		if detail.Regression == nil || detail.Regression.Repair == nil || detail.Regression.Repair.PRNumber != 43 ||
			detail.Regression.Repair.FixCommit != plan.Commit || detail.Regression.Repair.TestedSourceTree != plan.Tree {
			t.Fatalf("incident lost its approved draft and test evidence: %+v", detail.Regression)
		}
	} else {
		draft, err := f.agent.GetPromotionRepairDraft(ctx, f.app.Slug, in.attempt)
		must(err)
		if draft.PRNumber != 43 || draft.FixCommit != plan.Commit || draft.BaseCommit != plan.Base || draft.TestedSourceTree != plan.Tree {
			t.Fatalf("promotion lost its reviewed draft: %+v", draft)
		}
	}
	lookup := func(want string) productionDraftTracking {
		t.Helper()
		var response struct {
			Tracking productionDraftTracking `json:"repair_tracking"`
			Error    any                     `json:"repair_tracking_error"`
		}
		args := map[string]any{
			"app": f.app.Slug, "promotion_attempt_id": in.attempt, "repair_tracking_url": submitted.URL,
		}
		if in.incident != "" {
			args = map[string]any{"app": f.app.Slug, "incident_id": in.incident}
		}
		f.call("gregale_get_incident_bundle", args, &response)
		if response.Error != nil || response.Tracking.Status != want || response.Tracking.Commit != plan.Commit ||
			response.Tracking.PullRequest != submitted.PullRequest || response.Tracking.TrackingURL != submitted.URL {
			t.Fatalf("repair tracking did not return %s: %+v", want, response)
		}
		return response.Tracking
	}
	f.reconnect()
	lookup("pending_preview")
	previewSlug, err := api.PRPreviewSlug(f.app.Slug, 43)
	must(err)
	private, err := store.CreateApp(ctx, state.App{Slug: previewSlug, AccountID: accountID, Type: state.AppTypeApp,
		Status: state.AppActive, RAMMB: 128, PreviewOfSlug: f.app.Slug, PreviewPrNumber: 43,
		PreviewPrState: state.PreviewPrStateOpen, RequireAuthn: true})
	must(err)
	set := state.PRPreviewSet{InstallationID: 77, RepoFullName: "octo/fastapi", PRNumber: 43,
		RootAppID: private.ID, MemberAppIDs: []string{private.ID}}
	runtime := startPreviewRepairRuntime(ctx, t, filepath.Join(in.checkout, productionRepairWorkload))
	build := func(commit string) state.Deployment {
		t.Helper()
		set.CommitSHA = commit
		must(store.PutPRPreviewSet(ctx, set))
		d := deploy(state.Deployment{AppID: private.ID, Kind: state.DeploymentKindPreview, CommitSHA: commit, PRNumber: 43,
			SourceRoot: productionRepairWorkload, TrafficPercent: 100})
		probe.Store(&productionDraftProbe{AppID: private.ID, DeploymentID: d.ID, Runtime: runtime})
		return d
	}
	git(in.checkout, "commit", "--allow-empty", "-qm", "Different preview commit")
	other := build(git(in.checkout, "rev-parse", "HEAD"))
	decoy, err := f.agent.VerifyPreview(ctx, private.Slug, api.PreviewVerificationRequest{
		ParentApp: f.app.Slug, CommitSHA: other.CommitSHA, DeploymentID: other.ID, Path: "/catalog",
	})
	must(err)
	if !decoy.Verified || decoy.HTTPStatus != 200 {
		t.Fatalf("different commit did not produce the decoy pass: %+v", decoy)
	}
	if rejected := lookup("commit_changed"); rejected.Deployment != "" || rejected.Verification != nil || rejected.Verify != nil {
		t.Fatalf("a different commit satisfied the fix: %+v", rejected)
	}
	exact := build(plan.Commit)
	health, err := f.agent.VerifyPreview(ctx, private.Slug, api.PreviewVerificationRequest{
		ParentApp: f.app.Slug, CommitSHA: plan.Commit, DeploymentID: exact.ID, Path: "/health",
	})
	must(err)
	if !health.Verified || health.HTTPStatus != 200 {
		t.Fatalf("the unrelated health check did not pass: %+v", health)
	}
	waiting := lookup("awaiting_verification")
	if waiting.Deployment != exact.ID || waiting.Verify == nil || waiting.Verify.Tool != "gregale_verify_preview" ||
		waiting.Verify.Arguments["head"] != plan.Commit || waiting.Verify.Arguments["deployment_id"] != exact.ID ||
		waiting.Verify.Arguments["path"] != "/catalog" {
		t.Fatalf("wrong exact preview recheck: %+v", waiting)
	}
	var proof api.PreviewVerificationResponse
	f.call(waiting.Verify.Tool, waiting.Verify.Arguments, &proof)
	f.reconnect()
	verified := lookup("verified")
	if !proof.Matches(private.Slug, plan.Commit, exact.ID) || proof.HTTPStatus != 200 ||
		verified.Verification == nil || *verified.Verification != proof || verified.ReviewURL != proof.ReviewURL {
		t.Fatalf("tracked verification lost the exact HTTP response: %+v %+v", proof, verified)
	}
	serving, err := f.admin.GetDeployment(ctx, in.newer.ID)
	must(err)
	if serving.TrafficPercent != 100 {
		t.Fatal("draft PR submission moved production traffic")
	}
	t.Logf("One draft PR %s survived an interrupted response. An HTTP 200 from %s was rejected. Exact commit %s returned HTTP 200 from private preview %s.", submitted.PullRequest, other.CommitSHA, plan.Commit, exact.ID)
	return confirmedProductionDraft{App: private, Set: set, TrackingURL: submitted.URL, FixCommit: plan.Commit}
}

type confirmedProductionDraft struct {
	App                    state.App
	Set                    state.PRPreviewSet
	TrackingURL, FixCommit string
}

type productionDraftTracking struct {
	Status       string                           `json:"status"`
	Commit       string                           `json:"fix_commit"`
	Deployment   string                           `json:"deployment_id"`
	PullRequest  string                           `json:"pull_request_url"`
	TrackingURL  string                           `json:"tracking_url"`
	ReviewURL    string                           `json:"review_url"`
	Verification *api.PreviewVerificationResponse `json:"verification"`
	Verify       *struct {
		Tool      string         `json:"tool"`
		Arguments map[string]any `json:"arguments"`
	} `json:"verify"`
}

func installProductionDraftGitHub(t *testing.T, directory, remote string) {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	const gitScript = `#!/usr/bin/env python3
import os, pathlib, subprocess, sys
args = sys.argv[1:]
uri = "https://github.com/octo/fastapi.git"
if any(arg.startswith("remote.gregale-") for arg in args):
    assert "GREGALE_TOKEN" not in os.environ
    if "--get-url" in args:
        print(uri)
        raise SystemExit(0)
    args = ["-c", "protocol.file.allow=always"] + [
        arg.replace(uri, os.environ["FIXTURE_REPAIR_REMOTE"]) for arg in args
    ]
elif any(arg.startswith(("https://", "http://", "ssh://")) for arg in args):
    raise SystemExit("unexpected network transport")
git = [os.environ["FIXTURE_REPAIR_GIT"], *args]
if "push" in args:
    pushed = subprocess.run(git, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    if pushed.returncode:
        (pathlib.Path(os.environ["FIXTURE_REPAIR_DIRECTORY"]) / "push-error").write_bytes(pushed.stdout)
    raise SystemExit(pushed.returncode)
os.execv(git[0], git)
`
	const githubScript = `#!/usr/bin/env python3
import json, os, pathlib, subprocess, sys
assert "GREGALE_TOKEN" not in os.environ
root = pathlib.Path(os.environ["FIXTURE_REPAIR_DIRECTORY"])
args = sys.argv[1:]
assert args[:4] == ["api", "--hostname", "github.com", "--method"]
method, endpoint = args[4:6]
record = root / "draft.json"
if method == "GET":
    assert endpoint.startswith("repos/octo/fastapi/pulls?")
    fail = root / "lost"
    if fail.exists():
        fail.unlink()
        raise SystemExit(75)
    print("[" + (record.read_text() if record.exists() else "") + "]")
elif method == "POST":
    assert endpoint == "repos/octo/fastapi/pulls" and args[6:] == ["--input", "-"]
    assert not record.exists()
    form = json.load(sys.stdin)
    assert form["draft"] and form["base"] == "main" and form["head"].startswith("gregale-repair/")
    def ref(name):
        commit = subprocess.check_output([os.environ["FIXTURE_REPAIR_GIT"], "--git-dir", os.environ["FIXTURE_REPAIR_REMOTE"],
                                          "rev-parse", "refs/heads/" + name], text=True).strip()
        return dict(ref=name, sha=commit, repo=dict(id=123, full_name="octo/fastapi"))
    record.write_text(json.dumps(dict(number=43, state="open", draft=True, body=form["body"],
                                      head=ref(form["head"]), base=ref(form["base"]))))
    with (root / "creates").open("a") as count:
        count.write("create\n")
    (root / "lost").touch()
    raise SystemExit(75)
else:
    raise SystemExit("unexpected GitHub operation")
`
	for name, script := range map[string]string{"git": gitScript, "gh": githubScript} {
		if err := os.WriteFile(filepath.Join(directory, name), []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("FIXTURE_REPAIR_GIT", git)
	t.Setenv("FIXTURE_REPAIR_REMOTE", remote)
	t.Setenv("FIXTURE_REPAIR_DIRECTORY", directory)
	t.Setenv("PATH", directory+string(os.PathListSeparator)+os.Getenv("PATH"))
}
