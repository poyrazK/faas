package objectnode

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/google/uuid"
)

type scrubRepairBatchFixture struct {
	dataDir, backupDir string
	backup             BackupInfo
	findings           []ScrubFindingView
	blobs              map[string]string
}

func newScrubRepairBatchFixture(t *testing.T, keys ...string) scrubRepairBatchFixture {
	t.Helper()
	s := testStore(t)
	fixture := scrubRepairBatchFixture{dataDir: s.root, backupDir: filepath.Join(t.TempDir(), "backup"), blobs: make(map[string]string)}
	for _, key := range keys {
		putText(t, s, key, "original")
		fixture.blobs[key] = scrubObjectPath(t, s, key)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var err error
	fixture.backup, err = Backup(t.Context(), fixture.dataDir, fixture.backupDir)
	if err != nil {
		t.Fatal(err)
	}
	s, err = Open(fixture.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.Close() }()
	for _, path := range fixture.blobs {
		if err := os.WriteFile(path, []byte("damaged!"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.StartScrub(t.Context()); err != nil {
		t.Fatal(err)
	}
	if status := finishTestScrub(t, s, 1024); status.Failures != int64(len(keys)) {
		t.Fatal(status)
	}
	findings, err := s.ScrubFindings(t.Context(), "", int32(len(keys)))
	if err != nil || len(findings.Items) != len(keys) {
		t.Fatal(findings, err)
	}
	fixture.findings = findings.Items
	return fixture
}

func exportTestRepairBatchFindings(t *testing.T, findings []ScrubFindingView) string {
	t.Helper()
	export := filepath.Join(t.TempDir(), "findings.json")
	body, err := json.Marshal(findings)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(export, body, 0600); err != nil {
		t.Fatal(err)
	}
	return export
}

func prepareTestRepairBatch(t *testing.T, f scrubRepairBatchFixture) string {
	t.Helper()
	bundle := filepath.Join(t.TempDir(), "batch")
	info, err := PrepareScrubRepairBatch(t.Context(), f.backupDir, exportTestRepairBatchFindings(t, f.findings), bundle,
		ScrubRepairBatchLimits{MaxObjects: len(f.findings), MaxBytes: 8 * int64(len(f.findings))})
	if err != nil || info.Bytes != 8*int64(len(f.findings)) || info.BackupID != f.backup.ID ||
		info.BackupManifestSHA256 != f.backup.ManifestSHA256 || len(info.Entries) != len(f.findings) {
		t.Fatal(info, err)
	}
	for i, entry := range info.Entries {
		if entry.FindingID != f.findings[i].ID || entry.Target != f.findings[i].Target {
			t.Fatal("batch changed the selected finding", entry)
		}
	}
	return bundle
}

func TestPrepareScrubRepairBatchBoundsAndAtomicPublication(t *testing.T) {
	f := newScrubRepairBatchFixture(t, "one", "two")
	for _, tc := range []struct {
		name   string
		limits ScrubRepairBatchLimits
		edit   func([]ScrubFindingView)
		want   error
	}{
		{name: "object limit", limits: ScrubRepairBatchLimits{1, 16}, want: ErrInvalid},
		{name: "byte limit", limits: ScrubRepairBatchLimits{2, 15}, want: ErrCapacity},
		{name: "duplicate selection", limits: ScrubRepairBatchLimits{2, 16}, want: ErrInvalid,
			edit: func(findings []ScrubFindingView) { findings[1] = findings[0] }},
		{name: "second finding lacks exact backup blob", limits: ScrubRepairBatchLimits{2, 16}, want: ErrPrecondition,
			edit: func(findings []ScrubFindingView) {
				findings[1].Target.BlobID = uuid.NewString()
				findings[1].ID = scrubSeal(findings[1].Target)
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			findings := slices.Clone(f.findings)
			if tc.edit != nil {
				tc.edit(findings)
			}
			dir := t.TempDir()
			_, err := PrepareScrubRepairBatch(t.Context(), f.backupDir, exportTestRepairBatchFindings(t, findings), filepath.Join(dir, "batch"), tc.limits)
			if !errors.Is(err, tc.want) {
				t.Fatal(err)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
				t.Fatal("failed preparation left a partial bundle", entries, err)
			}
		})
	}
}

func TestScrubRepairBatchReportsIndependentOutcomes(t *testing.T) {
	f := newScrubRepairBatchFixture(t, "superseded", "bad-source", "healthy", "damaged")
	bundle := prepareTestRepairBatch(t, f)
	if err := os.Rename(f.backupDir, f.backupDir+"-offline"); err != nil {
		t.Fatal(err)
	}
	var supersededPath string
	for _, finding := range f.findings {
		key := finding.Target.Key
		switch key {
		case "superseded":
			s, err := Open(f.dataDir)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = s.Close() })
			putText(t, s, key, "original")
			supersededPath = scrubObjectPath(t, s, key)
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
		case "bad-source":
			if err := os.WriteFile(filepath.Join(bundle, finding.ID+".data"), []byte("altered!"), 0600); err != nil {
				t.Fatal(err)
			}
		case "healthy":
			if err := os.WriteFile(f.blobs[key], []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, apply := range []bool{false, true} {
		report, err := ScrubRepairBatchFromBundle(t.Context(), f.dataDir, bundle, apply)
		if err == nil || report.Passed || report.Apply != apply || report.BackupID != f.backup.ID || len(report.Entries) != 4 {
			t.Fatal(report, err)
		}
		for i, entry := range report.Entries {
			key := f.findings[i].Target.Key
			if entry.Target.Key != key || entry.FindingID != f.findings[i].ID {
				t.Fatal(entry)
			}
			want := map[string]string{"superseded": "superseded", "bad-source": "failed", "healthy": "already_healthy", "damaged": "ready"}[key]
			if key == "damaged" && apply {
				want = "repaired"
			}
			if entry.Status != want || ((want == "superseded" || want == "failed") != (entry.Detail != "")) {
				t.Fatalf("want status %q, got %+v", want, entry)
			}
		}
		want := "damaged!"
		if apply {
			want = "original"
		}
		if string(readScrubRepairTestFile(t, f.blobs["damaged"])) != want ||
			string(readScrubRepairTestFile(t, f.blobs["bad-source"])) != "damaged!" ||
			string(readScrubRepairTestFile(t, supersededPath)) != "original" {
			t.Fatal("batch changed an ineligible blob or skipped an eligible repair")
		}
	}
}

func TestScrubRepairBatchResumesAfterInterruption(t *testing.T) {
	f := newScrubRepairBatchFixture(t, "one", "two", "three")
	bundle := prepareTestRepairBatch(t, f)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	published := 0
	report, err := scrubRepairBatchFromBundle(ctx, f.dataDir, bundle, nil, true, func(phase string) error {
		if phase == "published" {
			published++
			if published == 2 {
				cancel()
			}
		}
		return ctx.Err()
	})
	if !errors.Is(err, context.Canceled) || report.Passed || len(report.Entries) != 3 {
		t.Fatal(report, err)
	}
	if report.Entries[0].Status != "repaired" || report.Entries[1].Status != "failed" || report.Entries[2].Status != "not_processed" {
		t.Fatal(report)
	}
	report, err = ScrubRepairBatchFromBundle(t.Context(), f.dataDir, bundle, true)
	if err != nil || !report.Passed || report.Entries[0].Status != "already_healthy" ||
		report.Entries[1].Status != "already_healthy" || report.Entries[2].Status != "repaired" {
		t.Fatal(report, err)
	}
	node := &Store{root: f.dataDir}
	for _, entry := range report.Entries {
		finding, err := node.readScrubFinding(entry.FindingID)
		if err != nil || finding.State != "verified" || string(readScrubRepairTestFile(t, f.blobs[entry.Target.Key])) != "original" {
			t.Fatal(finding, err)
		}
	}
}
