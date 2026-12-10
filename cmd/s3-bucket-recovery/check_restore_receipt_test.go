package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCheckRestoreReceiptCLI(t *testing.T) {
	for _, scope := range []string{"PRIMARY", "VAULT"} {
		t.Setenv("GREGALE_S3_"+scope+"_ACCESS_KEY_ID", "")
		t.Setenv("GREGALE_S3_"+scope+"_SECRET_ACCESS_KEY", "")
	}
	const (
		id                = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
		prefix            = "reports/"
		destinationPrefix = "restored/"
	)
	primary := bucket{"https://primary.invalid", "us-east-1", "target"}
	vault := bucket{"https://vault.invalid", "ca-central-1", "vault"}
	manifest := snapshotManifest{
		ID: id, manifestSHA256: digest([]byte("test manifest")),
		Objects: []snapshotEntry{{Key: prefix + "résumé.csv"}, {Key: prefix + "<january> + sales.csv"}},
	}
	now := time.Now().UTC()
	tests := []struct {
		name, code                   string
		editPlan                     func(*restorePlan)
		editReceipt                  func(map[string]any)
		configuredTarget             string
		requireExtraKeys, skipExtras bool
		missingPlan, missingReceipt  bool
		emptySelection               bool
		saveProbe, legacyReceipt     bool
	}{
		{name: "fresh mapped selection", code: "restore_receipt_fresh", requireExtraKeys: true, saveProbe: true},
		{
			name: "empty selection", code: "restore_receipt_fresh", emptySelection: true,
		},
		{
			name: "extra-key coverage optional", code: "restore_receipt_fresh", skipExtras: true,
		},
		{
			name: "extra-key coverage required", code: "restore_receipt_extra_keys_unchecked", skipExtras: true, requireExtraKeys: true, saveProbe: true,
		},
		{
			name: "stale", code: "restore_receipt_stale", saveProbe: true,
			editReceipt: func(fields map[string]any) { fields["verified_at"] = now.Add(-25 * time.Hour) },
		},
		{
			name: "future timestamp", code: "restore_receipt_invalid",
			editReceipt: func(fields map[string]any) { fields["verified_at"] = now.Add(time.Hour) },
		},
		{
			name: "missing receipt", code: "restore_receipt_missing", missingReceipt: true,
		},
		{
			name: "missing plan", code: "restore_plan_missing", missingPlan: true,
		},
		{
			name: "missing count", code: "restore_receipt_invalid",
			editReceipt: func(fields map[string]any) { delete(fields, "bytes") },
		},
		{
			name: "null flag", code: "restore_receipt_invalid",
			editReceipt: func(fields map[string]any) { fields["extra_keys_checked"] = nil },
		},
		{
			name: "malformed digest", code: "restore_receipt_invalid",
			editReceipt: func(fields map[string]any) { fields["selection_sha256"] = "broken" },
		},
		{
			name: "wrong configured target", code: "restore_receipt_mismatch", configuredTarget: "different-target",
		},
		{
			name: "different receipt destination", code: "restore_receipt_mismatch",
			editReceipt: func(fields map[string]any) { fields["destination_scope_sha256"] = digest([]byte("other destination")) },
		},
		{
			name: "different receipt vault", code: "restore_receipt_mismatch",
			editReceipt: func(fields map[string]any) { fields["vault_scope_sha256"] = digest([]byte("other vault")) },
		},
		{
			name: "different snapshot", code: "restore_receipt_mismatch",
			editPlan: func(plan *restorePlan) { plan.SnapshotID = "ZYXWVUTSRQPONMLKJIHGFEDCBA" },
		},
		{
			name: "different manifest", code: "restore_receipt_mismatch",
			editPlan: func(plan *restorePlan) { plan.ManifestSHA256 = digest([]byte("other manifest")) },
		},
		{
			name: "different key with the same count", code: "restore_receipt_mismatch",
			editPlan: func(plan *restorePlan) { plan.Keys[0] = prefix + "different.csv" },
		},
		{
			name: "different destination prefix", code: "restore_receipt_mismatch",
			editPlan: func(plan *restorePlan) { mapped := "elsewhere/"; plan.DestinationPrefix = &mapped },
		},
		{
			name: "wrong count", code: "restore_receipt_mismatch",
			editReceipt: func(fields map[string]any) { fields["objects"] = 3 },
		},
		{
			name: "duplicate plan keys", code: "restore_plan_invalid",
			editPlan: func(plan *restorePlan) { plan.Keys[0] = plan.Keys[1] },
		},
		{
			name: "legacy receipt without probe", code: "restore_probe_unavailable", saveProbe: true, legacyReceipt: true,
		},
		{
			name: "probe outside selection", code: "restore_receipt_mismatch", saveProbe: true,
			editReceipt: func(fields map[string]any) { fields["probe"].(map[string]any)["original_key"] = prefix + "outside.csv" },
		},
		{
			name: "probe destination mismatch", code: "restore_receipt_mismatch", saveProbe: true,
			editReceipt: func(fields map[string]any) {
				fields["probe"].(map[string]any)["destination_key"] = "different/report.csv"
			},
		},
		{
			name: "probe checksum invalid", code: "restore_receipt_invalid", saveProbe: true,
			editReceipt: func(fields map[string]any) { fields["probe"].(map[string]any)["sha256"] = "invalid" },
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			planPath, receiptPath := filepath.Join(dir, "restore.json"), filepath.Join(dir, "restore-verified.json")
			probePath := filepath.Join(dir, "probe.json")
			selected := manifest
			if tc.emptySelection {
				selected.Objects = nil
			}
			if !tc.missingPlan {
				keys := make([]string, 0, len(selected.Objects))
				// Deliberately keep the fixture's unsorted key order in the plan.
				for _, entry := range selected.Objects {
					keys = append(keys, entry.Key)
				}
				source, mapped := prefix, destinationPrefix
				plan := restorePlan{
					Version: restorePlanVersion, SnapshotID: id, BucketScopeSHA256: snapshotBucketScope(primary, vault),
					ManifestSHA256: selected.manifestSHA256, Prefix: &source, DestinationPrefix: &mapped, Keys: keys,
				}
				if tc.editPlan != nil {
					tc.editPlan(&plan)
				}
				if err := writeRestoreReceiptCheckFixture(planPath, plan); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.missingReceipt {
				report := snapshotVerificationReport{
					recoveryReport: recoveryReport{
						Prefix: prefix, DestinationPrefix: destinationPrefix, Objects: len(selected.Objects), CompletedAt: now,
					},
					Verified: true,
				}
				if tc.saveProbe && !tc.legacyReceipt {
					report.probe = &restoreReceiptProbe{
						OriginalKey: prefix + "résumé.csv", DestinationKey: destinationPrefix + "résumé.csv", SHA256: digest(nil),
					}
				}
				if err := writeRestoreVerificationReceipt(receiptPath, snapshotBucketScope(vault), snapshotBucketScope(primary), selected, report, !tc.skipExtras); err != nil {
					t.Fatal(err)
				}
				if tc.editReceipt != nil {
					body, err := os.ReadFile(receiptPath)
					if err != nil {
						t.Fatal(err)
					}
					var fields map[string]any
					if err := json.Unmarshal(body, &fields); err != nil {
						t.Fatal(err)
					}
					tc.editReceipt(fields)
					if err := writeRestoreReceiptCheckFixture(receiptPath, fields); err != nil {
						t.Fatal(err)
					}
				}
			}

			configuredTarget := primary.name
			if tc.configuredTarget != "" {
				configuredTarget = tc.configuredTarget
			}
			args := []string{
				"check-restore-receipt", "--receipt", receiptPath, "--from-plan", planPath, "--max-age", "24h",
				"--primary-endpoint", primary.endpoint, "--primary-bucket", configuredTarget,
				"--vault-endpoint", vault.endpoint, "--vault-region", vault.region, "--vault-bucket", vault.name,
			}
			if tc.requireExtraKeys {
				args = append(args, "--require-extra-keys")
			}
			if tc.saveProbe {
				args = append(args, "--save-probe", probePath)
			}
			var out bytes.Buffer
			err := run(t.Context(), args, &out)
			var report restoreReceiptCheckReport
			wantPass := tc.code == "restore_receipt_fresh"
			if decodeErr := json.Unmarshal(out.Bytes(), &report); decodeErr != nil || report.Code != tc.code ||
				report.Passed != wantPass || (err == nil) != wantPass || (report.Detail == "") != wantPass ||
				report.CheckedAt.IsZero() || report.RequireExtraKeys != tc.requireExtraKeys {
				t.Fatalf("unexpected check report %s, error=%v, decode=%v", out.Bytes(), err, decodeErr)
			}
			if wantPass && (report.SnapshotID != id || report.VerifiedAt == nil || !report.VerifiedAt.Equal(now) ||
				report.ExtraKeysChecked == nil || *report.ExtraKeysChecked == tc.skipExtras) {
				t.Fatalf("unexpected verification evidence in %s", out.Bytes())
			}
			info, statErr := os.Stat(probePath)
			if !wantPass || !tc.saveProbe {
				if report.ProbeFile != "" || !errors.Is(statErr, os.ErrNotExist) {
					t.Fatalf("unexpected probe publication: %+v, stat=%v", report, statErr)
				}
				return
			}
			if report.ProbeFile != probePath || statErr != nil || info.Mode().Perm() != 0600 {
				t.Fatalf("probe file should be private: %+v, stat=%v", report, statErr)
			}
			original, err := os.ReadFile(probePath)
			if err != nil {
				t.Fatal(err)
			}
			out.Reset()
			err = run(t.Context(), args, &out)
			var collision restoreReceiptCheckReport
			if decodeErr := json.Unmarshal(out.Bytes(), &collision); err == nil || decodeErr != nil ||
				collision.Passed || collision.ProbeFile != "" || collision.Code != "restore_probe_save_failed" {
				t.Fatalf("unexpected probe collision report %s, error=%v, decode=%v", &out, err, decodeErr)
			}
			if current, err := os.ReadFile(probePath); err != nil || !bytes.Equal(current, original) {
				t.Fatalf("probe collision changed existing evidence: %v", err)
			}
		})
	}
}

func writeRestoreReceiptCheckFixture(path string, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return os.WriteFile(path, body, 0600)
}
