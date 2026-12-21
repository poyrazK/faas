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

// A fresh probe that fails after a saved proof must read as two separate
// facts, so an agent reports neither "verified" alone nor "failed" alone.
func TestContinueFirstGitPreviewSeparatesProofFromLatestCheck(t *testing.T) {
	saved := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	checked := saved.Add(2 * time.Hour)
	dep := strings.Repeat("d", 32)
	row := api.FirstGitPreview{OperationID: "op", Status: "response_failed", CommitSHA: strings.Repeat("a", 40), CheckPath: "/ready",
		App: "api", PreviewApp: "git-preview-api", Visibility: api.AppVisibilityInternal, DeploymentID: dep,
		Proof:                 &api.PreviewVerificationResponse{DeploymentID: dep, CheckedPath: "/ready", HTTPStatus: 200, Verified: true, CheckedAt: saved},
		Verification:          &api.DeploymentResponseCheckResult{DeploymentID: dep, HTTPStatus: 500},
		VerificationCheckedAt: &checked}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/account":
			_, _ = w.Write([]byte(`{"id":"account-one","plan":"pro","status":"active"}`))
		case "/v1/capabilities":
			_ = json.NewEncoder(w).Encode(api.CapabilitiesResponse{Plan: "pro"})
		case "/v1/first-git-previews/verify":
			_ = json.NewEncoder(w).Encode(row)
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
	}))
	defer backend.Close()
	cs, ctx := connectSelectedTestServer(t, backend, Options{APIBase: backend.URL, Token: testToken, AllowWrites: true, Toolsets: []string{ToolsetCore}}, "2026-07-28")
	out := callTool(t, ctx, cs, continueFirstGitPreviewTool, continueFirstGitPreviewArgs{OperationID: "op", FreshProbe: true}, false)
	evidence := decodeField[[]string](t, out, "evidence")
	want := []string{
		"Verified at 2026-12-20T10:00:00Z: GET /ready returned HTTP 200 from deployment " + dep,
		"Last checked at 2026-12-20T12:00:00Z: GET /ready returned HTTP 500 from deployment " + dep,
	}
	if strings.Join(evidence, "\n") != strings.Join(want, "\n") {
		t.Fatalf("evidence = %q", evidence)
	}
	if decodeField[string](t, out, "status") != "response_failed" || decodeField[string](t, out, "verification_checked_at") == "" {
		t.Fatalf("receipt fields lost: %s %s", out["status"], out["verification_checked_at"])
	}
}
