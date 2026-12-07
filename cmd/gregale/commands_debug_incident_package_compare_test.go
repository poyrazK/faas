package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestCmdDebugIncidentsComparePackage(t *testing.T) {
	root, source, local := t.TempDir(), t.TempDir(), t.TempDir()
	t.Chdir(root)
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "http://offline.example.invalid")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })

	file := func(name string, content any) debugIncidentArchiveFile {
		t.Helper()
		data, err := json.Marshal(content)
		if err != nil {
			t.Fatal(err)
		}
		return debugIncidentArchiveFile{Name: name, Data: data, SHA256: debugVerificationIncidentDigest(data)}
	}
	restore := func(archive debugIncidentArchive, path string) {
		t.Helper()
		if err := archive.restore(path); err != nil {
			t.Fatal(err)
		}
	}
	const noteName = debugIncidentNotePrefix + "test.json"
	statuses := []string{"up_to_date", "merge_available", "no_match", "multiple_matches", "conflict", "invalid_archive"}
	for i, status := range statuses {
		at := time.Date(2026, time.December, 3, 10, i, 0, 0, time.UTC)
		original := file(debugIncidentBundleName, map[string]any{
			"schema_version": mcpmanagement.ScopedIncidentBundleSchema, "generated_at": at,
			"app": "checkout", "scope": "staging", "status": "partial",
		})
		note := debugIncidentNote{
			SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: original.SHA256, RecordedAt: at,
			Kind: "next_step", Text: "Review request evidence",
		}
		archive := debugIncidentArchive{
			SchemaVersion: debugIncidentArchiveSchema,
			Files:         []debugIncidentArchiveFile{original, file(noteName, note)},
		}
		restore(archive, filepath.Join(source, fmt.Sprintf("incident-%02d", i)))
		path := filepath.Join(local, status)
		switch status {
		case "up_to_date":
			restore(archive, path)
		case "merge_available":
			archive.Files = archive.Files[:1]
			restore(archive, path)
		case "multiple_matches":
			restore(archive, path)
			restore(archive, path+"-copy")
		case "conflict":
			note.Text = "A different saved note"
			archive.Files[1] = file(noteName, note)
			restore(archive, path)
		}
	}
	packageName := "received handoff's copy"
	packagePath := filepath.Join(root, packageName)
	if code := Run([]string{"debug", "incidents", "--root", source, "--follow-ups", "--activity", "--summary", "--export", packagePath}); code != 0 {
		t.Fatalf("export exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	args := []string{"debug", "incidents", "compare", "--package", packageName}
	runJSON := func(search string, exit int) debugIncidentPackageComparison {
		t.Helper()
		out.Reset()
		stderr.Reset()
		code := Run(append(append([]string{"--json"}, args...), "--root", search))
		var report debugIncidentPackageComparison
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || code != exit || stderr.Len() != 0 ||
			report.SchemaVersion != debugIncidentPackageComparisonSchema || report.Package != packagePath ||
			report.Root != search || len(report.Archives) != len(statuses) {
			t.Fatalf("compare package exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		return report
	}
	for _, entry := range runJSON(t.TempDir(), 0).Archives {
		if entry.Status != "no_match" || entry.Next == nil || entry.Next.Kind != "import" {
			t.Fatalf("expected a usable import suggestion for each unmatched archive: %+v", entry)
		}
	}
	if err := os.Remove(filepath.Join(packagePath, "incident-006.incident.json")); err != nil {
		t.Fatal(err)
	}
	report := runJSON(local, 1)
	for i, entry := range report.Archives {
		if entry.Archive != fmt.Sprintf("incident-%03d.incident.json", i+1) || entry.Status != statuses[i] {
			t.Fatalf("unexpected per-archive status: %s", &out)
		}
	}
	merge, unmatched, ambiguous, conflict, invalid := report.Archives[1], report.Archives[2], report.Archives[3], report.Archives[4], report.Archives[5]
	match := filepath.Join(local, "merge_available")
	if merge.IncidentDir != match || merge.App != "checkout" || merge.Scope != "staging" ||
		merge.MergePlan == nil || !slices.Equal(merge.MergePlan.WouldAdd, []string{noteName}) || merge.Next == nil ||
		len(merge.MergePlan.Fingerprint) != 64 || merge.Next.Command != merge.MergePlan.Command ||
		!strings.HasSuffix(merge.Next.Command, " debug incidents merge "+recoveryArgument(merge.ArchivePath)+" --incident-dir "+recoveryArgument(match)+
			" --expect-plan "+merge.MergePlan.Fingerprint) {
		t.Fatalf("missing merge preview or exact action: %s", &out)
	}
	if unmatched.Next == nil || unmatched.Next.Kind != "import" ||
		!strings.Contains(unmatched.Next.Command, recoveryArgument(unmatched.ArchivePath)) ||
		ambiguous.Selection == nil || !slices.Equal(ambiguous.Selection.Candidates, []string{
		filepath.Join(local, "multiple_matches"), filepath.Join(local, "multiple_matches-copy"),
	}) || ambiguous.Next == nil || ambiguous.Next.Kind != "choose_incident" ||
		conflict.MergePlan == nil || len(conflict.MergePlan.Conflicts) != 1 ||
		conflict.MergePlan.Conflicts[0].Code != "filename_conflict" || conflict.Next == nil || conflict.Next.Kind != "import" ||
		invalid.Error == "" || invalid.Next != nil {
		t.Fatalf("missing import, candidate, conflict, or invalid archive details: %s", &out)
	}
	for _, path := range []string{filepath.Join(match, noteName), filepath.Join(local, "incident-003-archive")} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("comparison wrote to %q: %v", path, err)
		}
	}
	out.Reset()
	stderr.Reset()
	if code := Run(append(args, "--root", local)); code != 1 ||
		!strings.Contains(out.String(), noteName) || !strings.Contains(out.String(), "invalid archive") ||
		!strings.Contains(out.String(), "Candidate") || !strings.Contains(out.String(), "debug incidents merge") {
		t.Fatalf("terminal comparison exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
	out.Reset()
	stderr.Reset()
	if code := Run(append(args, "--archive", "")); code != 1 || out.Len() != 0 ||
		!strings.Contains(stderr.String(), "use --package DIR with an optional --root DIR") {
		t.Fatalf("conflicting comparison flags exit=%d stdout=%s stderr=%s", code, &out, &stderr)
	}
}
