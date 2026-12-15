package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/onebox-faas/faas/pkg/objectreadprobe/handoff"
)

func TestRehearsalOutputsRejectFilenameAliases(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(t.TempDir(), "linked")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(dir, "child")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	linkedChild := filepath.Join(filepath.Dir(link), "linked-child")
	if err := os.Symlink(child, linkedChild); err != nil {
		t.Fatal(err)
	}
	parentThroughLink := linkedChild + string(filepath.Separator) + ".." + string(filepath.Separator)
	for _, options := range []restoreRehearsalOptions{
		{checkpoint: filepath.Join(dir, "Restore.db"), receipt: filepath.Join(dir, "restore.db")},
		{receipt: filepath.Join(dir, "caf\u00e9.json"), probePath: filepath.Join(link, "cafe\u0301.json")},
		{checkpoint: filepath.Join(dir, "restore.db"), receipt: parentThroughLink + "restore.db"},
	} {
		if err := checkRehearsalOutputPaths(options); err == nil || !strings.Contains(err.Error(), "require distinct paths") {
			t.Fatalf("output alias passed rehearsal preflight for %+v, got %v", options, err)
		}
	}
	if err := checkRehearsalOutputPaths(restoreRehearsalOptions{
		checkpoint: filepath.Join(dir, "restore.db"), receipt: filepath.Join(t.TempDir(), "restore.db"),
	}); err != nil {
		t.Fatalf("outputs in distinct directories were rejected: %v", err)
	}
}

func TestRehearsalRecognizesSnapshotSourceWithDefaultHTTPSPort(t *testing.T) {
	for _, tc := range []struct {
		source, destination string
		match               bool
	}{
		{"https://source.example", "https://SOURCE.example:443/", true},
		{"https://source.example:443", "https://source.example", true},
		{"https://[2001:db8::1]:443", "https://[2001:db8::1]/", true},
		{"https://source.example:8443", "https://source.example", false},
		{"https://source.example:443", "https://rehearsal.example", false},
	} {
		source := bucket{endpoint: tc.source, region: "us-east-1", name: "objects"}
		destination := bucket{endpoint: tc.destination, region: source.region, name: source.name}
		if got := matchesRehearsalSource(destination, snapshotBucketScope(source)); got != tc.match {
			t.Errorf("source match for %q and %q = %v, want %v", tc.source, tc.destination, got, tc.match)
		}
		destination.name = "other-bucket"
		if matchesRehearsalSource(destination, snapshotBucketScope(source)) {
			t.Errorf("different bucket at %q matched source", tc.destination)
		}
	}
}

func TestRehearsalReceiptRecordsProbeOutputFailure(t *testing.T) {
	dir := t.TempDir()
	options := restoreRehearsalOptions{receipt: filepath.Join(dir, "receipt.json"), probePath: filepath.Join(dir, "probe.json"), probeMaxAge: time.Second}
	primary := bucket{endpoint: "https://rehearsal.example", region: "us-east-1", name: "rehearsal"}
	now := time.Now().UTC()
	report := restoreRehearsalReport{
		Version: restoreRehearsalReceiptVersion, Executed: true, ExtraKeysChecked: true,
		ManifestSHA256: digest([]byte("manifest")), BucketScopeSHA256: snapshotBucketScope(primary),
		SelectionSHA256: digest([]byte("selection")), RecoveryPoint: now.Add(-3 * time.Minute),
		snapshotVerificationReport: snapshotVerificationReport{
			ExpectedObjects: 1, ExpectedBytes: 4, MetadataInManifest: true, Verified: true,
			probe: &restoreReceiptProbe{OriginalKey: "report", DestinationKey: "report", SHA256: digest([]byte("data")), Bytes: 4},
			recoveryReport: recoveryReport{
				SnapshotID: "ABCDEFGHIJKLMNOPQRSTUVWXYZ", Objects: 1, Bytes: 4, StartedAt: now.Add(-2 * time.Minute),
				CompletedAt: now.Add(-time.Minute), DurationMilliseconds: time.Minute.Milliseconds(),
			},
		},
	}
	if err := saveRestoreRehearsal(primary, options, &report); err == nil || report.Passed || report.Code != "probe_save_failed" {
		t.Fatalf("expected an expired probe to fail the rehearsal: %+v (%v)", report, err)
	}
	receipt, err := readRestoreRehearsalReceipt(options.receipt)
	if err != nil || receipt.Passed || !receipt.Verified || receipt.Code != report.Code || receipt.Detail != report.Detail {
		t.Fatalf("saved receipt disagrees with rehearsal: %+v (%v)", receipt, err)
	}
	verdict := restoreRehearsalCheckReport{CheckedAt: now}
	policy := restoreRehearsalPolicy{maxAge: time.Hour, maxDuration: time.Hour, maxRecoveryPointAge: time.Hour}
	if code, err := checkRestoreRehearsalPolicy(receipt, policy, &verdict); err == nil || code != "restore_rehearsal_not_passed" {
		t.Fatalf("CI accepted a receipt for a failed rehearsal: %s (%v)", code, err)
	}
	if _, err := os.Lstat(options.probePath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("failed probe unexpectedly published: %v", err)
	}
}

func TestRehearsalOutputConflictsPreserveExistingFiles(t *testing.T) {
	for _, collision := range []string{"receipt", "probe"} {
		t.Run(collision, func(t *testing.T) {
			dir := t.TempDir()
			options := restoreRehearsalOptions{receipt: filepath.Join(dir, "receipt.json"), probePath: filepath.Join(dir, "probe.json"), probeMaxAge: time.Hour}
			if err := checkRehearsalOutputPaths(options); err != nil {
				t.Fatal(err)
			}
			path := options.receipt
			if collision == "probe" {
				path = options.probePath
			}
			const existing = "another rehearsal published this file"
			if err := os.WriteFile(path, []byte(existing), 0600); err != nil {
				t.Fatal(err)
			}
			primary := bucket{endpoint: "https://rehearsal.example", region: "us-east-1", name: "rehearsal"}
			now := time.Now().UTC()
			report := restoreRehearsalReport{
				Version: restoreRehearsalReceiptVersion, Executed: true, ExtraKeysChecked: true,
				ManifestSHA256: digest([]byte("manifest")), BucketScopeSHA256: snapshotBucketScope(primary),
				SelectionSHA256: digest([]byte("selection")), RecoveryPoint: now.Add(-3 * time.Minute),
				snapshotVerificationReport: snapshotVerificationReport{
					ExpectedObjects: 1, ExpectedBytes: 4, MetadataInManifest: true, Verified: true,
					probe: &restoreReceiptProbe{OriginalKey: "report", DestinationKey: "report", SHA256: digest([]byte("data")), Bytes: 4},
					recoveryReport: recoveryReport{
						SnapshotID: "ABCDEFGHIJKLMNOPQRSTUVWXYZ", Objects: 1, Bytes: 4, StartedAt: now.Add(-2 * time.Minute),
						CompletedAt: now.Add(-time.Minute), DurationMilliseconds: time.Minute.Milliseconds(),
					},
				},
			}
			err := saveRestoreRehearsal(primary, options, &report)
			if !errors.Is(err, os.ErrExist) || report.Passed || report.ProbeFile != "" || report.Code != collision+"_save_failed" {
				t.Fatalf("invalid failed rehearsal result: %+v, %v", report, err)
			}
			if body, err := os.ReadFile(path); err != nil || string(body) != existing {
				t.Fatalf("conflicting output changed: %q, %v", body, err)
			}
			if collision == "receipt" {
				if _, err := os.Lstat(options.probePath); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("failed receipt left a probe: %v", err)
				}
			} else {
				receipt, err := readRestoreRehearsalReceipt(options.receipt)
				if err != nil || receipt.Passed || receipt.Code != report.Code || receipt.ProbeFile != "" {
					t.Fatalf("receipt did not record failed probe publication: %+v, %v", receipt, err)
				}
			}
		})
	}
}

func TestRehearseRestoreCLI(t *testing.T) {
	const id, data, contentType = "ABCDEFGHIJKLMNOPQRSTUVWXYZ", "data", "text/csv"
	const key, mapped, extra = "reports/weekly.csv", "drill/weekly.csv", "unrelated.csv"
	manifest, err := decodeSnapshotManifest(recoveryFixtureManifest(t, id, data, key, "reports/skipped.csv"), nil)
	if err != nil {
		t.Fatal(err)
	}
	manifest.Version = snapshotVersionWithAsOf
	manifest.SourceBucketSHA256 = snapshotBucketScope(bucket{"https://source.fixture.example", "us-east-1", "source"})
	manifest.StartedAt = time.Now().UTC().Add(-time.Hour)
	manifest.FinishedAt = manifest.StartedAt
	manifest.AsOf = manifest.StartedAt.Add(-time.Hour)
	for i := range manifest.Objects {
		manifest.Objects[i].SourceVersionID = "retained"
		manifest.Objects[i].MetadataSHA256 = snapshotMetadataDigest(&s3.GetObjectOutput{ContentType: aws.String(contentType)})
	}
	body, err := encodeSnapshotManifest(manifest, nil)
	if err != nil {
		t.Fatal(err)
	}
	var stored, unexpected, driftDuringAudit atomic.Bool
	var storedReads, writes, attempts atomic.Int32
	primary, vault := serveRecoveryBuckets(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/vault/"+manifestKey(id):
			_, _ = w.Write(body)
		case r.Method == http.MethodGet && r.URL.Path == "/vault/"+snapshotObjectKey(id, key):
			w.Header().Set("Content-Type", contentType)
			_, _ = io.WriteString(w, data)
		case r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/target":
			query := r.URL.Query()
			if query.Get("prefix") != "" || query.Get("list-type") != "2" || query.Get("encoding-type") != "url" {
				t.Errorf("unexpected rehearsal listing: %s", r.URL)
			}
			_, _ = io.WriteString(w, "<ListBucketResult><IsTruncated>false</IsTruncated><EncodingType>url</EncodingType>")
			if stored.Load() {
				_, _ = fmt.Fprintf(w, "<Contents><Key>%s</Key></Contents>", mapped)
			}
			if unexpected.Load() {
				_, _ = fmt.Fprintf(w, "<Contents><Key>%s</Key></Contents>", extra)
			}
			_, _ = io.WriteString(w, "</ListBucketResult>")
		case r.Method == http.MethodGet && r.URL.Path == "/target/"+mapped:
			if !stored.Load() {
				writeRecoveryFixtureError(w, http.StatusNotFound, "NoSuchKey")
				return
			}
			w.Header().Set("Content-Type", contentType)
			if storedReads.Add(1) == 2 && driftDuringAudit.Load() {
				w.Header().Set("Content-Type", "text/plain")
			}
			_, _ = io.WriteString(w, data)
		case r.Method == http.MethodPut && r.URL.Path == "/target/"+mapped:
			attempts.Add(1)
			payload, err := io.ReadAll(r.Body)
			if err != nil || string(payload) != data || r.Header.Get("If-None-Match") != "*" {
				t.Errorf("invalid rehearsal write: body=%q, condition=%q, error=%v", payload, r.Header.Get("If-None-Match"), err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if !stored.CompareAndSwap(false, true) {
				writeRecoveryFixtureError(w, http.StatusPreconditionFailed, "PreconditionFailed")
				return
			}
			writes.Add(1)
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	dir := t.TempDir()
	outputs := t.TempDir()
	for _, name := range []string{"child", "rehearsal"} {
		if err := os.Mkdir(filepath.Join(outputs, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(dir, "linked-child")
	if err := os.Symlink(filepath.Join(outputs, "child"), link); err != nil {
		t.Fatal(err)
	}
	sep := string(filepath.Separator)
	outputPrefix := link + sep + ".." + sep + "rehearsal" + sep
	plan, checkpoint := filepath.Join(dir, "plan.json"), outputPrefix+"restore.db"
	receipt, probe := outputPrefix+"receipt.json", outputPrefix+"probe.json"
	buckets := []string{"--primary-endpoint", primary, "--primary-bucket", "target",
		"--vault-endpoint", vault, "--vault-region", "us-east-1", "--vault-bucket", "vault"}
	savePlan := slices.Concat([]string{"restore", "--snapshot", id, "--preflight-only", "--save-plan", plan,
		"--prefix", "reports/", "--destination-prefix", "drill/", "--key", key}, buckets)
	if err := run(t.Context(), savePlan, io.Discard); err != nil {
		t.Fatal(err)
	}

	runRehearsal := func(wantCode string, wantPass bool, args ...string) restoreRehearsalReport {
		t.Helper()
		var output bytes.Buffer
		err := run(t.Context(), slices.Concat([]string{"rehearse-restore", "--from-plan", plan, "--checkpoint", checkpoint}, buckets, args), &output)
		var report restoreRehearsalReport
		decodeErr := json.Unmarshal(output.Bytes(), &report)
		if decodeErr != nil || report.Code != wantCode || report.Passed != wantPass || (err == nil) != wantPass {
			t.Fatalf("rehearsal code=%s, pass=%v, error=%v, decode=%v, output=%s", wantCode, wantPass, err, decodeErr, &output)
		}
		return report
	}
	checkAbsent := func(paths ...string) {
		t.Helper()
		for _, path := range paths {
			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("expected %s to be absent, stat error=%v", path, err)
			}
		}
	}

	preview := runRehearsal("rehearsal_ready", true, "--save-receipt", receipt, "--probe-key", key, "--save-probe", probe)
	if preview.Executed || preview.Verified || preview.Preflight == nil || preview.Preflight.Missing != 1 ||
		preview.ExpectedObjects != 1 || preview.ExpectedBytes != int64(len(data)) || !preview.AsOf.Equal(manifest.AsOf) || attempts.Load() != 0 {
		t.Fatalf("invalid preview: %+v", preview)
	}
	checkAbsent(checkpoint, receipt, probe)

	execution := []string{"--execute", "--save-receipt", receipt, "--probe-key", key, "--save-probe", probe}
	unexpected.Store(true)
	extraReport := runRehearsal("preflight_failed", false, execution...)
	if extraReport.Preflight.Ready || !slices.Equal(extraReport.Issues, []snapshotVerificationIssue{{Key: extra, Reason: "unexpected_key"}}) {
		t.Fatalf("unexpected key outside mapped prefix must block rehearsal: %+v", extraReport)
	}
	unexpected.Store(false)
	stored.Store(true)
	runRehearsal("destination_not_empty", false, execution...)
	if attempts.Load() != 0 {
		t.Fatalf("preflight failures attempted %d writes", attempts.Load())
	}
	stored.Store(false)
	storedReads.Store(0)
	driftDuringAudit.Store(true)
	failed := runRehearsal("verification_failed", false, execution...)
	if !failed.Executed || failed.Verified || !slices.Equal(failed.Issues, []snapshotVerificationIssue{{Key: mapped, Reason: "metadata_mismatch"}}) {
		t.Fatalf("post-restore audit did not detect drift: %+v", failed)
	}
	checkAbsent(receipt, probe)

	driftDuringAudit.Store(false)
	overBudget := runRehearsal("rehearsal_time_budget_exceeded", false, slices.Concat(execution, []string{"--max-duration", "1ns"})...)
	receiptBody, err := os.ReadFile(receipt)
	if err != nil {
		t.Fatal(err)
	}
	var saved restoreRehearsalReport
	if err := json.Unmarshal(receiptBody, &saved); err != nil || saved.Passed || !saved.Verified || !saved.ExtraKeysChecked ||
		saved.Code != overBudget.Code || saved.Objects != 1 || saved.Bytes != int64(len(data)) ||
		!saved.AsOf.Equal(manifest.AsOf) || !saved.RecoveryPoint.Equal(manifest.AsOf) ||
		!saved.StartedAt.Equal(failed.StartedAt) || saved.DurationMilliseconds != saved.CompletedAt.Sub(saved.StartedAt).Milliseconds() {
		t.Fatalf("invalid rehearsal receipt: %s, error=%v", receiptBody, err)
	}
	checkAbsent(probe)
	// Reuse the same checkpoint with fresh output paths.
	passReceipt := outputPrefix + "passed.json"
	passed := runRehearsal("rehearsal_passed", true, "--execute", "--save-receipt", passReceipt,
		"--probe-key", key, "--save-probe", probe, "--probe-max-age", "2h")
	file, err := handoff.ReadFile(probe)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := file.Spec("", time.Now()); err != nil || file.SnapshotID != id || file.ManifestSHA256 != passed.ManifestSHA256 ||
		file.Key != mapped || file.Bucket != "target" || file.SHA256 != digest([]byte(data)) ||
		!file.ExpiresAt.Equal(passed.CompletedAt.Add(2*time.Hour)) || passed.ProbeFile != probe ||
		passed.Version != restoreRehearsalProbeReceiptVersion || passed.ProbeSHA256 == "" || writes.Load() != 1 {
		t.Fatalf("invalid checked probe or duplicate successful write: %+v, writes=%d, error=%v", file, writes.Load(), err)
	}
	var output bytes.Buffer
	if err := run(t.Context(), slices.Concat([]string{"check-restore-rehearsal", "--from-plan", plan, "--receipt", passReceipt,
		"--max-age", "24h", "--max-duration", "15m", "--max-recovery-point-age", "24h"}, buckets), &output); err != nil {
		t.Fatalf("the checker rejected a saved rehearsal receipt: %v, %s", err, &output)
	}
	var verdict restoreRehearsalCheckReport
	if err := json.Unmarshal(output.Bytes(), &verdict); err != nil || !verdict.Passed || !verdict.RecoveryPoint.Equal(manifest.AsOf) {
		t.Fatalf("invalid rehearsal verdict: %s, error=%v", &output, err)
	}
}
