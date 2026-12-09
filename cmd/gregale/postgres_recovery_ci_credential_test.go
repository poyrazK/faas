package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func testRecoveryCICredentialFile(record postgresRecoveryReleaseRecord, endpoint string, expiry time.Time) postgresRecoveryCICredentialFile {
	return postgresRecoveryCICredentialFile{
		SchemaVersion: 1, Endpoint: endpoint, Record: record,
		postgresRecoveryCICredentialReceipt: postgresRecoveryCICredentialReceipt{
			AccessToken: recoveryCILiveTestToken, TokenType: "Bearer", ExpiresAt: expiry,
		},
	}
}

func TestPostgresRecoveryCIIssueCredentialCommand(t *testing.T) {
	const original = "gmcp_at_original_credential_fixture"
	record, _, _ := recoveryCIReportFixture(t)
	dir := t.TempDir()
	recordPath := filepath.Join(dir, "release-record.json")
	if err := os.WriteFile(recordPath, []byte(recoveryRecordJSONFixture), 0600); err != nil {
		t.Fatal(err)
	}
	expiry := time.Now().UTC().Add(3 * time.Minute)
	receipt, args := recoveryCILiveFixture(record, time.Now())
	var issued, reads atomic.Int32
	var reject atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+postgresRecoveryCICredentialPath, func(w http.ResponseWriter, r *http.Request) {
		issued.Add(1)
		var sent postgresRecoveryReleaseRecord
		if r.Header.Get("Authorization") != "Bearer "+original || r.Header.Get("Content-Type") != "application/json" ||
			json.NewDecoder(r.Body).Decode(&sent) != nil || sent != record {
			t.Error("unexpected credential issue request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if reject.Load() {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_plan", "error_description": original + recoveryCILiveTestToken})
			return
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(postgresRecoveryCICredentialReceipt{
			AccessToken: recoveryCILiveTestToken, TokenType: "Bearer", ExpiresAt: expiry,
		})
	})
	mux.Handle("/mcp", recoveryCILiveTestHandler(t, args, func() map[string]any {
		reads.Add(1)
		return map[string]any{"content": []any{}, "structuredContent": receipt}
	}))
	bridge := httptest.NewTLSServer(mux)
	useRecoveryCITestBridge(t, bridge)
	t.Setenv("GREG_MCP_ACCESS_TOKEN", original)

	run := func(args ...string) (int, string, string) {
		t.Helper()
		resetJSONOut(t)
		stdout, stderr, restore := swapIO(t)
		defer restore()
		base := []string{"postgres", "recovery-ci"}
		exit := Run(append(append(base, args...), "--json"))
		output, warning := stdout.String(), stderr()
		if strings.Contains(output+warning, original) || strings.Contains(output+warning, recoveryCILiveTestToken) {
			t.Fatal("credential appeared in command output")
		}
		return exit, output, warning
	}
	credentialPath := filepath.Join(dir, "credential.json")
	issue := []string{"issue-credential", "--record", recordPath, "--out", credentialPath}
	code, out, stderr := run(issue...)
	var result struct {
		Path      string    `json:"path"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &result) != nil ||
		result.Path != credentialPath || !result.ExpiresAt.Equal(expiry) || issued.Load() != 1 {
		t.Fatalf("issue exit=%d output=%q stderr=%q", code, out, stderr)
	}
	info, err := os.Stat(credentialPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("credential file must be private: %v %v", info, err)
	}
	originalFile, err := os.ReadFile(credentialPath)
	var saved postgresRecoveryCICredentialFile
	if err != nil || json.Unmarshal(originalFile, &saved) != nil ||
		saved != testRecoveryCICredentialFile(record, bridge.URL+"/mcp", expiry) {
		t.Fatal("credential file does not preserve the issuing endpoint and exact record")
	}
	code, out, stderr = run(issue...)
	var problem api.Problem
	currentFile, err := os.ReadFile(credentialPath)
	if code != exitCodeForStatus(http.StatusConflict) || out != "" || json.Unmarshal([]byte(stderr), &problem) != nil ||
		problem.Code != "recovery_ci_credential_output_unavailable" || issued.Load() != 1 ||
		err != nil || string(currentFile) != string(originalFile) {
		t.Fatalf("existing output exit=%d stdout=%q stderr=%q", code, out, stderr)
	}

	// The file uses its issuing endpoint and scoped token even in another profile.
	t.Setenv("GREG_MCP_URL", "https://unrelated.invalid/mcp")
	check := []string{"check", "--record", recordPath, "--project", "shop", "--credential-file", credentialPath}
	code, out, stderr = run(check...)
	var decision postgresRecoveryCICheckResult
	if code != 0 || stderr != "" || json.Unmarshal([]byte(out), &decision) != nil ||
		decision.Outcome != "retry" || decision.OperationID != record.OperationID || reads.Load() != 1 {
		t.Fatalf("check exit=%d reads=%d output=%q stderr=%q", code, reads.Load(), out, stderr)
	}
	otherRecord := record
	otherRecord.OperationID = record.DatabaseID
	otherRecordPath := filepath.Join(dir, "other-record.json")
	if err := writeNewPrivateJSONFile(otherRecordPath, otherRecord); err != nil {
		t.Fatal(err)
	}
	expired := saved
	expired.ExpiresAt = time.Now().Add(-time.Minute)
	expiredPath := filepath.Join(dir, "expired.json")
	if err := writeNewPrivateJSONFile(expiredPath, expired); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		flags []string
		code  string
	}{
		{flags: []string{"--record", otherRecordPath}, code: "recovery_scope_mismatch"},
		{flags: []string{"--credential-file", expiredPath}, code: "recovery_ci_credential_expired"},
		{flags: []string{"--mcp-url", "https://unrelated.invalid/mcp"}, code: "recovery_ci_credential_endpoint_mismatch"},
	} {
		exit, stdout, warning := run(append(append([]string{}, check...), tc.flags...)...)
		if exit != 2 || warning != "" || json.Unmarshal([]byte(stdout), &decision) != nil || decision.Code != tc.code || reads.Load() != 1 {
			t.Fatalf("credential validation exit=%d reads=%d stdout=%q stderr=%q", exit, reads.Load(), stdout, warning)
		}
	}
	reject.Store(true)
	rejectedPath := filepath.Join(dir, "rejected.json")
	code, out, stderr = run("issue-credential", "--record", recordPath, "--out", rejectedPath, "--mcp-url", bridge.URL+"/mcp")
	_, statErr := os.Stat(rejectedPath)
	if code != 1 || out != "" || json.Unmarshal([]byte(stderr), &problem) != nil || problem.Code != "invalid_plan" ||
		!os.IsNotExist(statErr) || issued.Load() != 2 {
		t.Fatalf("rejected issue exit=%d stdout=%q stderr=%q file error=%v", code, out, stderr, statErr)
	}
}
