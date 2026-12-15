package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestPostgresRecoveryCIBind(t *testing.T) {
	const token = "gmcp_at_original_fixture"
	const bindingID = "00000000-0000-0000-0000-000000000011"
	t.Setenv("RECOVERY_MCP_OAUTH", token)
	t.Setenv("GREG_MCP_ACCESS_TOKEN", "")
	dir := t.TempDir()
	recordPath := filepath.Join(dir, "release-record.json")
	recordWithUnusedField := strings.TrimSuffix(recoveryRecordJSONFixture, "}") + `,"unused":"private-saved-value"}`
	if err := os.WriteFile(recordPath, []byte(recordWithUnusedField), 0600); err != nil {
		t.Fatal(err)
	}
	gh := `#!/bin/sh
test "$#" -eq 4 && test "$1" = api && test "$2" = --hostname &&
  test "$3" = github.com && test "$4" = repos/example-org/shop &&
  test -z "${RECOVERY_MCP_OAUTH:-}" && test "$GH_PROMPT_DISABLED" = 1 || exit 1
printf '%s\n' '{"id":987654321987654321,"full_name":"example-org/Shop","owner":{"id":123456789123456789}}'
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(gh), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("GH_PROMPT_DISABLED", "0")

	wantExpiry := time.Now().Add(time.Minute).UTC().Truncate(time.Second)
	var calls atomic.Int32
	wantRecord := postgresRecoveryReleaseRecord{}
	if err := json.Unmarshal([]byte(recoveryRecordJSONFixture), &wantRecord); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != postgresRecoveryCIBindingPath ||
			r.Header.Get("Authorization") != "Bearer "+token || r.Header.Get("Content-Type") != "application/json" {
			t.Errorf("unexpected binding request method, path or authorization")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil || strings.Contains(string(raw), "private-saved-value") || strings.Contains(string(raw), token) {
			t.Error("request body could not be read without unrelated fields")
		}
		var input postgresRecoveryCIBindingRequest
		if err := json.Unmarshal(raw, &input); err != nil {
			t.Errorf("invalid binding request: %v", err)
			return
		}
		github := input.GitHub
		wantRepo := "example-org/shop"
		if github.RepositoryID == "987654321987654321" {
			wantRepo = "example-org/Shop"
			if github.RepositoryOwnerID != "123456789123456789" {
				t.Error("GitHub lookup did not preserve the exact repository owner ID")
			}
		}
		if input.Record != wantRecord || github.Repository != wantRepo ||
			github.WorkflowRef != wantRepo+"/.github/workflows/release.yml@refs/heads/main" ||
			github.Ref != "refs/heads/main" || github.EventName != "workflow_dispatch" ||
			github.RepositoryID == "" || github.RepositoryOwnerID == "" {
			t.Errorf("unexpected recovery binding scope: %+v", input)
		}
		w.Header().Set("Content-Type", "application/json")
		switch github.Environment {
		case "closed":
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"error":"recovery_handoff_window_closed","error_description":"private-server-value `+token+`"}`)
		case "expired-token":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"error":"invalid_token"}`)
		case "redirect":
			w.Header().Set("Location", "/unexpected-redirect")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case "bad-response":
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"binding_id":"`+bindingID+`","audience":"foreign-audience"}`)
		default:
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(postgresRecoveryCIBindingReceipt{
				BindingID: bindingID, Audience: "gregale:postgres-recovery:" + bindingID, ExpiresAt: wantExpiry,
			})
		}
	}))
	defer server.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Setenv("GREG_MCP_URL", server.URL+"/mcp")

	baseArgs := []string{"postgres", "recovery-ci", "bind", "--record", recordPath, "--project", "shop",
		"--repository", "example-org/shop", "--workflow", "release.yml", "--ref", "refs/heads/main",
		"--event", "workflow_dispatch", "--token-env", "RECOVERY_MCP_OAUTH"}
	ids := []string{"--repository-owner-id", "123456", "--repository-id", "987654"}
	run := func(t *testing.T, args ...string) (int, string, string, int32) {
		t.Helper()
		resetJSONOut(t)
		stdout, readStderr, restore := swapIO(t)
		defer restore()
		calls.Store(0)
		code := Run(append(slices.Clone(baseArgs), args...))
		return code, stdout.String(), readStderr(), calls.Load()
	}
	for _, tc := range []struct {
		name string
		args []string
		want string
	}{
		{"resolve GitHub metadata", []string{"--github-environment", "production"}, "987654321987654321"},
		{"exact IDs for automation", ids, "987654"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && tc.name == "resolve GitHub metadata" {
				t.Skip("the GitHub CLI fixture uses a POSIX executable")
			}
			code, out, stderr, posts := run(t, append(slices.Clone(tc.args), "--yes", "--json")...)
			var result postgresRecoveryCIBindingResult
			if code != 0 || stderr != "" || posts != 1 || json.Unmarshal([]byte(out), &result) != nil ||
				result.SchemaVersion != 1 || result.BindingID != bindingID ||
				result.Audience != "gregale:postgres-recovery:"+bindingID || !result.ExpiresAt.Equal(wantExpiry) ||
				result.GitHub.RepositoryID != tc.want || result.Permissions["id-token"] != "write" ||
				result.ActionInputs["project"] != "shop" || result.ActionInputs["project-id"] != wantRecord.ProjectID ||
				result.ActionInputs["oidc-binding-id"] != bindingID || result.ActionInputs["mcp-url"] != server.URL+"/mcp" ||
				result.ActionInputs["release-record"] != recoveryRecordJSONFixture || len(result.ActionInputs) != 5 ||
				strings.Contains(out, token) {
				t.Fatalf("unexpected binding result exit=%d posts=%d output=%q stderr=%q", code, posts, out, stderr)
			}
		})
	}
	t.Run("copyable fields", func(t *testing.T) {
		code, out, stderr, posts := run(t, append(slices.Clone(ids), "--yes")...)
		if code != 0 || posts != 1 || stderr != "" || strings.Contains(out, token) ||
			!strings.Contains(out, "id-token: write") || !strings.Contains(out, "oidc-binding-id: \""+bindingID+"\"") ||
			!strings.Contains(out, "release-record: |\n    "+recoveryRecordJSONFixture) {
			t.Fatalf("invalid text output exit=%d posts=%d output=%q stderr=%q", code, posts, out, stderr)
		}
	})

	for _, tc := range []struct {
		name, code string
		args       []string
		posts      int32
	}{
		{"requires explicit confirmation", "recovery_ci_confirmation_required", []string{"--json"}, 0},
		{"rejects invalid record", "invalid_release_record", []string{"--yes", "--json", "--record", filepath.Join(dir, "missing.json")}, 0},
		{"requires original OAuth", "recovery_ci_oauth_required", []string{"--yes", "--json", "--token-env", "GREG_MCP_ACCESS_TOKEN"}, 0},
		{"requires both IDs", "invalid_recovery_oidc_binding", []string{"--yes", "--json", "--repository-id", "987654"}, 0},
		{"rejects pull request events", "invalid_recovery_oidc_binding", []string{"--yes", "--json", "--event", "pull_request"}, 0},
		{"rejects URLs with credentials", "invalid_recovery_ci_mcp_url", []string{"--yes", "--json", "--mcp-url", "https://user:private-url-value@bridge.example/mcp"}, 0},
		{"preserves closed-window code", "recovery_handoff_window_closed", []string{"--yes", "--json", "--github-environment", "closed"}, 1},
		{"preserves invalid-token code", "invalid_token", []string{"--yes", "--json", "--github-environment", "expired-token"}, 1},
		{"rejects wrong response scope", "invalid_recovery_ci_binding_response", []string{"--yes", "--json", "--github-environment", "bad-response"}, 1},
		{"refuses redirects", "recovery_ci_binding_request_failed", []string{"--yes", "--json", "--github-environment", "redirect"}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			options := tc.args
			if tc.posts == 1 {
				options = append(slices.Clone(ids), options...)
			}
			code, out, stderr, posts := run(t, options...)
			var problem api.Problem
			if code == 0 || out != "" || posts != tc.posts || json.Unmarshal([]byte(stderr), &problem) != nil ||
				problem.Code != tc.code || strings.Contains(stderr, token) || strings.Contains(stderr, "private-server-value") ||
				strings.Contains(stderr, "private-url-value") {
				t.Fatalf("unexpected failure exit=%d posts=%d output=%q stderr=%q", code, posts, out, stderr)
			}
		})
	}
}

func TestPostgresRecoveryCILifecycle(t *testing.T) {
	const id = "00000000-0000-0000-0000-000000000011"
	const missing = "00000000-0000-0000-0000-000000000012"
	const token = "gmcp_at_original_fixture"
	t.Setenv("GREG_MCP_ACCESS_TOKEN", token)
	var calls, deletes atomic.Int32
	expiry := time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.Header.Get("Authorization") != "Bearer "+token ||
			(req.Method != http.MethodGet && req.Method != http.MethodDelete) {
			t.Error("unexpected binding lifecycle request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if req.URL.Path != postgresRecoveryCIBindingPath+"/"+id {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":"recovery_oidc_binding_not_found","error_description":"private-server-value `+token+`"}`)
			return
		}
		if req.Method == http.MethodDelete {
			deletes.Add(1)
		}
		result := mcpmanagement.PostgresRecoveryCIBindingStatus{
			SchemaVersion: 1, BindingID: id, Audience: "gregale:postgres-recovery:" + id, ExpiresAt: expiry,
			Status: mcpmanagement.PostgresRecoveryCIBindingActive, ReviewedCommitSHA: recoveryRecordCommit,
			OperationID: "00000000-0000-0000-0000-000000000004",
			GitHub: api.HostingOIDCTrustRules{
				Repository: "example-org/shop", RepositoryID: "123", RepositoryOwnerID: "456",
				Ref: "refs/heads/main", WorkflowRef: "example-org/shop/.github/workflows/release.yml@refs/heads/main",
				EventName: "workflow_dispatch",
			},
		}
		if deletes.Load() != 0 {
			result.Status = mcpmanagement.PostgresRecoveryCIBindingRevoked
			revokedAt := expiry.Add(-time.Minute)
			result.RevokedAt = &revokedAt
		}
		result.Code, _ = mcpmanagement.PostgresRecoveryCIBindingDecision(result.Status)
		result.NextStep = "private-server-value " + token
		_ = json.NewEncoder(w).Encode(result)
	}))
	defer server.Close()
	transport := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = transport })
	t.Setenv("GREG_MCP_URL", server.URL+"/mcp")

	run := func(args ...string) (int, string, string) {
		t.Helper()
		resetJSONOut(t)
		stdout, stderr, restore := swapIO(t)
		defer restore()
		code := Run(append([]string{"postgres", "recovery-ci"}, args...))
		return code, stdout.String(), stderr()
	}
	expectProblem := func(want string, args ...string) {
		t.Helper()
		code, out, stderr := run(args...)
		var problem api.Problem
		if code == 0 || out != "" || json.Unmarshal([]byte(stderr), &problem) != nil || problem.Code != want ||
			strings.Contains(stderr, "private-server-value") || strings.Contains(stderr, token) {
			t.Fatalf("wrong lifecycle failure: exit=%d output=%q stderr=%q", code, out, stderr)
		}
	}
	expectStatus := func(state string, args ...string) {
		t.Helper()
		code, out, stderr := run(args...)
		var status mcpmanagement.PostgresRecoveryCIBindingStatus
		wantCode, next := mcpmanagement.PostgresRecoveryCIBindingDecision(state)
		if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &status) != nil ||
			status.Status != state || status.BindingID != id || status.Code != wantCode ||
			status.NextStep != next || status.ReviewedCommitSHA != recoveryRecordCommit ||
			(state == mcpmanagement.PostgresRecoveryCIBindingRevoked) != (status.RevokedAt != nil) ||
			strings.Contains(out, "private-server-value") || strings.Contains(out, token) {
			t.Fatalf("wrong lifecycle result: exit=%d output=%q stderr=%q", code, out, stderr)
		}
	}

	expectProblem("recovery_ci_confirmation_required", "revoke", id, "--json")
	expectProblem("invalid_recovery_oidc_binding_id", "status", "../../mcp", "--json")
	if calls.Load() != 0 {
		t.Fatal("a missing confirmation or invalid binding ID reached the bridge")
	}
	expectProblem("recovery_oidc_binding_not_found", "status", missing, "--json")
	expectStatus(mcpmanagement.PostgresRecoveryCIBindingActive, "status", id, "--json")
	expectStatus(mcpmanagement.PostgresRecoveryCIBindingRevoked, "revoke", id, "--yes", "--json")
	expectStatus(mcpmanagement.PostgresRecoveryCIBindingRevoked, "status", id, "--json")
	if calls.Load() != 4 || deletes.Load() != 1 {
		t.Fatalf("wrong lifecycle requests: %d total, %d revocations", calls.Load(), deletes.Load())
	}
}
