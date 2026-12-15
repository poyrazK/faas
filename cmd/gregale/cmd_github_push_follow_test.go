package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFollowGitHubPushVerifiesCanonicalResponse(t *testing.T) {
	const deployment = "11111111-1111-4111-8111-111111111111"
	const appID = "22222222-2222-4222-8222-222222222222"
	commit := strings.Repeat("a", 40)
	var checks atomic.Int32
	var unverified atomic.Bool
	deployReliabilityCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/api/github/pushes/"+commit {
			t.Errorf("unexpected path: %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		release := api.GitHubPushRelease{App: "api", AppID: appID, Repository: "octo/api", Branch: "main", CommitSHA: commit,
			DeploymentID: deployment, DeploymentStatus: "live", Status: "live", Terminal: true, ProductionCheckAvailable: true,
			CurrentProduction: &api.GitHubPushProduction{DeploymentID: deployment, CommitSHA: commit}}
		if r.Method == http.MethodPost {
			if r.URL.Query().Get("deployment_id") != deployment || r.URL.Query().Get("branch") != "main" {
				t.Errorf("verification did not pin the release: %s", r.URL)
			}
			checks.Add(1)
			release.ProductionProof = &api.PromotionServingVerification{Status: api.PromotionServingVerified,
				ExpectedDeploymentID: deployment, ObservedDeploymentID: deployment, HTTPStatus: 200,
				URL: "https://api.gregale.app/ready", CheckedAt: time.Now().UTC()}
			if unverified.Load() {
				release.ProductionProof.Status = api.PromotionServingPending
				release.ProductionProof.ObservedDeploymentID = ""
			}
		}
		_ = json.NewEncoder(w).Encode(release)
	})
	base := []string{"--json", "release", "follow", "--app", "api", "--commit", commit, "--timeout", "5s"}
	code, stdout, stderr := capturePreviewRun(t, append(base, "--no-wait"))
	var snapshot githubPushFollowResult
	if err := json.Unmarshal([]byte(stdout), &snapshot); err != nil || code != 0 || snapshot.ProductionProof != nil || checks.Load() != 0 {
		t.Fatalf("plain follow woke production: exit %d, stdout %q, stderr %q (%v)", code, stdout, stderr, err)
	}
	code, stdout, stderr = capturePreviewRun(t, append(base, "--verify"))
	var verified githubPushFollowResult
	if err := json.Unmarshal([]byte(stdout), &verified); err != nil || code != 0 ||
		!verified.ProductionResponseVerified() || verified.WatchStatus != "complete" || checks.Load() != 1 {
		t.Fatalf("exact response not verified: exit %d, stdout %q, stderr %q (%v)", code, stdout, stderr, err)
	}

	unverified.Store(true)
	code, stdout, stderr = capturePreviewRun(t, append(base, "--verify", "--no-wait"))
	snapshot = githubPushFollowResult{}
	if err := json.Unmarshal([]byte(stdout), &snapshot); err != nil || code != 1 ||
		snapshot.WatchStatus != "snapshot" || snapshot.ProductionProof == nil ||
		snapshot.ProductionProof.Status != api.PromotionServingPending || checks.Load() != 2 {
		t.Fatalf("unverified exact check accepted: exit %d, stdout %q, stderr %q (%v)", code, stdout, stderr, err)
	}
}
