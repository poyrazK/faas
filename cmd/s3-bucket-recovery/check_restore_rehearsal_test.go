package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

func TestCheckRestoreRehearsalCLI(t *testing.T) {
	for _, scope := range []string{"PRIMARY", "VAULT"} {
		t.Setenv("GREGALE_S3_"+scope+"_ACCESS_KEY_ID", "")
		t.Setenv("GREGALE_S3_"+scope+"_SECRET_ACCESS_KEY", "")
	}
	primary := bucket{"https://primary.invalid", "us-east-1", "rehearsal"}
	vault := bucket{"https://vault.invalid", "ca-central-1", "vault"}
	scope := snapshotBucketScope(primary, vault)
	const prefix, destinationPrefix = "reports/", "rehearsal/"
	keys := []string{prefix + "monthly.csv", prefix + "weekly.csv"}
	selectionSHA256, err := restoreSelectionSHA256(prefix, destinationPrefix, keys)
	if err != nil {
		t.Fatal(err)
	}
	completedAt := time.Now().UTC().Add(-2 * time.Hour)
	startedAt := completedAt.Add(-2 * time.Minute)
	point := startedAt.Add(-3 * time.Hour)
	manifest := snapshotManifest{
		ID: "ABCDEFGHIJKLMNOPQRSTUVWXYZ", StartedAt: point,
		manifestSHA256: digest([]byte("rehearsal manifest")),
		Objects:        []snapshotEntry{{Key: keys[0]}, {Key: keys[1]}},
	}
	dir := t.TempDir()
	planPath := filepath.Join(dir, "plan.json")
	if err := saveRestorePlan(planPath, scope, manifest, restoreSelection{prefix: prefix, destinationPrefix: destinationPrefix}); err != nil {
		t.Fatal(err)
	}
	valid := restoreRehearsalReport{
		Version: restoreRehearsalReceiptVersion, Executed: true, Passed: true, Code: "rehearsal_passed",
		ManifestSHA256: manifest.manifestSHA256, BucketScopeSHA256: scope, SelectionSHA256: selectionSHA256,
		RecoveryPoint: manifest.recoveryPoint(), ExtraKeysChecked: true,
		snapshotVerificationReport: snapshotVerificationReport{
			ExpectedObjects: 2, ExpectedBytes: 10, Verified: true, MetadataInManifest: true,
			recoveryReport: recoveryReport{
				SnapshotID: manifest.ID, Prefix: prefix, DestinationPrefix: destinationPrefix, Keys: keys,
				Objects: 2, Bytes: 10, StartedAt: startedAt, CompletedAt: completedAt, DurationMilliseconds: 120000,
			},
		},
	}
	probePath := filepath.Join(dir, "published-probe.json")
	movedProbePath := filepath.Join(dir, "moved-probe.json")
	wrongProbePath := filepath.Join(dir, "wrong-probe.json")
	probeBody, err := checkedRestoreProbeBody(primary, restoreVerificationReceipt{
		SnapshotID: manifest.ID, ManifestSHA256: manifest.manifestSHA256, VerifiedAt: completedAt,
		Probe: &restoreReceiptProbe{OriginalKey: keys[0], DestinationKey: destinationPrefix + "monthly.csv", SHA256: digest([]byte("probe payload")), Bytes: 13},
	}, completedAt.Add(time.Hour), completedAt)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{probePath, movedProbePath} {
		if err := os.WriteFile(path, probeBody, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(wrongProbePath, append(slices.Clone(probeBody), '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	writeReceipt := func(t *testing.T, edit func(map[string]any)) string {
		t.Helper()
		body, err := json.Marshal(valid)
		if err != nil {
			t.Fatal(err)
		}
		if edit != nil {
			var fields map[string]any
			if err := json.Unmarshal(body, &fields); err != nil {
				t.Fatal(err)
			}
			edit(fields)
			body, err = json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(t.TempDir(), "receipt.json")
		if err := os.WriteFile(path, body, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	for _, tc := range []struct {
		name, code string
		options    []string
		edit       func(map[string]any)
		missing    bool
	}{
		{name: "current-object recovery point", code: "restore_rehearsal_passed"},
		{name: "receipt visible before requested probe", code: "restore_rehearsal_probe_missing", edit: func(f map[string]any) {
			f["version"] = restoreRehearsalProbeReceiptVersion
			f["probe_file"], f["probe_sha256"] = filepath.Join(dir, "not-yet-published.json"), digest(probeBody)
		}},
		{name: "matching probe at recorded path", code: "restore_rehearsal_passed", edit: func(f map[string]any) {
			f["version"] = restoreRehearsalProbeReceiptVersion
			f["probe_file"], f["probe_sha256"] = probePath, digest(probeBody)
		}},
		{name: "matching probe moved to artifact directory", code: "restore_rehearsal_passed", options: []string{"--probe", movedProbePath}, edit: func(f map[string]any) {
			f["version"] = restoreRehearsalProbeReceiptVersion
			f["probe_file"], f["probe_sha256"] = filepath.Join(dir, "former-location.json"), digest(probeBody)
		}},
		{name: "probe path contains a different file", code: "restore_rehearsal_probe_mismatch", edit: func(f map[string]any) {
			f["version"] = restoreRehearsalProbeReceiptVersion
			f["probe_file"], f["probe_sha256"] = wrongProbePath, digest(probeBody)
		}},
		{name: "passing version-two receipt lacks probe identity", code: "restore_rehearsal_receipt_invalid", edit: func(f map[string]any) {
			f["version"], f["probe_file"] = restoreRehearsalProbeReceiptVersion, probePath
		}},
		{name: "legacy receipt with matching probe", code: "restore_rehearsal_passed", edit: func(f map[string]any) {
			f["probe_file"] = probePath
		}},
		{name: "legacy receipt with missing probe", code: "restore_rehearsal_probe_missing", edit: func(f map[string]any) {
			f["probe_file"] = filepath.Join(dir, "not-yet-published.json")
		}},
		{name: "equal duration and recovery point limits", code: "restore_rehearsal_passed",
			options: []string{"--max-duration", "2m", "--max-recovery-point-age", "3h"}},
		{name: "historical receipt with only a cutoff", code: "restore_rehearsal_passed", edit: func(f map[string]any) {
			delete(f, "recovery_point")
			f["as_of"] = point
		}},
		{name: "stale evidence", code: "restore_rehearsal_stale", options: []string{"--max-age", "1h"}},
		{name: "execution too slow", code: "restore_rehearsal_duration_exceeded", options: []string{"--max-duration", "1m"}},
		{name: "duration comparison keeps submillisecond precision", code: "restore_rehearsal_duration_exceeded",
			options: []string{"--max-duration", "2m"}, edit: func(f map[string]any) {
				f["started_at"] = startedAt.Add(-time.Nanosecond)
			}},
		{name: "recovery point too old at rehearsal start", code: "restore_rehearsal_recovery_point_too_old",
			options: []string{"--max-recovery-point-age", "2h"}},
		{name: "current-object receipt lacks recovery point", code: "restore_rehearsal_recovery_point_missing",
			edit: func(f map[string]any) { delete(f, "recovery_point") }},
		{name: "missing receipt", code: "restore_rehearsal_receipt_missing", missing: true},
		{name: "wrong configured bucket", code: "restore_rehearsal_receipt_mismatch",
			options: []string{"--primary-bucket", "other-rehearsal"}},
		{name: "different key with same count", code: "restore_rehearsal_receipt_mismatch",
			edit: func(f map[string]any) { f["keys"] = []string{keys[0], prefix + "different.csv"} }},
		{name: "different manifest checksum", code: "restore_rehearsal_receipt_mismatch",
			edit: func(f map[string]any) { f["manifest_sha256"] = scope }},
		{name: "preview", code: "restore_rehearsal_not_passed", edit: func(f map[string]any) {
			f["executed"], f["verified"], f["code"] = false, false, "rehearsal_ready"
		}},
		{name: "verification lacks whole-bucket check", code: "restore_rehearsal_not_passed",
			edit: func(f map[string]any) { f["extra_keys_checked"] = false }},
		{name: "original failure still fails under a looser limit", code: "restore_rehearsal_not_passed", edit: func(f map[string]any) {
			f["passed"], f["code"] = false, "rehearsal_time_budget_exceeded"
		}},
		{name: "contradictory recovery point", code: "restore_rehearsal_receipt_invalid", edit: func(f map[string]any) {
			f["as_of"] = point.Add(-time.Hour)
		}},
		{name: "future completion", code: "restore_rehearsal_receipt_invalid", edit: func(f map[string]any) {
			f["started_at"], f["completed_at"] = startedAt.Add(24*time.Hour), completedAt.Add(24*time.Hour)
		}},
		{name: "tampered duration", code: "restore_rehearsal_receipt_invalid",
			edit: func(f map[string]any) { f["duration_ms"] = 1 }},
		{name: "missing numeric field", code: "restore_rehearsal_receipt_invalid",
			edit: func(f map[string]any) { delete(f, "bytes") }},
		{name: "partial verification", code: "restore_rehearsal_receipt_invalid",
			edit: func(f map[string]any) { f["objects"] = 1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			receipt := filepath.Join(dir, "missing.json")
			if !tc.missing {
				receipt = writeReceipt(t, tc.edit)
			}
			args := []string{"check-restore-rehearsal", "--from-plan", planPath, "--receipt", receipt,
				"--primary-endpoint", primary.endpoint, "--primary-bucket", primary.name,
				"--vault-endpoint", vault.endpoint, "--vault-bucket", vault.name, "--vault-region", vault.region,
				"--max-age", "48h", "--max-duration", "5m", "--max-recovery-point-age", "6h"}
			var output bytes.Buffer
			err := run(t.Context(), slices.Concat(args, tc.options), &output)
			var report restoreRehearsalCheckReport
			decodeErr := json.Unmarshal(output.Bytes(), &report)
			wantPass := tc.code == "restore_rehearsal_passed"
			if decodeErr != nil || (err == nil) != wantPass || report.Passed != wantPass || report.Code != tc.code || report.SnapshotID != manifest.ID {
				t.Fatalf("got verdict %s (error=%v, decode=%v), want %q", &output, err, decodeErr, tc.code)
			}
			if wantPass && (!report.CompletedAt.Equal(completedAt) || !report.RecoveryPoint.Equal(point) ||
				report.RecoveryPointAgeMilliseconds == nil || *report.RecoveryPointAgeMilliseconds != (3*time.Hour).Milliseconds() ||
				report.DurationMilliseconds == nil || *report.DurationMilliseconds != (2*time.Minute).Milliseconds()) {
				t.Fatalf("unexpected recovery measurements: %s", &output)
			}
		})
	}
}
