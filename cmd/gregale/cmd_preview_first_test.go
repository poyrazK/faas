package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPreviewFirstPlansAppliesAndResumes(t *testing.T) {
	setPreviewTestAuth(t)
	const pullRequest = "https://github.com/acme/api/pull/42"
	const operation = "review-operation"
	const repository = "https://github.com/acme/api"
	var paths []string
	var applies atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		out := api.FirstGitPreview{OperationID: operation, PullRequest: pullRequest, Visibility: api.AppVisibilityInternal}
		if r.URL.Path == "/v1/first-git-previews/plan" {
			var input api.FirstGitPreviewPlanRequest
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.CheckPath != "/ready" {
				t.Errorf("incorrect CLI plan input: %+v", input)
			}
			switch {
			case input.PullRequest == pullRequest && input.RepositoryURL == "" && input.SourceRoot == "api":
				out.Status = "review_required"
			case input.RepositoryURL == repository && input.PullRequest == "" && input.SourceRoot == "":
				out.Status, out.PullRequest, out.RepositoryURL = "quota_blocked", "", repository
				out.Quota = &api.FirstGitPreviewQuota{NeedsAppSlot: true}
			default:
				t.Errorf("incorrect CLI source selector: %+v", input)
			}
		} else {
			var input api.FirstGitPreviewOperation
			if json.NewDecoder(r.Body).Decode(&input) != nil || input.OperationID != operation {
				t.Errorf("CLI did not reuse the operation: %+v", input)
			}
			if input.ActivateProduction {
				out.Activation = &api.FirstGitProductionActivation{ProductionURL: "https://api.apps.example.test/ready", Visibility: api.AppVisibilityPublic, TrafficPercent: 100}
				out.DeploymentID = "staged-release"
				if r.URL.Path == "/v1/first-git-previews/apply" {
					if input.ActivationReview != "signed-review" {
						t.Error("CLI did not apply the signed activation review")
					}
					out.Status, out.Visibility = api.FirstGitActivationPending, api.AppVisibilityPublic
				} else {
					out.Status, out.Activation.ReviewToken = api.FirstGitActivationReviewRequired, "signed-review"
				}
				writeJSONTest(w, out)
				return
			}
			if input.StageProduction {
				if r.URL.Path == "/v1/first-git-previews/apply" {
					w.WriteHeader(http.StatusAccepted)
					writeJSONTest(w, map[string]string{"id": "staged-release"})
					return
				}
				out.Production = &api.FirstGitProductionStage{PreviewDeploymentID: "verified-preview", Scope: api.DefaultEnvScope, TrafficPercent: 0}
				out.DeploymentID, out.Status = "staged-release", "pending"
				if r.URL.Path == "/v1/first-git-previews/verify" {
					out.Status, out.Verified = "verified", true
				}
				writeJSONTest(w, out)
				return
			}
			out.DeploymentID = "exact-release"
			out.Status = "pending"
			if r.URL.Path == "/v1/first-git-previews/apply" && applies.Add(1) == 1 {
				out.DeploymentID, out.Status = "", "configuration_required"
				out.MissingKeys = []string{"PREVIEW_TEST_TOKEN"}
				out.SecretEntry = &api.FirstGitPreviewSecretEntry{
					Key: "PREVIEW_TEST_TOKEN", Scope: api.PreviewEnvScope, EntryURL: "https://gregale.dev/cli-auth?secret=fixture",
				}
			}
			if r.URL.Path == "/v1/first-git-previews/verify" {
				out.Status, out.Verified = "verified", true
			}
			if r.URL.Path == "/v1/first-git-previews/enable-previews" {
				out.Status, out.Verified, out.AutomaticPreviews = "verified", true, true
				out.RepositoryPreviews = input.RepositoryScope
			}
		}
		writeJSONTest(w, out)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)

	cases := []struct {
		args   []string
		status string
		exit   int
	}{
		{[]string{"--source-root", "api", "--check-path", "/ready", pullRequest}, "review_required", 0},
		{[]string{"--check-path", "/ready", repository}, "quota_blocked", 1},
		{[]string{"--resume", operation, "--yes"}, "configuration_required", 1},
		{[]string{"--resume", operation, "--yes"}, "pending", 0},
		{[]string{"--resume", operation}, "verified", 0},
		{[]string{"--resume", operation, "--enable-previews"}, "verified", 0},
		{[]string{"--resume", operation, "--enable-repository-previews"}, "verified", 0},
		{[]string{"--resume", operation, "--stage-production", "--yes"}, "pending", 0},
		{[]string{"--resume", operation, "--stage-production"}, "verified", 0},
		{[]string{"--resume", operation, "--activate-production"}, api.FirstGitActivationReviewRequired, 0},
		{[]string{"--resume", operation, "--activate-production", "--activation-review", "signed-review", "--yes"}, api.FirstGitActivationPending, 0},
	}
	var stdout, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &stdout, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	for _, test := range cases {
		stdout.Reset()
		stderr.Reset()
		args := append([]string{"--json", "preview", "first"}, test.args...)
		code := run(args)
		var out api.FirstGitPreview
		if code != test.exit || json.Unmarshal(stdout.Bytes(), &out) != nil || out.Status != test.status || out.OperationID != operation {
			t.Fatalf("preview first %v returned %d: %s %s", test.args, code, stdout.String(), stderr.String())
		}
		if reflect.DeepEqual(test.args, []string{"--resume", operation, "--enable-previews"}) && !out.AutomaticPreviews {
			t.Fatal("CLI discarded the automatic preview enrollment")
		}
		if reflect.DeepEqual(test.args, []string{"--resume", operation, "--enable-repository-previews"}) && !out.RepositoryPreviews {
			t.Fatal("CLI discarded the repository preview enrollment")
		}
		if len(test.args) > 2 && test.args[2] == "--stage-production" &&
			(out.Production == nil || out.Production.TrafficPercent != 0 || out.DeploymentID != "staged-release") {
			t.Fatal("CLI discarded the zero-traffic production stage receipt")
		}
		if len(test.args) > 2 && test.args[2] == "--activate-production" &&
			(out.Activation == nil || out.Activation.TrafficPercent != 100 || out.DeploymentID != "staged-release") {
			t.Fatal("CLI discarded the exact production activation receipt")
		}
		if out.Status == "configuration_required" && (out.SecretEntry == nil || out.SecretEntry.Scope != api.PreviewEnvScope) {
			t.Fatal("CLI discarded the secure setup handoff")
		}
	}
	if code := run([]string{"preview", "first", "--resume", operation, "--activate-production", "--yes"}); code != 1 {
		t.Fatal("CLI applied activation without the review token")
	}
	want := []string{"/v1/first-git-previews/plan", "/v1/first-git-previews/plan", "/v1/first-git-previews/apply", "/v1/first-git-previews/apply", "/v1/first-git-previews/status", "/v1/first-git-previews/verify", "/v1/first-git-previews/enable-previews", "/v1/first-git-previews/enable-previews", "/v1/first-git-previews/apply", "/v1/first-git-previews/status", "/v1/first-git-previews/verify", "/v1/first-git-previews/verify", "/v1/first-git-previews/apply"}
	if !reflect.DeepEqual(paths, want) {
		t.Fatalf("CLI called %v, want %v", paths, want)
	}
}

func TestPreviewFirstTracksProduction(t *testing.T) {
	setPreviewTestAuth(t)
	const operation = "original-operation"
	const review = "reviewed-production-branch"
	sha := strings.Repeat("c", 40)
	var requests []api.FirstGitTrackingRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/first-git-previews/production-tracking" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var req api.FirstGitTrackingRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		requests = append(requests, req)
		out := api.FirstGitProductionTracking{Status: "tracking", App: "api", Repository: "acme/api", Branch: "main", HeadSHA: sha}
		if req.ReviewToken == "" && req.CommitSHA == "" {
			out.Status, out.ReviewToken = "review_required", review
		}
		if req.CommitSHA != "" {
			out.Release = &api.GitHubPushRelease{CommitSHA: req.CommitSHA, DeploymentID: req.DeploymentID, Status: "verified", Terminal: true}
			out.PublicProof = &api.PromotionServingVerification{Status: api.PromotionServingVerified,
				ExpectedDeploymentID: req.DeploymentID, ObservedDeploymentID: req.DeploymentID, HTTPStatus: 201}
		}
		writeJSONTest(w, out)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	var stdout, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &stdout, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	base := []string{"--json", "preview", "first", "--resume", operation, "--track-production"}
	if run(append(slices.Clone(base), "--yes")) != 1 || len(requests) != 0 {
		t.Fatal("accepted tracking approval without the reviewed token")
	}
	deployment := "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	for _, args := range [][]string{
		base,
		append(slices.Clone(base), "--tracking-review", review, "--yes"),
		append(slices.Clone(base), "--follow-commit", sha, "--follow-deployment", deployment),
	} {
		if code := run(args); code != 0 {
			t.Fatalf("tracking returned %d: %s", code, stderr.String())
		}
	}
	want := []api.FirstGitTrackingRequest{
		{OperationID: operation}, {OperationID: operation, ReviewToken: review},
		{OperationID: operation, CommitSHA: sha, DeploymentID: deployment},
	}
	if !reflect.DeepEqual(requests, want) {
		t.Fatalf("tracking requests = %+v, want %+v", requests, want)
	}
}

func TestGitStartAndResume(t *testing.T) {
	const repo = "https://github.com/acme/api"
	for _, test := range []struct {
		name, stdin     string
		args            []string
		want            int
		paths, contains string
	}{
		{"approve", "yes\n", []string{"start", repo, "--source-root", "api"}, 0, "/plan /apply /status /verify", "HTTP 200 from deployment release"},
		{"decline", "\n", []string{"start", repo}, 0, "/plan", "gregale resume " + repo},
		{"review", "", []string{"--json", "start", repo}, 0, "/plan", "review_required"},
		{"recover", "", []string{"resume", repo}, 0, "list /status /verify", "HTTP 200 from deployment release"},
		{"changed acceptance", "yes\n", []string{"start", repo}, 1, "/plan /apply /status", ""},
		{"proof mismatch", "", []string{"resume", repo}, 1, "list /status /verify", ""},
		// Without a URL, resume lists all unfinished work (ADR-20261219224215).
		{"unfinished list", "", []string{"--json", "resume"}, 0, "unfinished", "other-operation"},
		{"select", "2\n", []string{"resume"}, 0, "unfinished /status /verify", "HTTP 200 from deployment release"},
		{"missing", "", []string{"resume", repo + "/pull/42"}, 1, "list", ""},
		{"mixed", "", []string{"start", repo, "--yes"}, 1, "", ""},
		{"invalid", "", []string{"start", "https://other.invalid/a/b"}, 1, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			stdout, stderr := startTestEnvironment(t)
			t.Setenv("FAAS_TOKEN", "test-token")
			pipeStdin(t, test.stdin)
			var paths []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/unfinished" {
					paths = append(paths, "unfinished")
					now := time.Now().UTC()
					writeJSONTest(w, api.UnfinishedWork{Items: []api.UnfinishedItem{
						{Kind: api.UnfinishedKindFirstGitPreview, OperationID: "other-operation", Status: "pending", UpdatedAt: now, Summary: "First Git deploy of " + repo + "2", Next: api.UnfinishedNext{Action: api.UnfinishedActionVerify}},
						{Kind: api.UnfinishedKindFirstGitPreview, OperationID: "review", DeploymentID: "release", Status: "pending", UpdatedAt: now.Add(-time.Minute), Summary: "First Git deploy of " + repo, Next: api.UnfinishedNext{Action: api.UnfinishedActionVerify}},
					}})
					return
				}
				stage := strings.TrimPrefix(r.URL.Path, "/v1/first-git-previews")
				if stage == "" {
					stage = "list"
				}
				paths = append(paths, stage)
				out := api.FirstGitPreview{OperationID: "review", RepositoryURL: repo, CommitSHA: strings.Repeat("a", 40), PreviewApp: "private-api", Visibility: api.AppVisibilityInternal, CheckPath: "/ready", DeploymentID: "release", Status: "ready_for_verification"}
				switch stage {
				case "list":
					alt := out
					alt.OperationID, alt.RepositoryURL = "other-operation", repo+"2"
					writeJSONTest(w, api.FirstGitPreviewList{Items: []api.FirstGitPreview{alt, out}})
					return
				case "/plan":
					var plan api.FirstGitPreviewPlanRequest
					if json.NewDecoder(r.Body).Decode(&plan) != nil || plan.RepositoryURL != repo || test.name == "approve" && plan.SourceRoot != "api" {
						t.Error("unexpected review request")
					}
					out.Status, out.DeploymentID = "review_required", ""
				default:
					var op api.FirstGitPreviewOperation
					if json.NewDecoder(r.Body).Decode(&op) != nil || op != (api.FirstGitPreviewOperation{OperationID: "review"}) {
						t.Error("did not reuse original preview")
					}
					if stage == "/apply" && test.name == "changed acceptance" {
						writeJSONTest(w, map[string]string{"id": "another-release"})
						return
					}
					if stage == "/verify" {
						out.Verified, out.Status = true, "verified"
						out.Verification = &api.DeploymentResponseCheckResult{DeploymentID: "release", HTTPStatus: 200}
						if test.name == "proof mismatch" {
							out.Verification.DeploymentID = "another-release"
						}
					}
				}
				writeJSONTest(w, out)
			}))
			defer srv.Close()
			t.Setenv("FAAS_API", srv.URL)
			if code := run(test.args); code != test.want || strings.Join(paths, " ") != test.paths || !strings.Contains(stdout.String(), test.contains) {
				t.Fatalf("%d paths=%v stdout=%s stderr=%s", code, paths, stdout, stderr())
			}
		})
	}
}
