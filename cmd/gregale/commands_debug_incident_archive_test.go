package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func testDebugIncidentArchiveRoundTrip(t *testing.T, source string, handoff debugHandoffReport, out, stderr *bytes.Buffer) {
	t.Helper()
	scratch := t.TempDir()
	archivePath := filepath.Join(scratch, "checkout incident.json")
	restored := filepath.Join(scratch, "checkout restored")
	runJSON := func(args []string, into any) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		code := Run(append([]string{"--json", "debug"}, args...))
		if err := json.Unmarshal(out.Bytes(), into); err != nil || code != 0 {
			t.Fatalf("debug %v exit=%d decode=%v stdout=%s stderr=%s", args, code, err, out, stderr)
		}
	}
	export := []string{"incidents", "export", "--latest", "--output", archivePath}
	var exported debugIncidentTransfer
	runJSON(export, &exported)
	if exported.SchemaVersion != debugIncidentTransferSchema || exported.Action != "exported" ||
		exported.IncidentDir != source || exported.Archive != archivePath || exported.App != "checkout" ||
		exported.Scope != "staging" || exported.FileCount != 3 || exported.IncidentStatus != nil || exported.IncidentStatusError != "" {
		t.Fatalf("unexpected export receipt: %+v", exported)
	}
	archiveBytes, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(archivePath); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("archive should be private: %v %v", info, err)
	}
	review := []string{"handoff", "--archive", archivePath}
	var archiveHandoff debugHandoffReport
	runJSON(review, &archiveHandoff)
	if !reflect.DeepEqual(handoff, archiveHandoff) {
		t.Fatalf("archive handoff differs from the original: %s", out)
	}
	out.Reset()
	if code := Run([]string{"debug", "handoff", "--incident-dir", source}); code != 0 {
		t.Fatalf("directory handoff exit=%d stderr=%s", code, stderr)
	}
	markdown := out.String()
	out.Reset()
	if code := Run(append([]string{"debug"}, review...)); code != 0 || out.String() != markdown {
		t.Fatalf("archive Markdown handoff differs from the original: exit=%d stdout=%s stderr=%s", code, out, stderr)
	}
	if entries, err := os.ReadDir(scratch); err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(archivePath) {
		t.Fatalf("review should leave only the original archive: %v %v", entries, err)
	}
	var imported debugIncidentTransfer
	importArgs := []string{"incidents", "import", archivePath, "--incident-dir", restored}
	runJSON(importArgs, &imported)
	if imported.Action != "imported" || imported.IncidentDir != restored || imported.Archive != archivePath ||
		imported.App != exported.App || imported.Scope != exported.Scope || imported.FileCount != exported.FileCount {
		t.Fatalf("unexpected import receipt: %+v", imported)
	}
	if info, err := os.Stat(restored); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("restored directory should be private: %v %v", info, err)
	}
	var archive debugIncidentArchive
	if err := json.Unmarshal(archiveBytes, &archive); err != nil {
		t.Fatal(err)
	}
	testDebugIncidentMergeCompletedBaseline(t, archivePath, archive, handoff, out, stderr)
	for _, file := range archive.Files {
		before, err := os.ReadFile(filepath.Join(source, file.Name))
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(restored, file.Name)
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatalf("artifact %q did not round trip byte for byte: %v", file.Name, err)
		}
		if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("restored artifact %q should be private: %v %v", file.Name, info, err)
		}
	}

	var status debugIncidentStatus
	runJSON([]string{"status", "--incident-dir", restored}, &status)
	if status.App != handoff.Incident.App || status.Scope != handoff.Incident.Scope ||
		status.Verdict != handoff.Latest.Verdict || !status.RecordedAt.Equal(handoff.Latest.CheckedAt) {
		t.Fatalf("restored incident has an unexpected saved status: %+v", status)
	}
	if !reflect.DeepEqual(imported.IncidentStatus, &status) || imported.IncidentStatusError != "" {
		t.Fatalf("imported incident status differs from debug status: got %+v want %+v", imported.IncidentStatus, status)
	}
	var investigation debugInvestigateReceipt
	runJSON([]string{"investigate", "--incident-dir", restored, "--offline"}, &investigation)
	if investigation.Result.Status != "saved_only" || !reflect.DeepEqual(investigation.Result.SavedEvidence, handoff.SavedEvidence) {
		t.Fatalf("restored incident has different evidence: %+v", investigation.Result)
	}
	var restoredHandoff debugHandoffReport
	runJSON([]string{"handoff", "--incident-dir", restored}, &restoredHandoff)
	if !reflect.DeepEqual(handoff, restoredHandoff) {
		t.Fatalf("restored handoff differs from the original: %s", out)
	}

	for _, args := range [][]string{export, importArgs} {
		out.Reset()
		stderr.Reset()
		if code := Run(append([]string{"debug"}, args...)); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), "file exists") {
			t.Fatalf("debug %v must preserve the existing destination: exit=%d stdout=%s stderr=%s", args, code, out, stderr)
		}
	}
	if data, err := os.ReadFile(archivePath); err != nil || !bytes.Equal(data, archiveBytes) {
		t.Fatalf("export retry changed the archive: %v", err)
	}
	runJSON([]string{"handoff", "--incident-dir", restored}, &restoredHandoff)
	if !reflect.DeepEqual(handoff, restoredHandoff) {
		t.Fatalf("import retry changed the restored incident: %s", out)
	}

	peer, err := openDebugIncidentDirectory(restored, false)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.root.Close()
	names, err := peer.reportNames()
	if err != nil || len(names) != 1 {
		t.Fatalf("expected one report in the peer's incident: %v %v", names, err)
	}
	originalName := names[0]
	followup, err := peer.readReport(originalName)
	if err != nil {
		t.Fatal(err)
	}
	followup.CheckedAt = followup.CheckedAt.Add(time.Minute)
	followup.Summary = "The teammate confirmed recovery."
	followup.Latency.Current.P95MS = 90
	followup.Latency.Current.WindowStart = followup.Latency.Current.WindowStart.Add(time.Minute)
	followup.Latency.Current.WindowEnd = followup.Latency.Current.WindowEnd.Add(time.Minute)
	followupPath, err := peer.appendReport(followup)
	if err != nil {
		t.Fatal(err)
	}
	const copyName = "verification-copy.json"
	original, err := os.ReadFile(filepath.Join(restored, originalName))
	if err != nil {
		t.Fatal(err)
	}
	if err := writeNewDebugArtifact(peer.root, copyName, original); err != nil {
		t.Fatal(err)
	}
	returnedArchive := filepath.Join(scratch, "checkout updated.incident.json")
	runJSON([]string{"incidents", "export", "--incident-dir", restored, "--output", returnedArchive}, &exported)

	compare := []string{"incidents", "compare", "--incident-dir", source, "--archive", returnedArchive}
	mergeCommand := " debug incidents merge " + recoveryArgument(returnedArchive) + " --incident-dir " + recoveryArgument(source)
	beforeComparison, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	var comparison debugIncidentComparison
	runJSON(compare, &comparison)
	difference := comparison.FirstDifference
	if comparison.SchemaVersion != debugIncidentComparisonSchema || !comparison.SameCapture ||
		comparison.Directory.Path != source || comparison.Archive.Path != returnedArchive ||
		!comparison.Directory.BaselineReady || !comparison.Archive.BaselineReady ||
		comparison.Directory.VerificationChecks != 1 || comparison.Archive.VerificationChecks != 2 ||
		comparison.Directory.Latest == nil || comparison.Directory.Latest.Verdict != "recovered" ||
		comparison.Archive.Latest == nil || comparison.Archive.Latest.Summary != followup.Summary ||
		difference == nil || difference.Position != 2 || difference.Directory != nil || difference.Archive == nil ||
		difference.Archive.Fingerprint == "" || !difference.Archive.CheckedAt.Equal(followup.CheckedAt) ||
		!comparison.Comparable || comparison.Delta == nil || comparison.Delta.P95MS == nil || *comparison.Delta.P95MS != -20 ||
		comparison.Next.Kind != "merge" || comparison.Next.Reason != "merge_ready" ||
		len(comparison.MergePlan.Fingerprint) != 64 || comparison.Next.Command != comparison.MergePlan.Command ||
		!strings.HasSuffix(comparison.Next.Command, mergeCommand+" --expect-plan "+comparison.MergePlan.Fingerprint) {
		t.Fatalf("comparison should show the new check and p95 delta: %s", out)
	}
	out.Reset()
	stderr.Reset()
	if code := Run(append([]string{"debug"}, compare...)); code != 0 ||
		!strings.Contains(out.String(), "Both sides use the same saved capture.") ||
		!strings.Contains(out.String(), "First timeline difference at check 2") ||
		strings.Count(out.String(), "Latest verdict recovered") != 2 ||
		!strings.Contains(out.String(), "Archive p95 change  -20 ms") ||
		!strings.Contains(out.String(), "Completed baseline eligible to add  no") ||
		!strings.Contains(out.String(), "Reports eligible to add  1 · Duplicates to skip  2") ||
		!strings.Contains(out.String(), "Next  Apply the merge") || !strings.Contains(out.String(), mergeCommand) {
		t.Fatalf("unexpected comparison text: exit=%d stdout=%s stderr=%s", code, out, stderr)
	}
	if after, err := os.Stat(source); err != nil || !after.ModTime().Equal(beforeComparison.ModTime()) {
		t.Fatalf("comparison wrote to the incident directory: %v", err)
	}

	merge := []string{"incidents", "merge", returnedArchive, "--incident-dir", source}
	var preview debugIncidentMergePreview
	runJSON(append(merge, "--dry-run"), &preview)
	if !reflect.DeepEqual(comparison.MergePlan, preview) {
		t.Fatalf("comparison plan differs from the merge preview: got %+v want %+v", comparison.MergePlan, preview)
	}
	newName := filepath.Base(followupPath)
	var merged debugIncidentMergeReceipt
	runJSON(merge, &merged)
	if merged.SchemaVersion != debugIncidentMergeSchema || merged.Archive != returnedArchive || merged.IncidentDir != source ||
		merged.App != "checkout" || merged.Scope != "staging" || !slices.Equal(merged.Added, []string{newName}) ||
		!slices.Equal(merged.Skipped, []string{originalName, copyName}) {
		t.Fatalf("unexpected merge receipt: %+v", merged)
	}
	var combinedStatus debugIncidentStatus
	runJSON([]string{"status", "--incident-dir", source}, &combinedStatus)
	if !reflect.DeepEqual(merged.IncidentStatus, &combinedStatus) || merged.IncidentStatusError != "" ||
		!combinedStatus.RecordedAt.Equal(followup.CheckedAt) || combinedStatus.Next.Kind != "handoff" {
		t.Fatalf("merge receipt should show the latest saved status: got %+v want %+v", merged.IncidentStatus, combinedStatus)
	}
	for _, file := range archive.Files {
		data, err := os.ReadFile(filepath.Join(source, file.Name))
		if err != nil || !bytes.Equal(data, file.Data) {
			t.Fatalf("merge changed existing artifact %q: %v", file.Name, err)
		}
	}
	peerData, err := os.ReadFile(followupPath)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(source, newName)); err != nil || !bytes.Equal(data, peerData) {
		t.Fatalf("new report did not merge byte for byte: %v", err)
	}
	merged = debugIncidentMergeReceipt{}
	runJSON(merge, &merged)
	if merged.Added == nil || len(merged.Added) != 0 || len(merged.Skipped) != 3 ||
		!slices.Contains(merged.Skipped, newName) || !reflect.DeepEqual(merged.IncidentStatus, &combinedStatus) {
		t.Fatalf("retry should skip every report: %+v", merged)
	}
	olderArchive := []string{"incidents", "merge", archivePath, "--incident-dir", source}
	out.Reset()
	stderr.Reset()
	if code := Run(append([]string{"debug"}, olderArchive...)); code != 0 || stderr.Len() != 0 ||
		!strings.Contains(out.String(), "Added 0 verification reports") ||
		!strings.Contains(out.String(), followup.Summary) ||
		!strings.Contains(out.String(), "debug handoff --incident-dir "+recoveryArgument(source)) {
		t.Fatalf("merge should show the destination's latest status and next command: exit=%d stdout=%s stderr=%s", code, out, stderr)
	}
	var combined debugHandoffReport
	runJSON([]string{"handoff", "--latest"}, &combined)
	if len(combined.Timeline) != 2 || combined.Latest == nil ||
		!combined.Latest.CheckedAt.Equal(followup.CheckedAt) || combined.Latest.Summary != followup.Summary {
		t.Fatalf("handoff should show the combined timeline: %s", out)
	}
	comparison = debugIncidentComparison{}
	runJSON(compare, &comparison)
	if comparison.MergePlan.WouldAddBaseline || len(comparison.MergePlan.WouldAdd) != 0 ||
		len(comparison.MergePlan.Skipped) != 3 || len(comparison.MergePlan.Conflicts) != 0 {
		t.Fatalf("comparison should show that every report is already saved: %+v", comparison.MergePlan)
	}
	if comparison.FirstDifference != nil || comparison.Directory.VerificationChecks != 2 || comparison.Archive.VerificationChecks != 2 ||
		comparison.Next.Kind != "up_to_date" || comparison.Next.Command != "" || !strings.Contains(comparison.Next.Summary, "in sync") {
		t.Fatalf("byte-for-byte duplicate reports should count once: %s", out)
	}

	damaged := filepath.Join(scratch, "incident with damaged history")
	if err := archive.restore(damaged); err != nil {
		t.Fatal(err)
	}
	const invalidName = "verification-damaged.json"
	if err := os.WriteFile(filepath.Join(damaged, invalidName), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	merged = debugIncidentMergeReceipt{}
	runJSON([]string{"incidents", "merge", returnedArchive, "--incident-dir", damaged}, &merged)
	if merged.IncidentStatus != nil || !strings.Contains(merged.IncidentStatusError, invalidName) ||
		!slices.Equal(merged.Added, []string{newName}) {
		t.Fatalf("a status read error should preserve the successful merge receipt: %s", out)
	}
	if data, err := os.ReadFile(filepath.Join(damaged, newName)); err != nil || !bytes.Equal(data, peerData) {
		t.Fatalf("merge should preserve the added report after a status read error: %v", err)
	}
}

func TestCmdDebugIncidentsRejectsInvalidArchive(t *testing.T) {
	root := t.TempDir()
	captured := time.Now().UTC()
	bundle, err := json.Marshal(map[string]any{
		"schema_version": mcpmanagement.ScopedIncidentBundleSchema, "generated_at": captured,
		"app": "checkout", "scope": "staging", "status": "partial",
	})
	if err != nil {
		t.Fatal(err)
	}
	reportFixture := debugVerificationReport{
		RecoveryVerification: &mcpmanagement.RecoveryVerification{
			SchemaVersion: mcpmanagement.RecoveryVerificationSchema, App: "checkout", AppID: "app-one", Scope: "staging",
			CheckedAt: captured, Verdict: "recovered", Reason: "http_5xx_below_threshold", Summary: "A foreign report.",
		},
		IncidentSHA256: strings.Repeat("f", 64),
	}
	reportFixture.Baseline.ErrorRatePct = new(20.0)
	report, err := json.Marshal(reportFixture)
	if err != nil {
		t.Fatal(err)
	}
	bundleFile := debugIncidentArchiveFile{Name: debugIncidentBundleName, SHA256: debugVerificationIncidentDigest(bundle), Data: bundle}
	comparisonPath := filepath.Join(root, "existing incident")
	valid := debugIncidentArchive{SchemaVersion: debugIncidentArchiveSchema, Files: []debugIncidentArchiveFile{bundleFile}}
	if err := valid.restore(comparisonPath); err != nil {
		t.Fatal(err)
	}
	foreign := debugIncidentArchiveFile{Name: "verification-foreign.json", SHA256: debugVerificationIncidentDigest(report), Data: report}
	t.Setenv("FAAS_TOKEN", "")
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })
	for _, tc := range []struct {
		name  string
		files []debugIncidentArchiveFile
		want  string
	}{
		{"unsafe_name", []debugIncidentArchiveFile{{Name: "../outside.json", SHA256: bundleFile.SHA256, Data: bundle}}, "invalid incident artifact name"},
		{"duplicate_name", []debugIncidentArchiveFile{bundleFile, bundleFile}, "duplicate incident artifact"},
		{"modified_bundle", []debugIncidentArchiveFile{{Name: bundleFile.Name, SHA256: bundleFile.SHA256, Data: append(bytes.Clone(bundle), '\n')}}, "fingerprint mismatch"},
		{"foreign_report", []debugIncidentArchiveFile{bundleFile, foreign}, "incident fingerprint mismatch"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(root, tc.name+".json")
			archive := debugIncidentArchive{SchemaVersion: debugIncidentArchiveSchema, Files: tc.files}
			if err := archive.write(path); err != nil {
				t.Fatal(err)
			}
			target := filepath.Join(root, tc.name)
			for _, args := range [][]string{
				{"debug", "incidents", "import", path, "--incident-dir", target},
				{"debug", "handoff", "--archive", path},
				{"debug", "incidents", "compare", "--incident-dir", comparisonPath, "--archive", path},
			} {
				out.Reset()
				stderr.Reset()
				if code := Run(args); code != 1 || out.Len() != 0 || !strings.Contains(stderr.String(), tc.want) {
					t.Fatalf("debug %v exit=%d stdout=%s stderr=%s", args[1:], code, &out, &stderr)
				}
			}
			if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("invalid archive changed the destination: %v", err)
			}
		})
	}
}
