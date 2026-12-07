package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func TestDebugIncidentMergeFollowUpTransitions(t *testing.T) {
	output, err := newDebugBundleOutput("", filepath.Join(t.TempDir(), "incident"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.close()
	bundle, err := json.Marshal(debugIncidentBundle{
		SchemaVersion: debugIncidentBundleSchema, AppSlug: "checkout",
		GeneratedAt: time.Now().UTC().Format(time.RFC3339Nano),
		Request:     api.DebugTelemetryRequestItem{RequestID: "retained-request"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := output.save(bundle); err != nil {
		t.Fatal(err)
	}
	incident := debugVerificationIncidentDigest(bundle)
	save := func(dir *debugIncidentDirectory, note debugIncidentNote) debugIncidentNoteReceipt {
		t.Helper()
		note.SchemaVersion, note.IncidentSHA256 = debugIncidentNoteSchema, incident
		saved, err := dir.appendNote(note)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	archive := func(dir *debugIncidentDirectory) debugIncidentArchive {
		t.Helper()
		saved, err := dir.readIncidentArchive()
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	clone := func(dir *debugIncidentDirectory) *debugIncidentDirectory {
		t.Helper()
		path := filepath.Join(t.TempDir(), "incident")
		if err := archive(dir).restore(path); err != nil {
			t.Fatal(err)
		}
		copy, err := openDebugIncidentDirectory(path, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = copy.root.Close() })
		return copy
	}

	step := save(output.dir, debugIncidentNote{Kind: "next_step", Text: "Check the checkout timeout"})
	peer := clone(output.dir)
	local := save(output.dir, debugIncidentNote{Kind: "test_result", Completes: step.NoteID, Text: "The timeout stopped"})
	t.Run("comparison accounts for a local follow-up completion", func(t *testing.T) {
		returnedArchive := archive(peer)
		returned, err := returnedArchive.handoff()
		if err != nil {
			t.Fatal(err)
		}
		comparison, err := compareDebugIncidentDirectory(output.dir.path, "returned.json", returnedArchive, returned, nil)
		if err != nil {
			t.Fatal(err)
		}
		if !comparison.SameCapture || comparison.FirstDifference != nil || comparison.Next.Kind != "up_to_date" ||
			comparison.Next.Summary != "The incident directory is up to date with the archive's mergeable changes." {
			t.Fatalf("comparison reported full sync while the archive still had the follow-up open: %+v", comparison)
		}
	})
	remote := save(peer, debugIncidentNote{Kind: "test_result", Completes: step.NoteID, Text: "The timeout still occurs"})
	divergent := archive(peer)
	for _, dryRun := range []bool{true, false} {
		plan, _, err := output.dir.mergeIncidentReports("returned.json", divergent.Files, dryRun, "")
		if err != nil || len(plan.WouldAdd) != 0 || len(plan.Conflicts) != 1 || plan.Conflicts[0].Code != "follow_up_conflict" ||
			plan.Conflicts[0].Artifact != filepath.Base(remote.SavedArtifact) {
			t.Fatalf("merge accepted competing completions (dry run %t): %+v, %v", dryRun, plan, err)
		}
	}
	if _, err := output.dir.root.Stat(filepath.Base(remote.SavedArtifact)); !os.IsNotExist(err) {
		t.Fatalf("conflicting completion was published: %v", err)
	}

	peer = clone(output.dir)
	save(peer, debugIncidentNote{Kind: "reopen", Reopens: local.NoteID, Text: "New timeouts appeared"})
	next := save(peer, debugIncidentNote{Kind: "test_result", Completes: step.NoteID, Text: "New timeouts stopped"})
	plan, _, err := output.dir.mergeIncidentReports("returned.json", archive(peer).Files, false, "")
	if err != nil || len(plan.Conflicts) != 0 || len(plan.WouldAdd) != 2 {
		t.Fatalf("merge rejected an extension of shared history: %+v, %v", plan, err)
	}
	if _, err := output.dir.root.Stat(filepath.Base(next.SavedArtifact)); err != nil {
		t.Fatalf("new completion was not published: %v", err)
	}

	future := time.Now().UTC().Add(time.Hour)
	futureStep, err := json.Marshal(debugIncidentNote{
		Kind: "next_step", Text: "Review the proxy timeout", SchemaVersion: debugIncidentNoteSchema,
		IncidentSHA256: incident, RecordedAt: future.Add(-time.Minute),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := writeNewDebugArtifact(output.dir.root, debugIncidentArtifactName(debugIncidentNotePrefix), futureStep); err != nil {
		t.Fatal(err)
	}
	skewedStepID := debugVerificationIncidentDigest(futureStep)
	t.Run("progress follows an opening recorded on a faster clock", func(t *testing.T) {
		work := clone(output.dir)
		progress := save(work, debugIncidentNote{Kind: "test_result", ForFollowUp: skewedStepID, Text: "Ran the proxy check"})
		handoff, err := archive(work).handoff()
		if err != nil {
			t.Fatal(err)
		}
		rows := debugFollowUpArchiveRows(handoff, debugFollowUpActivityWindow{Since: &progress.RecordedAt}, "shift.incident.json")
		if len(rows) != 1 || rows[0].Status != "open" || rows[0].EventCount != 2 || rows[0].LatestEvent.NoteID != progress.NoteID {
			t.Fatalf("expected progress after its opening: %+v", rows)
		}
	})
	futureCompletion, err := json.Marshal(debugIncidentNote{
		Kind: "test_result", Text: "Proxy responding", Completes: skewedStepID,
		SchemaVersion: debugIncidentNoteSchema, IncidentSHA256: incident, RecordedAt: future,
	})
	if err != nil {
		t.Fatal(err)
	}
	futureName := debugIncidentArtifactName(debugIncidentNotePrefix)
	if err := writeNewDebugArtifact(output.dir.root, futureName, futureCompletion); err != nil {
		t.Fatal(err)
	}
	peer = clone(output.dir)
	firstID := debugVerificationIncidentDigest(futureCompletion)
	reopened := save(peer, debugIncidentNote{Kind: "reopen", Reopens: firstID, Text: "New proxy timeouts appeared"})
	reopenedHandoff, err := archive(peer).handoff()
	if err != nil {
		t.Fatal(err)
	}
	rows := debugFollowUpArchiveRows(reopenedHandoff, debugFollowUpActivityWindow{Since: &reopened.RecordedAt}, "shift.incident.json")
	if len(rows) != 1 || rows[0].Status != "open" || rows[0].EventCount != 3 || rows[0].LatestEvent.NoteID != reopened.NoteID {
		t.Fatalf("shift summary reported the retired completion as the latest update: %+v", rows)
	}
	legacyRows := slices.Clone(rows)
	legacyRows[0].LatestEvent.NoteID = firstID
	if !debugFollowUpPackageRowsMatch(legacyRows, rows) {
		t.Fatal("a handoff exported in recording-time order should still open")
	}
	legacyRows[0].LatestEvent.NoteID = skewedStepID
	if debugFollowUpPackageRowsMatch(legacyRows, rows) {
		t.Fatal("a manifest should only match the causal or legacy latest event")
	}
	completed := save(peer, debugIncidentNote{Kind: "test_result", Completes: skewedStepID, Text: "New proxy timeouts stopped"})
	if !reopened.transitionTime().After(future) || !completed.transitionTime().After(reopened.transitionTime()) {
		t.Fatalf("handoff transitions did not follow their predecessors: reopened=%s completed=%s", reopened.transitionTime(), completed.transitionTime())
	}
	until := time.Now().UTC().Add(time.Second)
	if !reopened.RecordedAt.Before(until) || !completed.RecordedAt.Before(until) {
		t.Fatalf("causal order changed the local recording time: reopened=%s completed=%s", reopened.RecordedAt, completed.RecordedAt)
	}
	if plan, _, err := output.dir.mergeIncidentReports("returned.json", archive(peer).Files, false, ""); err != nil || len(plan.Conflicts) != 0 {
		t.Fatalf("merge rejected a continuation from a slower clock: %+v, %v", plan, err)
	}
	original, err := output.dir.readBundleReview(debugIncidentBundleName)
	if err != nil {
		t.Fatal(err)
	}
	notes, err := output.dir.readNotes(original)
	if err != nil {
		t.Fatal(err)
	}
	state := debugFollowUpStates(notes)[skewedStepID]
	if !state.completed() || state.completion.NoteID != completed.NoteID {
		t.Fatalf("merged completion did not close the follow-up: %+v", state)
	}
	shiftArchive := archive(output.dir)
	handoff, err := shiftArchive.handoff()
	if err != nil {
		t.Fatal(err)
	}
	shift := debugFollowUpArchiveRows(handoff, debugFollowUpActivityWindow{
		Since: &reopened.RecordedAt, Until: &until,
	}, "shift.incident.json")
	if len(shift) != 1 || shift[0].Status != "completed" || shift[0].EventCount != 2 ||
		shift[0].LatestEvent.FollowUpNoteID != skewedStepID {
		t.Fatalf("shift export lost the local reopening or completion: %+v", shift)
	}
	archivePath := filepath.Join(t.TempDir(), "shift.incident.json")
	if err := shiftArchive.write(archivePath); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, restore := swapIO(t)
	defer restore()
	code := Run([]string{"--json", "debug", "handoff", "--archive", archivePath, "--follow-up", skewedStepID, "--until", until.Format(time.RFC3339Nano)})
	var review debugFollowUpReview
	if err := json.Unmarshal(stdout.Bytes(), &review); code != 0 || err != nil || review.FollowUp.NoteID != skewedStepID ||
		review.Status != "completed" || len(review.Results) != 2 || len(review.Actions) != 0 ||
		review.Results[0].NoteID != completed.NoteID || review.Results[1].NoteID != reopened.NoteID {
		t.Fatalf("historical review lost the skewed opening or changed the shift results: exit=%d decode=%v stdout=%s stderr=%s", code, err, stdout, stderr())
	}
	// Earlier archives can already contain a continuation timestamped before
	// the completion it replaced. The reopening still retires its exact target.
	for i := range notes {
		if notes[i].NoteID == firstID {
			notes[i].RecordedAt = future.Add(time.Hour)
		}
	}
	slices.SortStableFunc(notes, func(a, b debugHandoffNote) int { return b.RecordedAt.Compare(a.RecordedAt) })
	state = debugFollowUpStates(notes)[skewedStepID]
	if !state.completed() || state.completion.NoteID != completed.NoteID {
		t.Fatalf("an older clock-skewed archive did not resolve the completion: %+v", state)
	}
}

func testDebugIncidentMergeCompletedBaseline(t *testing.T, archivePath string, completed debugIncidentArchive, handoff debugHandoffReport, out, stderr *bytes.Buffer) {
	t.Helper()
	root := t.TempDir()
	pendingPath := filepath.Join(root, "pending incident")
	var original, baseline debugIncidentArchiveFile
	for _, file := range completed.Files {
		switch file.Name {
		case debugIncidentBundleName:
			original = file
		case debugIncidentResumedBaseline:
			baseline = file
		}
	}
	if original.Name == "" || baseline.Name == "" {
		t.Fatal("expected the completed archive to contain the original and resumed baseline")
	}
	pending := debugIncidentArchive{SchemaVersion: debugIncidentArchiveSchema, Files: []debugIncidentArchiveFile{original}}
	pendingArchive := filepath.Join(root, "pending incident.json")
	if err := pending.write(pendingArchive); err != nil {
		t.Fatal(err)
	}
	runJSON := func(args []string, into any) {
		t.Helper()
		out.Reset()
		stderr.Reset()
		code := Run(append([]string{"--json", "debug"}, args...))
		if err := json.Unmarshal(out.Bytes(), into); err != nil || code != 0 {
			t.Fatalf("debug %v exit=%d decode=%v stdout=%s stderr=%s", args, code, err, out, stderr)
		}
	}
	var status debugIncidentStatus
	statusArgs := []string{"status", "--incident-dir", pendingPath}
	var imported debugIncidentTransfer
	runJSON([]string{"incidents", "import", pendingArchive, "--incident-dir", pendingPath}, &imported)
	runJSON(statusArgs, &status)
	if status.State != "capture_pending" || status.Next.Kind != "resume_capture" ||
		!reflect.DeepEqual(imported.IncidentStatus, &status) {
		t.Fatalf("import should show a pending capture and its next command: got %+v want %+v", imported.IncidentStatus, status)
	}
	var receipt debugIncidentMergeReceipt
	merge := []string{"incidents", "merge", archivePath, "--incident-dir", pendingPath}
	before, err := os.Stat(pendingPath)
	if err != nil {
		t.Fatal(err)
	}
	var preview debugIncidentMergePreview
	runJSON(append(merge, "--dry-run"), &preview)
	if preview.SchemaVersion != debugIncidentMergePreviewSchema || preview.IncidentDir != pendingPath || !preview.WouldAddBaseline ||
		len(preview.WouldAdd) != 1 || len(preview.Skipped) != 0 || len(preview.Conflicts) != 0 {
		t.Fatalf("expected preview of the completed baseline and its verification: %+v", preview)
	}
	var comparison debugIncidentComparison
	compare := []string{"incidents", "compare", "--incident-dir", pendingPath, "--archive", archivePath}
	runJSON(compare, &comparison)
	if !reflect.DeepEqual(comparison.MergePlan, preview) {
		t.Fatalf("comparison plan differs from the completed baseline preview: got %+v want %+v", comparison.MergePlan, preview)
	}
	var autoComparison debugIncidentComparison
	runJSON([]string{"incidents", "compare", "--root", pendingPath, "--archive", archivePath}, &autoComparison)
	if autoComparison.Selection == nil || autoComparison.Selection.Status != "matched" ||
		autoComparison.Selection.OriginalCaptureFingerprint != original.SHA256 ||
		autoComparison.SameCapture || !reflect.DeepEqual(autoComparison.MergePlan, preview) {
		t.Fatalf("expected to match the original capture even when the archive has a completed baseline: %s", out)
	}
	out.Reset()
	stderr.Reset()
	if code := Run(append([]string{"debug"}, compare...)); code != 0 || stderr.Len() != 0 ||
		!strings.Contains(out.String(), "Completed baseline eligible to add  yes") {
		t.Fatalf("comparison should show the planned baseline: exit=%d stdout=%s stderr=%s", code, out, stderr)
	}
	if after, err := os.Stat(pendingPath); err != nil || !after.ModTime().Equal(before.ModTime()) {
		t.Fatalf("preview or comparison wrote to the pending incident directory: %v", err)
	}
	if entries, err := os.ReadDir(pendingPath); err != nil || len(entries) != 1 || entries[0].Name() != debugIncidentBundleName {
		t.Fatalf("preview should leave only the original capture: %v %v", entries, err)
	}
	runJSON(merge, &receipt)
	if !receipt.BaselineAdded || !reflect.DeepEqual(receipt.Added, preview.WouldAdd) || len(receipt.Skipped) != 0 {
		t.Fatalf("expected to adopt the completed baseline and its verification: %+v", receipt)
	}
	status = debugIncidentStatus{}
	runJSON(statusArgs, &status)
	if status.Verdict != "recovered" || !status.RecordedAt.Equal(handoff.Latest.CheckedAt) {
		t.Fatalf("destination did not recover its saved verdict: %+v", status)
	}
	var merged debugHandoffReport
	runJSON([]string{"handoff", "--incident-dir", pendingPath}, &merged)
	if !reflect.DeepEqual(handoff, merged) {
		t.Fatalf("adopted baseline produced a different handoff: %s", out)
	}
	receipt = debugIncidentMergeReceipt{}
	runJSON(merge, &receipt)
	if receipt.BaselineAdded || len(receipt.Added) != 0 || len(receipt.Skipped) != 1 {
		t.Fatalf("retry should find the same baseline and report: %+v", receipt)
	}
	runJSON(append(merge, "--dry-run"), &preview)
	if preview.WouldAddBaseline || len(preview.WouldAdd) != 0 || !reflect.DeepEqual(preview.Skipped, receipt.Skipped) {
		t.Fatalf("repeat preview should show the same duplicate: %+v", preview)
	}

	different := func(file debugIncidentArchiveFile) debugIncidentArchiveFile {
		file.Data = append(bytes.Clone(file.Data), '\n')
		file.SHA256 = debugVerificationIncidentDigest(file.Data)
		return file
	}
	expectConflict := func(files []debugIncidentArchiveFile, target, want string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "conflicting incident.json")
		conflict := debugIncidentArchive{SchemaVersion: debugIncidentArchiveSchema, Files: files}
		if err := conflict.write(path); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		stderr.Reset()
		if code := Run([]string{"debug", "incidents", "merge", path, "--incident-dir", target}); code != 1 ||
			out.Len() != 0 || !strings.Contains(stderr.String(), want) {
			t.Fatalf("expected merge conflict %q: exit=%d stdout=%s stderr=%s", want, code, out, stderr)
		}
		return path
	}
	otherBaseline := different(baseline)
	conflictPath := expectConflict([]debugIncidentArchiveFile{original, otherBaseline}, pendingPath, "completed baseline conflict")
	if !strings.Contains(stderr.String(), baseline.SHA256) || !strings.Contains(stderr.String(), otherBaseline.SHA256) {
		t.Fatalf("conflict must identify both baselines: %s", stderr)
	}
	previewArgs := []string{"debug", "incidents", "merge", conflictPath, "--incident-dir", pendingPath, "--dry-run"}
	out.Reset()
	stderr.Reset()
	if code := Run(previewArgs); code != 1 || stderr.Len() != 0 ||
		!strings.Contains(out.String(), "Destination captured ") || !strings.Contains(out.String(), "Archive captured ") ||
		!strings.Contains(out.String(), "observation ") || !strings.Contains(out.String(), "serving ") {
		t.Fatalf("expected baseline details in the conflict preview: exit=%d stdout=%s stderr=%s", code, out, stderr)
	}
	out.Reset()
	code := Run(append([]string{"--json"}, previewArgs...))
	preview = debugIncidentMergePreview{}
	if err := json.Unmarshal(out.Bytes(), &preview); err != nil || code != 1 || stderr.Len() != 0 || len(preview.Conflicts) != 1 {
		t.Fatalf("expected a structured baseline conflict: exit=%d decode=%v stdout=%s stderr=%s", code, err, out, stderr)
	}
	conflict := preview.Conflicts[0]
	if conflict.Code != "baseline_conflict" || conflict.Artifact != debugIncidentResumedBaseline ||
		conflict.Destination == nil || conflict.Archive == nil ||
		conflict.Destination.Fingerprint != baseline.SHA256 || conflict.Archive.Fingerprint != otherBaseline.SHA256 {
		t.Fatalf("expected matching fingerprints in preview: %+v", conflict)
	}
	for _, details := range []*debugIncidentBaselineDetails{conflict.Destination, conflict.Archive} {
		if !details.CapturedAt.Equal(handoff.Incident.CapturedAt) || details.Window == nil ||
			!reflect.DeepEqual(details.Window, handoff.Incident.Window) ||
			!reflect.DeepEqual(details.ServingReleases, handoff.Incident.ServingReleases) {
			t.Fatalf("expected recorded details for both baselines: %+v", details)
		}
	}
	if err := os.Mkdir(pendingPath+"-archive", 0o700); err != nil {
		t.Fatal(err)
	}
	suggested := pendingPath + "-archive-2"
	comparison = debugIncidentComparison{}
	compare = []string{"incidents", "compare", "--incident-dir", pendingPath, "--archive", conflictPath}
	runJSON(compare, &comparison)
	if !reflect.DeepEqual(comparison.MergePlan, preview) {
		t.Fatalf("comparison plan differs from the conflicted merge preview: got %+v want %+v", comparison.MergePlan, preview)
	}
	importCommand := " debug incidents import " + recoveryArgument(conflictPath) + " --incident-dir " + recoveryArgument(suggested)
	if comparison.SameCapture || comparison.Next.Kind != "import" || comparison.Next.Reason != "baseline_conflict" ||
		!strings.HasSuffix(comparison.Next.Command, importCommand) {
		t.Fatalf("comparison should suggest importing into an unused directory: %+v", comparison.Next)
	}
	out.Reset()
	stderr.Reset()
	if code := Run(append([]string{"debug"}, compare...)); code != 0 || stderr.Len() != 0 ||
		!strings.Contains(out.String(), fmt.Sprintf("completed baseline conflict for %q", conflict.Artifact)) ||
		!strings.Contains(out.String(), "Destination captured ") || !strings.Contains(out.String(), "Archive captured ") {
		t.Fatalf("comparison should show the conflicting artifact and baselines: exit=%d stdout=%s stderr=%s", code, out, stderr)
	}
	if _, err := os.Lstat(suggested); !os.IsNotExist(err) {
		t.Fatalf("comparison created the suggested directory: %v", err)
	}
	for _, file := range completed.Files {
		data, err := os.ReadFile(filepath.Join(pendingPath, file.Name))
		if err != nil || !bytes.Equal(data, file.Data) {
			t.Fatalf("merge changed archived bytes for %q: %v", file.Name, err)
		}
	}
	otherPath := filepath.Join(root, "another pending incident")
	if err := pending.restore(otherPath); err != nil {
		t.Fatal(err)
	}
	expectConflict([]debugIncidentArchiveFile{different(original), baseline}, otherPath, "different original capture fingerprints")
	if entries, err := os.ReadDir(otherPath); err != nil || len(entries) != 1 || entries[0].Name() != debugIncidentBundleName {
		t.Fatalf("a mismatched original changed the pending incident: %v %v", entries, err)
	}
}

func TestCmdDebugIncidentsMergeRejectsConflicts(t *testing.T) {
	root := t.TempDir()
	captured := time.Now().UTC()
	base, err := json.Marshal(map[string]any{
		"schema_version": mcpmanagement.ScopedIncidentBundleSchema, "generated_at": captured,
		"app": "checkout", "app_id": "app-one", "scope": "staging", "status": "partial",
	})
	if err != nil {
		t.Fatal(err)
	}
	artifact := func(name string, data []byte) debugIncidentArchiveFile {
		return debugIncidentArchiveFile{Name: name, Data: data, SHA256: debugVerificationIncidentDigest(data)}
	}
	report := func(name, summary, captureFingerprint string) debugIncidentArchiveFile {
		t.Helper()
		fixture := debugVerificationReport{
			RecoveryVerification: &mcpmanagement.RecoveryVerification{
				SchemaVersion: mcpmanagement.RecoveryVerificationSchema, App: "checkout", AppID: "app-one", Scope: "staging",
				CheckedAt: captured.Add(time.Minute), Verdict: "recovered", Reason: "http_5xx_below_threshold", Summary: summary,
			},
			IncidentSHA256: captureFingerprint,
		}
		fixture.Baseline.ErrorRatePct = new(20.0)
		data, err := json.Marshal(fixture)
		if err != nil {
			t.Fatal(err)
		}
		return artifact(name, data)
	}
	bundle := artifact(debugIncidentBundleName, base)
	other := artifact(debugIncidentBundleName, append(bytes.Clone(base), '\n'))
	existing := report("verification-already-saved.json", "Original verdict.", bundle.SHA256)
	t.Setenv("FAAS_API", "http://127.0.0.1:1")
	t.Setenv("FAAS_TOKEN", "")
	var out, stderr bytes.Buffer
	oldOut, oldErr := osStdout, osStderr
	osStdout, osStderr = &out, &stderr
	t.Cleanup(func() { osStdout, osStderr = oldOut, oldErr })

	for _, tc := range []struct {
		name  string
		files []debugIncidentArchiveFile
		want  string
		code  string
		add   int
	}{
		{"filename conflict", []debugIncidentArchiveFile{
			bundle, report("verification-fresh.json", "A new check.", bundle.SHA256),
			report(existing.Name, "Conflicting verdict.", bundle.SHA256),
		}, "already exists with different contents", "filename_conflict", 1},
		{"capture missing", []debugIncidentArchiveFile{
			other, report("verification-foreign.json", "A check for the other capture.", other.SHA256),
		}, "needs an exact matching capture fingerprint", "missing_capture", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := filepath.Join(root, tc.name)
			initial := debugIncidentArchive{SchemaVersion: debugIncidentArchiveSchema, Files: []debugIncidentArchiveFile{bundle, existing}}
			if err := initial.restore(target); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, tc.name+".json")
			archive := debugIncidentArchive{SchemaVersion: debugIncidentArchiveSchema, Files: tc.files}
			if err := archive.write(path); err != nil {
				t.Fatal(err)
			}
			args := []string{"debug", "incidents", "merge", path, "--incident-dir", target}
			out.Reset()
			stderr.Reset()
			code := Run(append(append([]string{"--json"}, args...), "--dry-run"))
			var preview debugIncidentMergePreview
			if err := json.Unmarshal(out.Bytes(), &preview); err != nil || code != 1 || stderr.Len() != 0 ||
				len(preview.Conflicts) != 1 || preview.Conflicts[0].Code != tc.code || len(preview.WouldAdd) != tc.add {
				t.Fatalf("expected an actionable preview: exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			out.Reset()
			stderr.Reset()
			if code := Run(args); code != 1 ||
				out.Len() != 0 || !strings.Contains(stderr.String(), tc.want) {
				t.Fatalf("merge must stop before writing: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
			}
			if entries, err := os.ReadDir(target); err != nil || len(entries) != 2 {
				t.Fatalf("merge changed the destination: %v %v", entries, err)
			}
			if data, err := os.ReadFile(filepath.Join(target, existing.Name)); err != nil || !bytes.Equal(data, existing.Data) {
				t.Fatalf("merge changed a saved report: %v", err)
			}
		})
	}
	t.Run("guard the reviewed input bytes", func(t *testing.T) {
		target := filepath.Join(root, "reviewed incident")
		local := debugIncidentArchive{SchemaVersion: debugIncidentArchiveSchema, Files: []debugIncidentArchiveFile{bundle, existing}}
		if err := local.restore(target); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, "reviewed archive.json")
		const additions = "verification-next.json"
		incoming := debugIncidentArchive{
			SchemaVersion: debugIncidentArchiveSchema,
			Files:         []debugIncidentArchiveFile{bundle, report(additions, "Reviewed verdict.", bundle.SHA256)},
		}
		if err := incoming.write(path); err != nil {
			t.Fatal(err)
		}
		args := []string{"debug", "incidents", "merge", path, "--incident-dir", target}
		run := func(flags ...string) int {
			out.Reset()
			stderr.Reset()
			return Run(append(append([]string{"--json"}, args...), flags...))
		}
		readPlan := func(exit int, flags ...string) debugIncidentMergePreview {
			t.Helper()
			code := run(flags...)
			var plan debugIncidentMergePreview
			if err := json.Unmarshal(out.Bytes(), &plan); err != nil || code != exit || stderr.Len() != 0 ||
				len(plan.Fingerprint) != 64 || !slices.Equal(plan.WouldAdd, []string{additions}) || len(plan.Conflicts) != 0 ||
				!strings.HasSuffix(plan.Command, " --incident-dir "+recoveryArgument(target)+" --expect-plan "+plan.Fingerprint) {
				t.Fatalf("merge plan exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
			}
			if _, err := os.Lstat(filepath.Join(target, additions)); !os.IsNotExist(err) {
				t.Fatalf("a preview or stale merge wrote an artifact: %v", err)
			}
			return plan
		}
		approved := readPlan(0, "--dry-run")
		if twice := readPlan(0, "--dry-run"); twice.Fingerprint != approved.Fingerprint {
			t.Fatalf("unchanged merge plan produced a different fingerprint: %+v", twice)
		}
		incoming.Files[1] = report(additions, "Updated incoming verdict.", bundle.SHA256)
		replacement := filepath.Join(root, "replacement archive.json")
		if err := incoming.write(replacement); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(replacement, path); err != nil {
			t.Fatal(err)
		}
		changedArchive := readPlan(1, "--expect-plan", approved.Fingerprint)
		if changedArchive.Outcome != "stale_plan" || changedArchive.Fingerprint == approved.Fingerprint {
			t.Fatalf("incoming bytes changed under the same filename: %+v", changedArchive)
		}
		saved := report(existing.Name, "Updated local verdict.", bundle.SHA256)
		if err := os.WriteFile(filepath.Join(target, saved.Name), saved.Data, 0o600); err != nil {
			t.Fatal(err)
		}
		changedLocal := readPlan(1, "--expect-plan", changedArchive.Fingerprint)
		if changedLocal.Outcome != "stale_plan" || changedLocal.Fingerprint == changedArchive.Fingerprint {
			t.Fatalf("saved bytes changed under the same filename: %+v", changedLocal)
		}
		out.Reset()
		stderr.Reset()
		if code := Run(append(args, "--expect-plan", changedArchive.Fingerprint)); code != 1 ||
			!strings.Contains(out.String(), "The saved merge plan changed") ||
			!strings.Contains(out.String(), "--expect-plan "+changedLocal.Fingerprint) {
			t.Fatalf("stale plan text exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}
		out.Reset()
		stderr.Reset()
		if code := Run(append(args, "--expect-plan", "")); code != 1 || out.Len() != 0 ||
			!strings.Contains(stderr.String(), "--expect-plan requires a 64-character hexadecimal fingerprint") {
			t.Fatalf("empty expected plan must not disable the guard: exit=%d stdout=%s stderr=%s", code, &out, &stderr)
		}
		code := run("--expect-plan", strings.ToUpper(changedLocal.Fingerprint))
		var receipt debugIncidentMergeReceipt
		if err := json.Unmarshal(out.Bytes(), &receipt); err != nil || code != 0 || !slices.Equal(receipt.Added, []string{additions}) {
			t.Fatalf("apply refreshed plan exit=%d decode=%v stdout=%s stderr=%s", code, err, &out, &stderr)
		}
		for _, file := range []debugIncidentArchiveFile{saved, incoming.Files[1]} {
			if data, err := os.ReadFile(filepath.Join(target, file.Name)); err != nil || !bytes.Equal(data, file.Data) {
				t.Fatalf("guarded merge lost the reviewed bytes for %q: %v", file.Name, err)
			}
		}
	})
}

func TestDebugIncidentArtifactPublicationRollsBack(t *testing.T) {
	path := t.TempDir()
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	const existing = "verification-existing.json"
	original := []byte("original")
	if err := writeNewDebugArtifact(root, existing, original); err != nil {
		t.Fatal(err)
	}
	err = publishDebugIncidentArtifacts(root, []debugIncidentArchiveFile{
		{Name: debugIncidentResumedBaseline, Data: []byte("baseline")},
		{Name: "verification-new.json", Data: []byte("new")},
		{Name: existing, Data: []byte("collision")},
	})
	if err == nil || !strings.Contains(err.Error(), existing) {
		t.Fatalf("publication should report the unexpected collision: %v", err)
	}
	if entries, err := os.ReadDir(path); err != nil || len(entries) != 1 || entries[0].Name() != existing {
		t.Fatalf("publication left a partial merge: %v %v", entries, err)
	}
	if data, err := os.ReadFile(filepath.Join(path, existing)); err != nil || !bytes.Equal(data, original) {
		t.Fatalf("publication changed an existing report: %v", err)
	}
}
