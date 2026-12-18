package objectnode

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"
)

func writeRepairFindingExport(t *testing.T, finding ScrubFindingView) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "finding.json")
	body, err := json.MarshalIndent(finding, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func prepareTestRepairBundle(t *testing.T, f scrubRepairFixture) string {
	t.Helper()
	finding := writeRepairFindingExport(t, ScrubFindingView{ScrubFinding: f.finding, Current: true, CurrentKnown: true})
	bundleDir := filepath.Join(t.TempDir(), "bundle")
	bundle, err := PrepareScrubRepair(t.Context(), f.backupDir, finding, bundleDir)
	if err != nil || bundle.FindingID != f.finding.ID || bundle.Target != f.finding.Target ||
		bundle.BackupID != f.backup.ID || bundle.BackupManifestSHA256 != f.backup.ManifestSHA256 {
		t.Fatal(bundle, err)
	}
	return bundleDir
}

func TestPrepareScrubRepairRejectsInvalidExportOrBackup(t *testing.T) {
	for _, scenario := range []string{"unknown current status", "finding and target disagree", "corrupt backup manifest"} {
		t.Run(scenario, func(t *testing.T) {
			f := newScrubRepairFixture(t, "damaged!", false)
			finding := ScrubFindingView{ScrubFinding: f.finding, Current: true, CurrentKnown: true}
			switch scenario {
			case "unknown current status":
				finding.CurrentKnown = false
			case "finding and target disagree":
				finding.Target.BlobID = uuid.NewString()
			case "corrupt backup manifest":
				manifest := filepath.Join(f.backupDir, "manifest.jsonl")
				body := append(readScrubRepairTestFile(t, manifest), '\n')
				if err := os.WriteFile(manifest, body, 0600); err != nil {
					t.Fatal(err)
				}
			}
			export := writeRepairFindingExport(t, finding)
			bundle := filepath.Join(t.TempDir(), "bundle")
			if _, err := PrepareScrubRepair(t.Context(), f.backupDir, export, bundle); err == nil {
				t.Fatal("preparation accepted an unproven source")
			}
			if _, err := os.Lstat(bundle); !errors.Is(err, os.ErrNotExist) {
				t.Fatal("failed preparation published a bundle", err)
			}
		})
	}
}

func TestScrubRepairBundleRejectsChanges(t *testing.T) {
	for _, scenario := range []string{"modified payload", "modified provenance", "superseded finding"} {
		t.Run(scenario, func(t *testing.T) {
			f := newScrubRepairFixture(t, "damaged!", false)
			bundle := prepareTestRepairBundle(t, f)
			destination, want := f.blob, "damaged!"
			switch scenario {
			case "modified payload":
				if err := os.WriteFile(filepath.Join(bundle, scrubRepairBundleBlob), []byte("changed!"), 0600); err != nil {
					t.Fatal(err)
				}
			case "modified provenance":
				path := filepath.Join(bundle, scrubRepairBundleManifest)
				var record scrubRepairBundleRecord
				if err := json.Unmarshal(readScrubRepairTestFile(t, path), &record); err != nil {
					t.Fatal(err)
				}
				record.BackupID = uuid.NewString()
				if _, err := writeJSON(path, record); err != nil {
					t.Fatal(err)
				}
			case "superseded finding":
				s, err := Open(f.dataDir)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = s.Close() })
				putText(t, s, "key", "original")
				destination, want = scrubObjectPath(t, s, "key"), "original"
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			}
			report, err := ScrubRepairFromBundle(t.Context(), f.dataDir, bundle, true)
			if err == nil || report.Status != "" {
				t.Fatal(report, err)
			}
			if got := string(readScrubRepairTestFile(t, destination)); got != want {
				t.Fatalf("refused repair changed bytes to %q, want %q", got, want)
			}
			node := &Store{root: f.dataDir}
			if finding, err := node.readScrubFinding(f.finding.ID); err != nil || finding.State != "detected" {
				t.Fatal("refused repair changed the finding", finding, err)
			}
		})
	}
}

func TestScrubRepairBundleRetriesWithoutBackup(t *testing.T) {
	f := newScrubRepairFixture(t, "damaged!", false)
	bundle := prepareTestRepairBundle(t, f)
	if err := os.Rename(f.backupDir, f.backupDir+"-offline"); err != nil {
		t.Fatal(err)
	}
	preview, err := ScrubRepairFromBundle(t.Context(), f.dataDir, bundle, false)
	if err != nil || preview.Status != "ready" || preview.BackupID != f.backup.ID {
		t.Fatal(preview, err)
	}
	interrupted := errors.New("interrupted after publish")
	_, err = scrubRepairFromBundle(t.Context(), f.dataDir, bundle, true, func(phase string) error {
		if phase == "published" {
			return interrupted
		}
		return nil
	})
	if !errors.Is(err, interrupted) || string(readScrubRepairTestFile(t, f.blob)) != "original" {
		t.Fatal("repair did not reach the intended retry state", err)
	}
	node := &Store{root: f.dataDir}
	if finding, err := node.readScrubFinding(f.finding.ID); err != nil || finding.State != "detected" {
		t.Fatal("interrupted repair recorded premature success", finding, err)
	}
	report, err := ScrubRepairFromBundle(t.Context(), f.dataDir, bundle, true)
	if err != nil || report.Status != "already_healthy" || report.BackupManifestSHA256 != f.backup.ManifestSHA256 {
		t.Fatal(report, err)
	}
	if finding, err := node.readScrubFinding(f.finding.ID); err != nil || finding.State != "verified" {
		t.Fatal("retry did not complete verification", finding, err)
	}
}
