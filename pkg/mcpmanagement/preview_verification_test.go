package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPreviewVerificationMCPPinsConsentedParent(t *testing.T) {
	head := strings.Repeat("a", 40)
	link := api.PreviewDeploymentReviewURL("gregale.test", "pr-42-alpha", applicationResponseDeploymentID)
	calls := 0
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/apps/alpha":
			_ = json.NewEncoder(w).Encode(api.AppResponse{Slug: "alpha", ID: applicationResponseAppID})
		case "/v1/preview/pr-42-alpha/verify":
			calls++
			var body api.PreviewVerificationRequest
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.ParentApp != "alpha" || body.CommitSHA != head || body.Path != "/ready" ||
				calls == 1 && body.DeploymentID != "" || calls == 2 && body.DeploymentID != applicationResponseDeploymentID {
				t.Errorf("preview verification target = %+v, %v", body, err)
			}
			_ = json.NewEncoder(w).Encode(api.PreviewVerificationResponse{RootSlug: "pr-42-alpha", CommitSHA: head,
				DeploymentID: applicationResponseDeploymentID, HTTPStatus: 200, Verified: true, CheckedAt: time.Now().UTC(), ReviewURL: link})
		default:
			http.NotFound(w, req)
		}
	}))
	defer backend.Close()
	session, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, AllowWrites: true,
		AllowedApps: map[string]string{"alpha": applicationResponseAppID}, Environments: &EnvironmentConsent{DefaultWrite: true}}, "2026-07-28")
	args := previewVerificationArgs{App: "beta", Preview: "pr-42-alpha", Head: head, Path: "/ready"}
	callTool(t, ctx, session, "gregale_verify_preview", args, true)
	if calls != 0 {
		t.Fatal("unconsented app reached the verification endpoint")
	}
	args.App = "alpha"
	proof := callTool(t, ctx, session, "gregale_verify_preview", args, false)
	if calls != 1 || string(proof["deployment_id"]) != `"`+applicationResponseDeploymentID+`"` || string(proof["verified"]) != "true" {
		t.Fatalf("preview proof = %v, calls = %d", proof, calls)
	}
	var recheck previewVerificationArgs
	if json.Unmarshal(proof["recheck"], &recheck) != nil || recheck.App != "alpha" || recheck.Preview != args.Preview ||
		recheck.Head != head || recheck.DeploymentID != applicationResponseDeploymentID || recheck.Path != args.Path ||
		string(proof["review_url"]) != `"`+link+`"` {
		t.Fatalf("preview handoff = %v (%+v)", proof, recheck)
	}
	callTool(t, ctx, session, "gregale_verify_preview", recheck, false)
	if calls != 2 {
		t.Fatalf("pinned recheck calls = %d", calls)
	}
}

func TestPreviewConfigurationRetryMCPPinsConsentedParent(t *testing.T) {
	head := strings.Repeat("a", 40)
	const slug = "pr-42-alpha"
	calls := 0
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		switch req.URL.Path {
		case "/v1/apps/alpha":
			_ = json.NewEncoder(w).Encode(api.AppResponse{Slug: "alpha", ID: applicationResponseAppID})
		case "/v1/preview/" + slug + "/configuration/retry":
			calls++
			var body api.PreviewConfigurationRetryRequest
			if err := json.NewDecoder(req.Body).Decode(&body); err != nil || body.ParentApp != "alpha" || body.CommitSHA != head || req.Method != http.MethodPost {
				t.Errorf("retry target = %+v, %v", body, err)
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.PreviewConfigurationRetryResponse{RootSlug: slug, CommitSHA: head, Status: "retry_requested"})
		default:
			http.NotFound(w, req)
		}
	}))
	defer backend.Close()
	session, ctx := connectConfiguredTestServer(t, backend, Options{APIBase: backend.URL, AllowWrites: true,
		AllowedApps: map[string]string{"alpha": applicationResponseAppID}, Environments: &EnvironmentConsent{DefaultWrite: true}}, "2026-07-28")
	args := previewConfigurationRetryArgs{App: "beta", Preview: slug, Head: head}
	callTool(t, ctx, session, "gregale_retry_preview_configuration", args, true)
	if calls != 0 {
		t.Fatal("unconsented app reached the retry endpoint")
	}
	args.App = "alpha"
	receipt := callTool(t, ctx, session, "gregale_retry_preview_configuration", args, false)
	if calls != 1 || string(receipt["commit_sha"]) != `"`+head+`"` || string(receipt["status"]) != `"retry_requested"` {
		t.Fatalf("retry response = %v, calls = %d", receipt, calls)
	}
}
