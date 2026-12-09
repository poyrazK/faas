package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func serveRecoveryVault(t *testing.T, handler http.Handler) string {
	t.Helper()
	t.Setenv("GREGALE_S3_PRIMARY_ACCESS_KEY_ID", "")
	t.Setenv("GREGALE_S3_PRIMARY_SECRET_ACCESS_KEY", "")
	t.Setenv("GREGALE_S3_VAULT_ACCESS_KEY_ID", "fixture-vault-reader")
	t.Setenv("GREGALE_S3_VAULT_SECRET_ACCESS_KEY", "fixture-vault-secret")
	t.Setenv("GREGALE_S3_VAULT_SESSION_TOKEN", "")
	vault := httptest.NewTLSServer(handler)
	originalTransport := http.DefaultTransport
	http.DefaultTransport = vault.Client().Transport
	t.Cleanup(func() {
		http.DefaultTransport = originalTransport
		vault.Close()
	})
	return vault.URL
}

func TestVerifySnapshotCLI(t *testing.T) {
	const id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const firstKey, lastKey = "first", "folder/final.txt"
	const firstBody, lastBody = "first object", "intact"
	start := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	manifest, err := json.Marshal(snapshotManifest{
		Version: 1, ID: id, StartedAt: start, FinishedAt: start,
		Objects: []snapshotEntry{
			{Key: firstKey, Bytes: int64(len(firstBody)), SHA256: digest([]byte(firstBody))},
			{Key: lastKey, Bytes: int64(len(lastBody)), SHA256: digest([]byte(lastBody))},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, finalBody, issueReason string
		missing, limitManifest       bool
		invalidOutsideSelection      bool
	}{
		{name: "valid", finalBody: lastBody},
		{name: "missing final object", missing: true, issueReason: "missing"},
		{name: "corrupt final object with the expected size", finalBody: "broken", issueReason: "sha256_mismatch"},
		{name: "wrong size", finalBody: "short", issueReason: "size_mismatch"},
		{name: "manifest exceeds object limit", limitManifest: true, issueReason: "manifest_error"},
		{name: "invalid manifest entry outside selected keys", invalidOutsideSelection: true, issueReason: "manifest_error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			manifestBody := manifest
			if tc.invalidOutsideSelection {
				manifestBody = bytes.Replace(manifest, []byte(digest([]byte(firstBody))), []byte("invalid checksum"), 1)
			}
			vaultURL := serveRecoveryVault(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodGet || !strings.Contains(r.Header.Get("Authorization"), "Credential=fixture-vault-reader/") {
					t.Errorf("expected vault GET signed by the read credential, got %s %q", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusForbidden)
					return
				}
				switch r.URL.Path {
				case "/vault/" + manifestKey(id):
					_, _ = w.Write(manifestBody)
				case "/vault/" + snapshotObjectKey(id, firstKey):
					_, _ = io.WriteString(w, firstBody)
				case "/vault/" + snapshotObjectKey(id, lastKey):
					if tc.missing {
						w.Header().Set("Content-Type", "application/xml")
						w.WriteHeader(http.StatusNotFound)
						_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
						return
					}
					_, _ = io.WriteString(w, tc.finalBody)
				default:
					t.Errorf("unexpected vault request %q", r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))

			args := []string{
				"verify-snapshot", "--snapshot", id,
				"--vault-endpoint", vaultURL, "--vault-region", "us-east-1", "--vault-bucket", "vault",
			}
			if tc.limitManifest {
				args = append(args, "--max-objects", "1")
			}
			if tc.invalidOutsideSelection {
				args = append(args, "--key", lastKey)
			}
			var output bytes.Buffer
			err := run(t.Context(), args, &output)
			if (err == nil) != (tc.issueReason == "") {
				t.Fatalf("unexpected verification result %v, report %s", err, output.Bytes())
			}
			var report snapshotVerificationReport
			if err := json.Unmarshal(output.Bytes(), &report); err != nil {
				t.Fatalf("decode verification report: %v", err)
			}
			if report.SnapshotID != id || report.MetadataInManifest || report.StartedAt.IsZero() ||
				report.CompletedAt.Before(report.StartedAt) ||
				!bytes.Contains(output.Bytes(), []byte(`"metadata_in_manifest":false`)) {
				t.Fatalf("invalid report snapshot, coverage, or timestamps: %s", output.Bytes())
			}
			wantObjects, wantRequests := 2, int32(3)
			wantBytes := len(firstBody) + len(lastBody)
			wantExpectedObjects, wantExpectedBytes := wantObjects, wantBytes
			var wantIssues []snapshotVerificationIssue
			if tc.issueReason != "" {
				wantObjects, wantBytes = 1, len(firstBody)
				wantIssues = []snapshotVerificationIssue{{Key: lastKey, Reason: tc.issueReason}}
			}
			if tc.limitManifest || tc.invalidOutsideSelection {
				wantObjects, wantBytes, wantExpectedObjects, wantExpectedBytes, wantRequests = 0, 0, 0, 0, 1
				wantIssues[0].Key = ""
			}
			if report.Objects != wantObjects || report.Bytes != int64(wantBytes) ||
				report.ExpectedObjects != wantExpectedObjects || report.ExpectedBytes != int64(wantExpectedBytes) ||
				report.Verified != (tc.issueReason == "") || !slices.Equal(report.Issues, wantIssues) ||
				requests.Load() != wantRequests {
				t.Fatalf("unexpected report %+v after %d vault requests", report, requests.Load())
			}
		})
	}
}
