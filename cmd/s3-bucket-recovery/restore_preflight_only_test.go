package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRestorePreflightOnlyCLI(t *testing.T) {
	const id, data = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data"
	const matching, missing = "already-present", "missing"
	manifest, err := decodeSnapshotManifest(recoveryFixtureManifest(t, id, data, matching, missing), nil)
	if err != nil {
		t.Fatal(err)
	}
	signer, _, publicKey := writeSnapshotTestKeys(t)
	_, _, wrongPublicKey := writeSnapshotTestKeys(t)
	body, err := encodeSnapshotManifest(manifest, signer)
	if err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct {
		name, wantError, key  string
		fromReceipt           bool
		vaultFailure          bool
		targetBody            string
		want                  restorePreflightReport
		vaultGets, targetGets int32
	}{
		{
			name: "ready from signed receipt", key: publicKey, fromReceipt: true, targetBody: data,
			want: restorePreflightReport{Ready: true, Matching: 1, Missing: 1}, vaultGets: 2, targetGets: 2,
		},
		{
			name: "target conflict", key: publicKey, targetBody: "oops", wantError: "preflight found",
			want: restorePreflightReport{Missing: 1, Conflicts: []string{matching}}, vaultGets: 2, targetGets: 2,
		},
		{
			name: "vault read error", key: publicKey, vaultFailure: true, targetBody: data, wantError: "ServiceUnavailable",
			want: restorePreflightReport{Matching: 1}, vaultGets: 2, targetGets: 1,
		},
		{name: "wrong signing key", key: wrongPublicKey, wantError: "signature verification failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var manifestReads, vaultReads, targetReads, mutations atomic.Int32
			primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet && r.Method != http.MethodHead {
					mutations.Add(1)
					t.Errorf("preflight-only issued a write request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusForbidden)
					return
				}
				credential := "fixture-vault-reader"
				if strings.HasPrefix(r.URL.Path, "/target/") {
					credential = "fixture-primary-reader"
				}
				if !strings.Contains(r.Header.Get("Authorization"), "Credential="+credential+"/") {
					t.Errorf("unexpected read credential for %s", r.URL.Path)
					w.WriteHeader(http.StatusForbidden)
					return
				}
				switch r.URL.Path {
				case "/vault/" + manifestKey(id):
					manifestReads.Add(1)
					_, _ = w.Write(body)
				case "/vault/" + snapshotObjectKey(id, matching):
					vaultReads.Add(1)
					_, _ = io.WriteString(w, data)
				case "/vault/" + snapshotObjectKey(id, missing):
					vaultReads.Add(1)
					if tc.vaultFailure {
						writeRecoveryFixtureError(w, http.StatusServiceUnavailable, "ServiceUnavailable")
						return
					}
					_, _ = io.WriteString(w, data)
				case "/target/" + matching:
					targetReads.Add(1)
					_, _ = io.WriteString(w, tc.targetBody)
				case "/target/" + missing:
					targetReads.Add(1)
					writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
				default:
					t.Errorf("unexpected preflight-only request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			t.Setenv("GREGALE_S3_PRIMARY_ACCESS_KEY_ID", "fixture-primary-reader")
			dir := t.TempDir()
			checkpointPath := filepath.Join(dir, "restore.db")
			planPath := filepath.Join(dir, "restore.json")
			args := []string{
				"restore", "--preflight-only", "--save-plan", planPath, "--checkpoint", checkpointPath, "--trusted-public-key", tc.key,
				"--primary-endpoint", primary, "--primary-bucket", "target",
				"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault",
			}
			if tc.fromReceipt {
				path := filepath.Join(dir, "receipt.json")
				if err := writeSnapshotReceipt(path, snapshotReceipt{
					Version: snapshotReceiptVersion, SnapshotID: id, ManifestSHA256: digest(body),
					FinishedAt: manifest.FinishedAt, VaultScopeSHA256: snapshotBucketScope(bucket{vault, "us-east-1", "vault"}),
				}); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--from-receipt", path, "--workers", "2")
			} else {
				args = append(args, "--snapshot", id)
			}
			var out bytes.Buffer
			err := run(t.Context(), args, &out)
			if tc.wantError == "" && err != nil || tc.wantError != "" && (err == nil || !strings.Contains(err.Error(), tc.wantError)) {
				t.Fatalf("preflight-only returned %v, expected %q", err, tc.wantError)
			}
			var report recoveryReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.SnapshotID != id || report.Objects != 0 ||
				report.Bytes != 0 || report.Preflight == nil || report.Preflight.Ready != tc.want.Ready ||
				report.Preflight.Matching != tc.want.Matching || report.Preflight.Missing != tc.want.Missing ||
				!slices.Equal(report.Preflight.Conflicts, tc.want.Conflicts) {
				t.Fatalf("unexpected preflight-only report %s: %v", out.Bytes(), err)
			}
			if manifestReads.Load() != 1 || vaultReads.Load() != tc.vaultGets || targetReads.Load() != tc.targetGets || mutations.Load() != 0 {
				t.Fatalf("wrong requests: manifest=%d vault=%d target=%d writes=%d",
					manifestReads.Load(), vaultReads.Load(), targetReads.Load(), mutations.Load())
			}
			if _, err := os.Stat(checkpointPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("preflight-only touched the restore checkpoint: %v", err)
			}
			if tc.want.Ready {
				plan, err := readRestorePlan(planPath)
				if err != nil {
					t.Fatal(err)
				}
				if plan.SnapshotID != id || plan.ManifestSHA256 != digest(body) || !slices.Equal(plan.Keys, []string{matching, missing}) {
					t.Fatalf("unexpected plan for signed snapshot: %+v", plan)
				}
			} else if _, err := os.Stat(planPath); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("failed preflight created a plan: %v", err)
			}
		})
	}
}
