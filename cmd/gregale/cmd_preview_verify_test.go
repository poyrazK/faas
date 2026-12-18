package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestPreviewVerificationCLIUsesExactCommitAndApplicationStatus(t *testing.T) {
	head := strings.Repeat("a", 40)
	const deployment = "22222222-2222-4222-8222-222222222222"
	link := api.PreviewDeploymentReviewURL("gregale.test", "pr-42-shop-api", deployment)
	status := http.StatusOK
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/preview/pr-42-shop-api/verify" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		var args api.PreviewVerificationRequest
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil || args.CommitSHA != head || args.Path != "/items/5" || args.DeploymentID != deployment {
			t.Errorf("verify args = %+v, %v", args, err)
		}
		calls++
		proof := api.PreviewVerificationResponse{RootSlug: "pr-42-shop-api", CommitSHA: head,
			DeploymentID: deployment, HTTPStatus: status, Verified: status == http.StatusOK, CheckedAt: time.Now()}
		if proof.Verified {
			proof.ReviewURL = link
		}
		_ = json.NewEncoder(w).Encode(proof)
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_preview_verify_fixture")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	for _, code := range []int{http.StatusOK, http.StatusNotFound} {
		status = code
		exit, out, stderr := runCLI(t, "--non-interactive", "--json", "preview", "verify", "pr-42-shop-api", "--head", head, "--path", "/items/5", "--deployment", deployment)
		var receipt struct {
			api.PreviewVerificationResponse
			Recheck api.PreviewVerificationRequest `json:"recheck"`
		}
		if json.Unmarshal([]byte(out), &receipt) != nil || receipt.CommitSHA != head || receipt.HTTPStatus != code ||
			(exit == 0) != (code == http.StatusOK) || (receipt.ReviewURL == link) != (code == http.StatusOK) ||
			receipt.Recheck.DeploymentID != deployment || receipt.Recheck.Path != "/items/5" {
			t.Fatalf("verify HTTP %d = exit %d, %s %s", code, exit, out, stderr)
		}
	}
	if exit, _, _ := runCLI(t, "--non-interactive", "--json", "preview", "verify", "pr-42-shop-api", "--head", head[:7]); exit == 0 || calls != 2 {
		t.Fatalf("abbreviated SHA reached verification: exit %d, calls %d", exit, calls)
	}
}

func TestPreviewConfigurationRetryCLIRequiresExactHead(t *testing.T) {
	head := strings.Repeat("a", 40)
	const slug = "pr-42-shop-api"
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/preview/"+slug+"/configuration/retry" || r.Method != http.MethodPost {
			http.NotFound(w, r)
			return
		}
		calls++
		var req api.PreviewConfigurationRetryRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.CommitSHA != head {
			t.Errorf("retry target = %+v, %v", req, err)
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.PreviewConfigurationRetryResponse{RootSlug: slug, CommitSHA: head, Status: "retry_requested"})
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_preview_retry_fixture")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if exit, _, stderr := runCLI(t, "--non-interactive", "--json", "preview", "retry", slug, "--head", head[:7]); exit == 0 || calls != 0 {
		t.Fatalf("abbreviated SHA reached retry: exit %d, calls %d, %s", exit, calls, stderr)
	}
	exit, out, stderr := runCLI(t, "--non-interactive", "--json", "preview", "retry", slug, "--head", head)
	var receipt api.PreviewConfigurationRetryResponse
	if json.Unmarshal([]byte(out), &receipt) != nil || receipt.CommitSHA != head || receipt.RootSlug != slug ||
		receipt.Status != "retry_requested" || exit != 0 || calls != 1 {
		t.Fatalf("retry = exit %d, %s %s, calls %d", exit, out, stderr, calls)
	}
}
