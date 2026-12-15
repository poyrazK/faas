package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/objectreadprobe"
	"github.com/onebox-faas/faas/pkg/objectreadprobe/handoff"
)

func TestVerifyRestoreExtraKeysCLI(t *testing.T) {
	const id, data = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data"
	const prefix, destinationPrefix = "reports/", "restore/run/"
	const original, mapped = prefix + "good file+.csv", destinationPrefix + "good file+.csv"
	const outside = "restore/run-old/archive.csv"
	const extraA, extraZ = destinationPrefix + "a old+.csv", destinationPrefix + "z.csv"
	manifestBody := recoveryFixtureManifest(t, id, data, original, original+".bak")

	for _, tc := range []struct {
		name                       string
		prefix, mappedPrefix       string
		targetKey, listingPrefix   string
		strict, fromPlan, badToken bool
		wantRepair                 bool
		keys                       []string
		wantIssues                 []snapshotVerificationIssue
		wantPages                  int32
	}{
		{
			name: "default verifies selected objects only", targetKey: original,
			keys: []string{original, outside},
		},
		{
			name: "saved plan matches destination", strict: true, fromPlan: true,
			prefix: prefix, mappedPrefix: destinationPrefix, targetKey: mapped, listingPrefix: destinationPrefix,
			keys: []string{mapped, outside}, wantPages: 1,
		},
		{
			name: "mapped extras across pages", strict: true,
			prefix: prefix, mappedPrefix: destinationPrefix, targetKey: mapped, listingPrefix: destinationPrefix,
			keys: []string{extraZ, mapped, extraA, outside}, wantPages: 2,
			wantIssues: []snapshotVerificationIssue{{Key: extraA, Reason: "unexpected_key"}, {Key: extraZ, Reason: "unexpected_key"}},
		},
		{
			name: "original prefix with missing and extra keys", strict: true,
			prefix: prefix, targetKey: original, listingPrefix: prefix,
			keys: []string{prefix + "old.csv", outside}, wantPages: 1, wantRepair: true,
			wantIssues: []snapshotVerificationIssue{{Key: original, Reason: "missing"}, {Key: prefix + "old.csv", Reason: "unexpected_key"}},
		},
		{
			name: "whole bucket without prefixes", strict: true, targetKey: original,
			keys: []string{original, outside}, wantPages: 2,
			wantIssues: []snapshotVerificationIssue{{Key: outside, Reason: "unexpected_key"}},
		},
		{
			name: "incomplete listing cannot pass", strict: true, badToken: true, targetKey: original,
			keys: []string{outside, original + ".bak"}, wantPages: 2,
			wantIssues: []snapshotVerificationIssue{
				{Key: original, Reason: "missing"}, {Key: outside, Reason: "unexpected_key"}, {Reason: "listing_error"},
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lists, reads atomic.Int32
			primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/vault/"+manifestKey(id):
					_, _ = w.Write(manifestBody)
				case r.Method == http.MethodGet && r.URL.Path == "/target/"+tc.targetKey:
					reads.Add(1)
					if slices.Contains(tc.keys, tc.targetKey) {
						_, _ = io.WriteString(w, data)
					} else {
						writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
					}
				case r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/target" && tc.strict:
					call := lists.Add(1)
					query := r.URL.Query()
					const token = "page+2/="
					wantToken := ""
					if call == 2 {
						wantToken = token
					}
					if call > 2 || query.Get("prefix") != tc.listingPrefix || query.Get("list-type") != "2" ||
						query.Get("encoding-type") != "url" || query.Get("continuation-token") != wantToken || query.Has("delimiter") {
						t.Errorf("invalid destination listing request: %s", r.URL)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					var visible []string
					for _, key := range tc.keys {
						if strings.HasPrefix(key, query.Get("prefix")) {
							visible = append(visible, key)
						}
					}
					truncated := len(visible) > 1 && call == 1 || tc.badToken
					if len(visible) > 1 {
						if call == 1 {
							visible = visible[:1]
						} else {
							visible = visible[1:]
						}
					}
					_, _ = fmt.Fprintf(w, "<ListBucketResult><IsTruncated>%t</IsTruncated><EncodingType>url</EncodingType>", truncated)
					if truncated {
						_, _ = fmt.Fprintf(w, "<NextContinuationToken>%s</NextContinuationToken>", token)
					}
					for _, key := range visible {
						_, _ = fmt.Fprintf(w, "<Contents><Key>%s</Key></Contents>", url.QueryEscape(key))
					}
					_, _ = io.WriteString(w, "</ListBucketResult>")
				default:
					t.Errorf("unexpected audit request: %s %s", r.Method, r.URL)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			args := []string{"verify-restore", "--primary-endpoint", primary, "--primary-bucket", "target",
				"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault", "--max-objects", "1"}
			dir := t.TempDir()
			repairPath, receiptPath := filepath.Join(dir, "repair.json"), filepath.Join(dir, "restore-verified.json")
			args = append(args, "--save-receipt", receiptPath, "--probe-key", original)
			if tc.strict {
				args = append(args, "--check-extra-keys", "--save-repair-plan", repairPath)
			}
			var planPath string
			if tc.fromPlan {
				manifest, err := decodeSnapshotManifest(recoveryFixtureManifest(t, id, data, original), nil)
				if err != nil {
					t.Fatal(err)
				}
				manifest.manifestSHA256 = digest(manifestBody)
				planPath = filepath.Join(t.TempDir(), "restore.json")
				scope := snapshotBucketScope(bucket{primary, "us-east-1", "target"}, bucket{vault, "us-east-1", "vault"})
				selection := restoreSelection{prefix: tc.prefix, destinationPrefix: tc.mappedPrefix}
				if err := saveRestorePlan(planPath, scope, manifest, selection); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--from-plan", planPath)
			} else {
				args = append(args, "--snapshot", id, "--key", original, "--prefix", tc.prefix, "--destination-prefix", tc.mappedPrefix)
			}

			var out bytes.Buffer
			err := run(t.Context(), args, &out)
			wantVerified := len(tc.wantIssues) == 0
			var report snapshotVerificationReport
			if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil || report.Verified != wantVerified ||
				(err == nil) != wantVerified || !slices.Equal(report.Issues, tc.wantIssues) || report.ExpectedObjects != 1 ||
				reads.Load() != 1 || lists.Load() != tc.wantPages {
				t.Fatalf("unexpected audit report %s, error=%v, decode=%v, reads=%d, pages=%d",
					out.Bytes(), err, decodeErr, reads.Load(), lists.Load())
			}
			if tc.wantRepair {
				repair, err := readRestorePlan(repairPath)
				if err != nil {
					t.Fatal(err)
				}
				if report.RepairPlan != repairPath || !slices.Equal(repair.Keys, []string{original}) {
					t.Fatalf("unexpected repair plan: %+v, reported path=%q", repair, report.RepairPlan)
				}
			} else if _, err := os.Stat(repairPath); report.RepairPlan != "" || !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("unexpected repair plan after verification: reported path=%q, stat=%v", report.RepairPlan, err)
			}

			if !wantVerified {
				if _, err := os.Stat(receiptPath); report.Receipt != "" || !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("failed verification published a receipt: reported path=%q, stat=%v", report.Receipt, err)
				}
				return
			}
			rawReceipt, err := os.ReadFile(receiptPath)
			if err != nil {
				t.Fatal(err)
			}
			var receipt restoreVerificationReceipt
			wantSelection := fmt.Sprintf(`{"prefix":%q,"destination_prefix":%q,"keys":[%q]}`, tc.prefix, tc.mappedPrefix, original)
			if err := json.Unmarshal(rawReceipt, &receipt); err != nil || report.Receipt != receiptPath ||
				receipt.Version != restoreVerificationReceiptVersion || receipt.SnapshotID != id ||
				receipt.VaultScopeSHA256 != snapshotBucketScope(bucket{vault, "us-east-1", "vault"}) ||
				receipt.DestinationScopeSHA256 != snapshotBucketScope(bucket{primary, "us-east-1", "target"}) ||
				receipt.ManifestSHA256 != digest(manifestBody) || receipt.SelectionSHA256 != digest([]byte(wantSelection)) ||
				receipt.Prefix != tc.prefix || receipt.DestinationPrefix != tc.mappedPrefix || !receipt.VerifiedAt.Equal(report.CompletedAt) ||
				receipt.ExtraKeysChecked != tc.strict || receipt.MetadataInManifest || receipt.Objects != 1 || receipt.Bytes != int64(len(data)) {
				t.Fatalf("unexpected restore verification receipt %s: %v", rawReceipt, err)
			}
			if info, err := os.Stat(receiptPath); err != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("receipt must be private: %v, %v", info, err)
			}
			if _, err := readSnapshotReceipt(receiptPath); err == nil {
				t.Fatal("restore verification receipt accepted as a snapshot selector")
			}
			wantProbe := restoreReceiptProbe{OriginalKey: original, DestinationKey: tc.targetKey, SHA256: digest([]byte(data)), Bytes: int64(len(data))}
			if receipt.Probe == nil || *receipt.Probe != wantProbe {
				t.Fatalf("unexpected receipt probe: %+v", receipt.Probe)
			}
			if tc.fromPlan {
				path := filepath.Join(dir, "probe.json")
				var checked bytes.Buffer
				err := run(t.Context(), []string{"check-restore-receipt", "--from-plan", planPath, "--receipt", receiptPath,
					"--max-age", "24h", "--require-extra-keys", "--save-probe", path,
					"--primary-endpoint", primary, "--primary-bucket", "target",
					"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}, &checked)
				if err != nil {
					t.Fatalf("export probe: %v, report=%s", err, &checked)
				}
				file, err := handoff.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				spec, err := file.Spec("ASSETS", time.Now())
				wantSpec := objectreadprobe.Spec{Prefix: "ASSETS", Endpoint: primary, Region: "us-east-1", Bucket: "target", Key: mapped, SHA256: wantProbe.SHA256}
				if err != nil || spec != wantSpec || file.SnapshotID != id || file.ManifestSHA256 != receipt.ManifestSHA256 ||
					!file.ExpiresAt.Equal(receipt.VerifiedAt.Add(24*time.Hour)) || reads.Load() != 1 || lists.Load() != tc.wantPages {
					t.Fatalf("unexpected offline probe: %+v, spec=%+v, error=%v", file, spec, err)
				}
			}
			if !tc.strict {
				out.Reset()
				err := run(t.Context(), args, &out)
				report = snapshotVerificationReport{}
				if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil || err == nil ||
					!strings.Contains(err.Error(), "receipt path already exists") || !report.Verified || report.Receipt != "" {
					t.Fatalf("receipt collision did not preserve verification outcome: %s, error=%v, decode=%v",
						out.Bytes(), err, decodeErr)
				}
				if actual, err := os.ReadFile(receiptPath); err != nil || !bytes.Equal(actual, rawReceipt) {
					t.Fatalf("verification replaced an existing receipt: %s, %v", actual, err)
				}
			}
		})
	}
}

func TestVerifyRestoreProbeMustBeSelectedAndBounded(t *testing.T) {
	const id, key = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "reports/probe.txt"
	for _, tc := range []struct {
		name, probeKey, data, message string
	}{
		{"outside selection", "reports/other.txt", "data", "outside the selected snapshot objects"},
		{"oversized", key, strings.Repeat("x", int(objectreadprobe.MaxBytes)+1), "exceeds the 64 KiB live read limit"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			manifest := recoveryFixtureManifest(t, id, tc.data, key)
			primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/vault/"+manifestKey(id) {
					t.Errorf("invalid probe reached the object endpoint: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				_, _ = w.Write(manifest)
			}))
			path := filepath.Join(t.TempDir(), "receipt.json")
			args := []string{"verify-restore", "--snapshot", id, "--key", key, "--probe-key", tc.probeKey,
				"--primary-endpoint", primary, "--primary-bucket", "target",
				"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
			var out bytes.Buffer
			if err := run(t.Context(), args, &out); err == nil || !strings.Contains(err.Error(), "--probe-key requires --save-receipt") {
				t.Fatalf("probe without receipt path returned %v", err)
			}
			if err := run(t.Context(), append(args, "--save-receipt", path), &out); err == nil || !strings.Contains(err.Error(), tc.message) {
				t.Fatalf("unexpected verification result %s, error=%v", &out, err)
			}
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid probe published a receipt: %v", err)
			}
		})
	}
}
