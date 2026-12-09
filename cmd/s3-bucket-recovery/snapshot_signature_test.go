package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func writeSnapshotTestKeys(t *testing.T) (ed25519.PrivateKey, string, string) {
	t.Helper()
	public, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	privateDER, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	publicDER, err := x509.MarshalPKIXPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	privatePath, publicPath := filepath.Join(dir, "private.pem"), filepath.Join(dir, "public.pem")
	for _, file := range []struct {
		path, blockType string
		der             []byte
	}{{privatePath, "PRIVATE KEY", privateDER}, {publicPath, "PUBLIC KEY", publicDER}} {
		body := pem.EncodeToMemory(&pem.Block{Type: file.blockType, Bytes: file.der})
		if err := os.WriteFile(file.path, body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	return private, privatePath, publicPath
}

func TestSnapshotSignatureCLI(t *testing.T) {
	const id = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	const data = "data"
	private, _, trustedPath := writeSnapshotTestKeys(t)
	_, _, wrongPath := writeSnapshotTestKeys(t)
	start := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	manifest := snapshotManifest{
		Version: snapshotVersionBytesOnly, ID: id, StartedAt: start, FinishedAt: start,
		Objects: []snapshotEntry{{Key: "file", Bytes: int64(len(data)), SHA256: digest([]byte(data))}},
	}
	unsigned, err := encodeSnapshotManifest(manifest, nil)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := encodeSnapshotManifest(manifest, private)
	if err != nil {
		t.Fatal(err)
	}
	altered := bytes.Replace(signed, []byte(`"bytes":4`), []byte(`"bytes": 4`), 1)
	if bytes.Equal(altered, signed) {
		t.Fatal("test failed to alter the signed bytes")
	}
	missingSignature, err := json.Marshal(signedSnapshotManifest{Format: signedSnapshotFormat, Manifest: unsigned})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, key, wantError string
		body                 []byte
	}{
		{name: "trusted signature", key: trustedPath, body: signed},
		{name: "altered manifest bytes", key: trustedPath, body: altered, wantError: "signature verification failed"},
		{name: "wrong key", key: wrongPath, body: signed, wantError: "signature verification failed"},
		{name: "missing signature in envelope", key: trustedPath, body: missingSignature, wantError: "invalid signed snapshot manifest"},
		{name: "unsigned manifest with required signature", key: trustedPath, body: unsigned, wantError: "signature is required"},
		{name: "legacy unsigned manifest without key", body: unsigned},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var manifestReads, vaultReads, targetCalls, writes atomic.Int32
			primaryURL, vaultURL := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/vault/" + manifestKey(id):
					manifestReads.Add(1)
					_, _ = w.Write(tc.body)
				case "/vault/" + snapshotObjectKey(id, "file"):
					vaultReads.Add(1)
					_, _ = io.WriteString(w, data)
				case "/target/file":
					targetCalls.Add(1)
					switch r.Method {
					case http.MethodGet:
						if writes.Load() == 0 {
							w.Header().Set("Content-Type", "application/xml")
							w.WriteHeader(http.StatusNotFound)
							_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
							return
						}
						_, _ = io.WriteString(w, data)
					case http.MethodPut:
						body, err := io.ReadAll(r.Body)
						if err != nil || string(body) != data || r.Header.Get("If-None-Match") != "*" {
							t.Errorf("unexpected restore upload %q: %v", body, err)
						}
						writes.Add(1)
					default:
						t.Errorf("unexpected target request %s", r.Method)
						w.WriteHeader(http.StatusBadRequest)
					}
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			args := []string{
				"--snapshot", id, "--vault-endpoint", vaultURL, "--vault-region", "us-east-1", "--vault-bucket", "vault",
			}
			if tc.key != "" {
				args = append(args, "--trusted-public-key", tc.key)
			}
			var output bytes.Buffer
			checkResult := func(command string, err error) {
				t.Helper()
				if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
					t.Fatalf("%s: got %v, wanted %q, report %s", command, err, tc.wantError, output.Bytes())
				}
			}
			checkResult("verify-snapshot", run(t.Context(), append([]string{"verify-snapshot", "--workers", "4"}, args...), &output))
			var verification snapshotVerificationReport
			if err := json.Unmarshal(output.Bytes(), &verification); err != nil ||
				verification.Verified != (tc.wantError == "") {
				t.Fatalf("invalid signature verification report %s: %v", output.Bytes(), err)
			}
			if tc.wantError != "" && (verification.Objects != 0 ||
				!slices.Equal(verification.Issues, []snapshotVerificationIssue{{Reason: "manifest_error"}})) {
				t.Fatalf("signature rejection produced an invalid issue report: %s", output.Bytes())
			}
			output.Reset()
			restoreArgs := append([]string{"restore"}, args...)
			restoreArgs = append(restoreArgs, "--primary-endpoint", primaryURL, "--primary-bucket", "target", "--preflight")
			checkResult("restore", run(t.Context(), restoreArgs, &output))
			if manifestReads.Load() != 2 {
				t.Fatalf("expected both commands to read the manifest, got %d reads", manifestReads.Load())
			}
			if tc.wantError != "" {
				if vaultReads.Load() != 0 || targetCalls.Load() != 0 {
					t.Fatalf("signature failure reached snapshot data or destination: vault=%d target=%d", vaultReads.Load(), targetCalls.Load())
				}
			} else if verification.Objects != 1 || writes.Load() != 1 {
				t.Fatalf("expected one verified and restored object, got %d verified and %d restored", verification.Objects, writes.Load())
			}
		})
	}
}
