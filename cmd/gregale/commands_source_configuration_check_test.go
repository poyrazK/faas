package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnvCheckCommittedConfiguration(t *testing.T) {
	sha := strings.Repeat("a", 40)
	const appID = "11111111-1111-4111-8111-111111111111"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/shop-api/source-review" {
			http.NotFound(w, r)
			return
		}
		var request api.SourceReviewRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil || r.Method != http.MethodPost ||
			request != (api.SourceReviewRequest{Repo: "octo/shop", Ref: sha, CheckConfiguration: true}) {
			t.Errorf("source review request = %+v, %v", request, err)
		}
		_ = json.NewEncoder(w).Encode(api.SourceReviewResponse{AppID: appID, Repo: "octo/shop", CommitSHA: sha,
			ConfigurationPreflight: &api.SourceConfigurationPreflight{AppID: appID, App: "shop-api", Scope: api.DefaultEnvScope, CommitSHA: sha,
				Status: api.SourceConfigurationBlocked, Checks: []api.SourceConfigurationCheck{
					{Kind: "sealed_secret", Key: "API_TOKEN", Status: "missing", NextAction: "Set it in production."},
				}}})
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	args := []string{"env", "check", "--app", "shop-api", "--repo", "octo/shop", "--commit", sha}
	code, stdout, stderr := runCLI(t, append([]string{"--json"}, args...)...)
	var report api.SourceConfigurationPreflight
	if code != 2 || json.Unmarshal([]byte(stdout), &report) != nil ||
		!report.Matches("shop-api", appID, sha) || report.Checks[0].Key != "API_TOKEN" {
		t.Fatalf("env check = %d %s %s", code, stdout, stderr)
	}
	if code, _, _ := runCLI(t, append(args, "--required", "OTHER_KEY")...); code == 0 {
		t.Fatal("committed review accepted local requirement overrides")
	}
}
