package deploymentrebuild

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestWatchUsesRecordedBuildAndExactEvidence(t *testing.T) {
	const (
		originalID = "10000000-0000-4000-8000-000000000000"
		rebuildID  = "20000000-0000-4000-8000-000000000000"
		builtID    = "30000000-0000-4000-8000-000000000000"
		buildID    = "40000000-0000-4000-8000-000000000000"
		appID      = "50000000-0000-4000-8000-000000000000"
		newerID    = "60000000-0000-4000-8000-000000000000"
	)
	sha := strings.Repeat("a", 40)
	r := api.DeploymentRebuild{ID: rebuildID, App: "fastapi", CommitSHA: sha, ProbePath: "/catalog",
		PredecessorID: originalID, BuildID: buildID, DeploymentID: builtID, Status: "accepted", BuildStatus: "running",
		DeploymentRebuildSource: api.DeploymentRebuildSource{OriginalDeploymentID: originalID, CacheMode: "bypass"}}
	stages, err := json.Marshal(state.StageState{Current: state.StageImageBuild, Rebuild: &r.DeploymentRebuildSource,
		StagedResponsePath: r.ProbePath, StagedPredecessorID: originalID})
	if err != nil {
		t.Fatal(err)
	}
	d := api.DeploymentResponse{AppID: appID, ID: builtID, BuildID: buildID, Scope: api.DefaultEnvScope,
		CommitSHA: sha, Kind: "github", Status: "building", StageState: stages}
	receiptPath := "/v1/deployments/" + originalID + "/rebuilds/" + rebuildID
	candidatePath := "/v1/deployments/" + builtID
	logs := "event: log\ndata: {\"line\":\"build step: npm ci\"}\n\n" +
		"event: log\ndata: {\"line\":\"#3 [4/5] RUN npm ci\\n#7 [5/5] COPY app /app\\n#3 ERROR: install failed\"}\n\n" +
		"event: end\ndata: {}\n\n"
	timeline := api.ReleaseTimeline{App: r.App, CommitSHA: sha, DeploymentID: builtID, Phase: "staged", Scope: api.DefaultEnvScope,
		Evidence: &api.ReleaseEvidence{AppID: appID, ApprovalState: api.ReleaseApprovalStateNotRequired,
			Staging: &api.ReleaseStagingEvidence{Path: r.ProbePath, Status: "verified", HTTPStatus: 200}}}
	reads := make(map[string]int)
	logBuildID := buildID
	client := api.NewClient("https://api.gregale.dev", "fixture").WrapTransport(func(http.RoundTripper) http.RoundTripper {
		return rebuildTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method != http.MethodGet {
				t.Fatalf("observing a rebuild sent a write: %s", req.Method)
			}
			reads[req.URL.Path]++
			var data any
			switch req.URL.Path {
			case receiptPath:
				data = r
			case candidatePath:
				data = d
			case candidatePath + "/logs":
				if req.URL.Query().Get("build_id") != buildID || req.URL.Query().Get("follow") != "0" || req.URL.Query().Get("limit") != "80" {
					t.Fatalf("logs were not pinned to a bounded build snapshot: %s", req.URL)
				}
				response := testResponse(logs, "text/event-stream")
				if logBuildID != "" {
					response.Header.Set(api.DeploymentBuildLogsIDHeader, logBuildID)
				}
				return response, nil
			case candidatePath + "/timeline":
				data = timeline
			default:
				t.Fatalf("watch used a different target: %s", req.URL.Path)
			}
			body, _ := json.Marshal(data)
			return testResponse(string(body), "application/json"), nil
		})
	})
	read := func(previous *Watch) (Watch, error) {
		return Read(t.Context(), client, appID, originalID, rebuildID, client.BaseURL(), previous)
	}
	active, err := read(nil)
	if err != nil || active.Observation.Step != "npm ci" || active.Observation.Phase != "building" || active.Observation.Terminal {
		t.Fatalf("build progress: %+v (%v)", active, err)
	}
	d.Status, r.BuildStatus = "failed", "failed"
	failed, err := read(&active)
	if err != nil || !failed.Observation.Terminal || failed.Observation.FailedStep != "[4/5] RUN npm ci" {
		t.Fatalf("wrong failing vertex: %+v (%v)", failed, err)
	}
	for _, claimed := range []string{"", newerID} {
		logBuildID = claimed
		unattributed, err := read(&active)
		if err != nil || !unattributed.Observation.Terminal || unattributed.Observation.FailedStep != "" || unattributed.Observation.Step != "" {
			t.Fatalf("watch attributed unconfirmed logs with header %q: %+v (%v)", claimed, unattributed, err)
		}
	}
	logBuildID = buildID
	nativeProof := func(deployment string) json.RawMessage {
		raw, err := apihostingreceipt.Encode(apihostingreceipt.Receipt{
			SchemaVersion: apihostingreceipt.SchemaVersion, AppID: appID, DeploymentID: builtID,
			Profile: frameworkprofile.Profile{Version: frameworkprofile.Version},
			Smoke: apihostingreceipt.SmokeResult{Status: apihostingreceipt.SmokeVerified, Path: r.ProbePath, DeploymentID: deployment,
				StatusCode: 200, Verification: apihostingreceipt.VerificationHTTPHealth, Authentication: apihostingreceipt.AuthenticationPlatformChallenge},
		})
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	d.Status, r.BuildStatus = "live", "succeeded"
	d.APIHostingReceipt = nativeProof(newerID)
	checking, err := read(&active)
	if err != nil || checking.Observation.Terminal || checking.Observation.HTTPCheck != nil || reads[candidatePath+"/timeline"] != 0 {
		t.Fatalf("an HTTP result from another deployment became proof: %+v (%v)", checking, err)
	}
	d.APIHostingReceipt = nativeProof(builtID)
	const workflow, job = ".github/workflows/ci.yml", "production tests"
	r.RequiredChecks = []string{workflow + ":" + job}
	timeline.Evidence.Staging.GitHubCheck = &api.GitHubReleaseCheckEvidence{
		Workflow: workflow, Job: job, CommitSHA: sha, Status: api.GitHubReleaseCheckPassed,
	}
	stage := state.StageState{Rebuild: &r.DeploymentRebuildSource, StagedResponsePath: r.ProbePath,
		StagedPredecessorID: originalID, StagedGitHubCheck: &state.StagedGitHubCheck{
			DeploymentScoped: true, DeploymentSelector: r.RequiredChecks[0],
		}}
	d.StageState, err = json.Marshal(stage)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := read(&active); !errors.Is(err, ErrIdentity) {
		t.Fatalf("commit evidence accepted for a deployment-scoped requirement: %v", err)
	}
	stage.StagedGitHubCheck = &state.StagedGitHubCheck{Selector: r.RequiredChecks[0]}
	d.StageState, err = json.Marshal(stage)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := read(&active)
	if err != nil || verified.Observation.Phase != "verified" || verified.Observation.HTTPCheck == nil ||
		verified.Observation.HTTPCheck.DeploymentID != builtID || verified.Observation.HTTPCheck.HTTPStatus != 200 {
		t.Fatalf("exact proof was missing: %+v (%v)", verified, err)
	}
	r.BrowserCheckSpec = "tests/production.spec.ts"
	staging := timeline.Evidence.Staging
	staging.GitHubCheck.Status = api.GitHubReleaseCheckPending
	staging.BrowserStatus = apihostingreceipt.StagedBrowserCheckExpired
	staging.BrowserRunURL = "https://github.com/octo/fastapi/actions/runs/10"
	expired, err := read(&active)
	if b := expired.Observation.Blocker; err != nil || expired.Observation.Phase != "blocked" || !expired.Observation.Terminal ||
		b == nil || b.Kind != "browser_check" || b.Status != apihostingreceipt.StagedBrowserCheckExpired ||
		!strings.Contains(expired.Observation.Message, "Rerun the GitHub Actions job") ||
		!strings.Contains(expired.Observation.Message, staging.BrowserRunURL) {
		t.Fatalf("expired browser attempt did not stop the watch with recovery guidance: %+v (%v)", expired, err)
	}
	staging.GitHubCheck.Status, staging.BrowserStatus = api.GitHubReleaseCheckPassed, api.PreviewBrowserCheckPassed
	recovered, err := read(&expired)
	if err != nil || recovered.Observation.Phase != "verified" || recovered.Observation.Blocker != nil {
		t.Fatalf("passing browser rerun did not clear the blocker: %+v (%v)", recovered, err)
	}

	for _, status := range []string{api.ReleaseApprovalStateRejected, api.ReleaseApprovalStateExpired} {
		t.Run(status+" approval", func(t *testing.T) {
			timeline.Evidence.ApprovalState = status
			defer func() { timeline.Evidence.ApprovalState = api.ReleaseApprovalStateNotRequired }()
			staging.GitHubCheck.Status = api.GitHubReleaseCheckPending
			defer func() { staging.GitHubCheck.Status = api.GitHubReleaseCheckPassed }()
			blocked, err := read(&recovered)
			view := blocked.Observation
			if err != nil || view.Phase != "blocked" || !view.Terminal ||
				view.Blocker == nil || view.Blocker.Kind != "release_approval" || view.Blocker.Status != status ||
				view.HTTPCheck == nil || view.HTTPCheck.DeploymentID != builtID || view.HTTPCheck.Status != "verified" {
				t.Fatalf("approval did not stop the watch and retain staged proof: %+v (%v)", view, err)
			}
		})
	}

	t.Run("deployment attestation", func(t *testing.T) {
		job := staging.GitHubCheck
		original := *job
		defer func() { *job = original }()
		job.DeploymentID, job.Status = builtID, api.GitHubReleaseCheckUnavailable
		job.RunURL, job.Attempt = "https://github.com/octo/fastapi/actions/runs/12/attempts/1", 1
		retryable, err := read(&recovered)
		if v := retryable.Observation; err != nil || v.Phase != "checking" || v.Terminal ||
			v.Blocker == nil || v.Blocker.Status != api.GitHubReleaseCheckUnavailable {
			t.Fatalf("a transient lookup failure stopped the watch: %+v (%v)", v, err)
		}
		job.DeploymentAttestationMissing = true
		blocked, err := read(&retryable)
		if v := blocked.Observation; err != nil || v.Phase != "blocked" || !v.Terminal ||
			v.Blocker == nil || v.Blocker.Kind != "github_job" || v.Blocker.Status != githubAttestationMissing ||
			!strings.Contains(v.Message, job.RunURL) || !strings.Contains(v.Message, "deployment-check action") {
			t.Fatalf("missing attestation did not report the exact attempt and remediation: %+v (%v)", v, err)
		}
		job.Status, job.DeploymentAttestationMissing = api.GitHubReleaseCheckPassed, false
		resumed, err := read(&blocked)
		if v := resumed.Observation; err != nil || v.Phase != "verified" || v.Blocker != nil {
			t.Fatalf("the attested rerun did not clear the blocker: %+v (%v)", v, err)
		}
	})

	t.Run("unavailable approval", func(t *testing.T) {
		timeline.Evidence.ApprovalState = ""
		defer func() { timeline.Evidence.ApprovalState = api.ReleaseApprovalStateNotRequired }()
		pending, err := read(&recovered)
		view := pending.Observation
		if err != nil || view.Phase != "checking" || view.Terminal ||
			view.Blocker == nil || view.Blocker.Kind != "release_approval" || view.Blocker.Status != "unavailable" ||
			view.HTTPCheck == nil || view.HTTPCheck.DeploymentID != builtID || view.HTTPCheck.Status != "verified" {
			t.Fatalf("unavailable approval did not preserve the exact staged result while waiting: %+v (%v)", view, err)
		}
		timeline.Evidence.ApprovalState = api.ReleaseApprovalStateApproved
		resumed, err := read(&pending)
		if view := resumed.Observation; err != nil || view.Phase != "verified" || !view.Terminal || view.Blocker != nil {
			t.Fatalf("observed approval did not complete the watch: %+v (%v)", view, err)
		}
	})

	t.Run("unavailable current check policy", func(t *testing.T) {
		savedCheck, savedRequirements := staging.GitHubCheck, r.RequiredChecks
		defer func() {
			staging.CheckPolicy, staging.GitHubCheck, r.RequiredChecks = nil, savedCheck, savedRequirements
		}()
		staging.GitHubCheck, r.RequiredChecks = nil, nil
		staging.CheckPolicy = &api.DeploymentCheckPolicyEvidence{Revision: r.PolicyRevision, Status: api.GitHubReleaseCheckUnavailable}
		pending, err := read(&recovered)
		view := pending.Observation
		if err != nil || view.Phase != "checking" || view.Terminal ||
			view.Blocker == nil || view.Blocker.Kind != "deployment_policy" || view.Blocker.Status != api.GitHubReleaseCheckUnavailable ||
			view.HTTPCheck == nil || view.HTTPCheck.DeploymentID != builtID || view.HTTPCheck.Status != "verified" {
			t.Fatalf("unavailable policy did not preserve the exact staged result while waiting: %+v (%v)", view, err)
		}
		staging.CheckPolicy = nil
		resumed, err := read(&pending)
		if view := resumed.Observation; err != nil || view.Phase != "verified" || !view.Terminal || view.Blocker != nil {
			t.Fatalf("observed empty policy did not complete the watch: %+v (%v)", view, err)
		}
	})

	t.Run("failed browser check", func(t *testing.T) {
		staging.BrowserStatus, staging.FirstFailure = api.PreviewBrowserCheckFailed, "FastAPI renders docs"
		defer func() { staging.BrowserStatus, staging.FirstFailure = api.PreviewBrowserCheckPassed, "" }()
		blocked, err := read(&recovered)
		view := blocked.Observation
		if err != nil || view.Phase != "blocked" || !view.Terminal ||
			view.Blocker == nil || view.Blocker.Kind != "browser_check" || view.Blocker.Status != api.PreviewBrowserCheckFailed ||
			!strings.Contains(view.Message, staging.FirstFailure) || !strings.Contains(view.Message, staging.BrowserRunURL) {
			t.Fatalf("failed browser check lost its diagnostics: %+v (%v)", view, err)
		}
	})

	r.DeploymentID = newerID
	if _, err := read(&active); !errors.Is(err, ErrIdentity) {
		t.Fatalf("a receipt changed target without a fence: %v", err)
	}
}

type rebuildTransport func(*http.Request) (*http.Response, error)

func (f rebuildTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func testResponse(body, contentType string) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {contentType}}, ContentLength: int64(len(body)), Body: io.NopCloser(strings.NewReader(body))}
}

func TestApplyRebuildReadsAcceptedReceiptWithoutWriting(t *testing.T) {
	const originalID = "10000000-0000-4000-8000-000000000000"
	const rebuildID = "20000000-0000-4000-8000-000000000000"
	const builtID = "30000000-0000-4000-8000-000000000000"
	const buildID = "40000000-0000-4000-8000-000000000000"
	receipt := api.DeploymentRebuild{ID: rebuildID, App: "fastapi", CommitSHA: strings.Repeat("a", 40),
		Status: "accepted", DeploymentID: builtID, BuildID: buildID,
		DeploymentRebuildSource: api.DeploymentRebuildSource{OriginalDeploymentID: originalID, CacheMode: "bypass"}}
	reads, writes := 0, 0
	client := api.NewClient("https://api.gregale.dev", "fixture").WrapTransport(func(http.RoundTripper) http.RoundTripper {
		return rebuildTransport(func(req *http.Request) (*http.Response, error) {
			if req.Method == http.MethodGet {
				reads++
			} else {
				writes++
			}
			body, err := json.Marshal(receipt)
			if err != nil {
				return nil, err
			}
			return testResponse(string(body), "application/json"), nil
		})
	})
	got, err := Apply(t.Context(), client, strings.ReplaceAll(originalID, "-", ""), strings.ReplaceAll(rebuildID, "-", ""))
	if err != nil || got.DeploymentID != builtID || got.BuildID != buildID || reads != 1 || writes != 0 {
		t.Fatalf("resume lost or reapplied the accepted rebuild: %+v, reads %d, writes %d, error %v", got, reads, writes, err)
	}
}
