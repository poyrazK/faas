package objectnode

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
)

type scrubRepairFixture struct {
	dataDir, backupDir string
	blob, receiptPath  string
	backup             BackupInfo
	finding            ScrubFinding
}

func newScrubRepairFixture(t *testing.T, damage string, replicated bool) scrubRepairFixture {
	t.Helper()
	s := testStore(t)
	if replicated {
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if _, err := EnableReplication(t.Context(), s.root); err != nil {
			t.Fatal(err)
		}
		node, err := Open(s.root)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = node.Close() })
		s = node
	}
	id := uuid.NewString()
	if _, err := receiptPut(t, s, "key", "original", id, PutOptions{}); err != nil {
		t.Fatal(err)
	}
	fixture := scrubRepairFixture{
		dataDir: s.root, backupDir: filepath.Join(t.TempDir(), "backup"),
		blob: scrubObjectPath(t, s, "key"), receiptPath: s.receiptPath(id),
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
	if damage == "" {
		err = os.Remove(fixture.blob)
	} else {
		err = os.WriteFile(fixture.blob, []byte(damage), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.StartScrub(t.Context()); err != nil {
		t.Fatal(err)
	}
	if state := finishTestScrub(t, s, 1024); state.Failures != 1 {
		t.Fatal(state)
	}
	findings, err := s.ScrubFindings(t.Context(), "", 10)
	if err != nil || len(findings.Items) != 1 {
		t.Fatal(findings, err)
	}
	fixture.finding = findings.Items[0].ScrubFinding
	return fixture
}

func readScrubRepairTestFile(t *testing.T, path string) []byte {
	t.Helper()
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

func TestScrubRepairPreservesCatalogAndReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, damage string
		replicated   bool
	}{
		{name: "checksum mismatch", damage: "damaged!"},
		{name: "missing blob"},
		{name: "wrong size on replicated primary", damage: "short", replicated: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newScrubRepairFixture(t, tc.damage, tc.replicated)
			catalog := filepath.Join(filepath.Dir(f.blob), "current.json")
			finding := filepath.Join(f.dataDir, "scrub", "findings", f.finding.ID+".json")
			catalogBefore := readScrubRepairTestFile(t, catalog)
			receiptBefore := readScrubRepairTestFile(t, f.receiptPath)
			findingBefore := readScrubRepairTestFile(t, finding)

			report, err := ScrubRepair(t.Context(), f.dataDir, f.backupDir, f.finding.ID, false)
			if err != nil || report.Status != "ready" || report.Target != f.finding.Target ||
				report.BackupID != f.backup.ID || report.BackupManifestSHA256 != f.backup.ManifestSHA256 {
				t.Fatal(report, err)
			}
			if body, err := os.ReadFile(f.blob); string(body) != tc.damage ||
				tc.damage == "" && !errors.Is(err, os.ErrNotExist) || tc.damage != "" && err != nil {
				t.Fatalf("preview changed the damaged blob: %q %v", body, err)
			}
			if !bytes.Equal(findingBefore, readScrubRepairTestFile(t, finding)) {
				t.Fatal("preview changed the finding")
			}

			report, err = ScrubRepair(t.Context(), f.dataDir, f.backupDir, f.finding.ID, true)
			if err != nil || report.Status != "repaired" || string(readScrubRepairTestFile(t, f.blob)) != "original" {
				t.Fatal(report, err)
			}
			if !bytes.Equal(catalogBefore, readScrubRepairTestFile(t, catalog)) ||
				!bytes.Equal(receiptBefore, readScrubRepairTestFile(t, f.receiptPath)) {
				t.Fatal("repair changed object metadata or write receipt")
			}
			s, err := Open(f.dataDir)
			if err != nil {
				t.Fatal(err)
			}
			findings, err := s.ScrubFindings(t.Context(), "", 10)
			if err != nil || len(findings.Items) != 1 || findings.Items[0].State != "verified" ||
				findings.Items[0].LastVerifiedAt.IsZero() || !findings.Items[0].FirstDetectedAt.Equal(f.finding.FirstDetectedAt) ||
				findings.Items[0].Reason != f.finding.Reason || findings.Items[0].ObservedSHA256 != f.finding.ObservedSHA256 {
				t.Fatal(findings, err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			report, err = ScrubRepair(t.Context(), f.dataDir, f.backupDir, f.finding.ID, true)
			if err != nil || report.Status != "already_healthy" {
				t.Fatal(report, err)
			}
		})
	}
}

func TestScrubRepairRefusesUnprovenTargetOrSource(t *testing.T) {
	for _, scenario := range []string{"superseded finding", "corrupt backup", "different object in backup", "running node", "aliased blob"} {
		t.Run(scenario, func(t *testing.T) {
			f := newScrubRepairFixture(t, "damaged!", false)
			want := "damaged!"
			source, destination := f.backupDir, f.blob
			switch scenario {
			case "superseded finding":
				s, err := Open(f.dataDir)
				if err != nil {
					t.Fatal(err)
				}
				putText(t, s, "key", "original")
				destination, want = scrubObjectPath(t, s, "key"), "original"
				if err := s.Close(); err != nil {
					t.Fatal(err)
				}
			case "corrupt backup":
				path, err := filepath.Rel(f.dataDir, f.blob)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(source, "data", path), []byte("changed!"), 0o600); err != nil {
					t.Fatal(err)
				}
			case "different object in backup":
				_, source = backupFixture(t)
			case "running node":
				s, err := Open(f.dataDir)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = s.Close() }()
			case "aliased blob":
				if err := os.Link(f.blob, filepath.Join(t.TempDir(), "alias")); err != nil {
					t.Fatal(err)
				}
			}
			if report, err := ScrubRepair(t.Context(), f.dataDir, source, f.finding.ID, true); err == nil || report.Status != "" {
				t.Fatal(report, err)
			}
			if got := string(readScrubRepairTestFile(t, destination)); got != want {
				t.Fatalf("refused repair changed bytes to %q, want %q", got, want)
			}
		})
	}
}

func TestScrubRepairKilledAtPublication(t *testing.T) {
	if boundary := os.Getenv("GREGALE_SCRUB_REPAIR_CRASH_BOUNDARY"); boundary != "" {
		checkpoint := func(phase string) error {
			if phase == boundary {
				_, _ = os.Stdout.WriteString("repair boundary reached\n")
				select {}
			}
			return nil
		}
		_, err := scrubRepair(t.Context(), os.Getenv("GREGALE_SCRUB_REPAIR_DATA_DIR"), os.Getenv("GREGALE_SCRUB_REPAIR_BACKUP_DIR"),
			os.Getenv("GREGALE_SCRUB_REPAIR_FINDING"), true, checkpoint)
		t.Fatal("child did not stop at the repair boundary", err)
	}
	for _, boundary := range []string{"ready", "published"} {
		t.Run(boundary, func(t *testing.T) {
			f := newScrubRepairFixture(t, "damaged!", false)
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			command := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestScrubRepairKilledAtPublication$")
			command.Env = append(os.Environ(),
				"GREGALE_SCRUB_REPAIR_CRASH_BOUNDARY="+boundary,
				"GREGALE_SCRUB_REPAIR_DATA_DIR="+f.dataDir,
				"GREGALE_SCRUB_REPAIR_BACKUP_DIR="+f.backupDir,
				"GREGALE_SCRUB_REPAIR_FINDING="+f.finding.ID)
			output, err := command.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			command.Stderr = os.Stderr
			if err = command.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				_ = command.Process.Kill()
				_ = command.Wait()
			}()
			if scanner := bufio.NewScanner(output); !scanner.Scan() || scanner.Text() != "repair boundary reached" {
				t.Fatal("repair child missed its boundary")
			}
			if err := command.Process.Kill(); err != nil {
				t.Fatal(err)
			}
			_ = command.Wait()
			wantBytes, wantStatus := "damaged!", "repaired"
			if boundary == "published" {
				wantBytes, wantStatus = "original", "already_healthy"
			}
			if got := string(readScrubRepairTestFile(t, f.blob)); got != wantBytes {
				t.Fatalf("interrupted repair exposed unexpected bytes %q, want %q", got, wantBytes)
			}
			s := &Store{root: f.dataDir}
			if finding, err := s.readScrubFinding(f.finding.ID); err != nil || finding.State != "detected" {
				t.Fatal("interrupted repair recorded premature success", finding, err)
			}
			report, err := ScrubRepair(t.Context(), f.dataDir, f.backupDir, f.finding.ID, true)
			if err != nil || report.Status != wantStatus || string(readScrubRepairTestFile(t, f.blob)) != "original" {
				t.Fatal(report, err)
			}
			if finding, err := s.readScrubFinding(f.finding.ID); err != nil || finding.State != "verified" {
				t.Fatal("retry did not record verification", finding, err)
			}
		})
	}
}
