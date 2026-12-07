package main

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

const debugIncidentMergeSchema = "gregale.debug.incident-merge/v1"
const debugIncidentMergePreviewSchema = "gregale.debug.incident-merge-preview/v1"
const debugIncidentMergePlanSchema = "gregale.debug.incident-merge-plan/v1"
const debugIncidentMergeStalePlan = "stale_plan"
const debugIncidentMergeExpectPlanHelp = "merge only if the reviewed plan fingerprint still matches"

type debugIncidentMergeTarget struct {
	Archive     string `json:"archive"`
	IncidentDir string `json:"incident_dir"`
	App         string `json:"app"`
	Scope       string `json:"scope,omitempty"`
}

type debugIncidentMergeReceipt struct {
	SchemaVersion string `json:"schema_version"`
	debugIncidentMergeTarget
	BaselineAdded bool     `json:"baseline_added,omitempty"`
	Added         []string `json:"added"`
	Skipped       []string `json:"skipped"`
	debugIncidentReceiptStatus
}

type debugIncidentMergePreview struct {
	SchemaVersion string `json:"schema_version"`
	debugIncidentMergeTarget
	WouldAddBaseline bool                         `json:"would_add_baseline"`
	WouldAdd         []string                     `json:"would_add"`
	Skipped          []string                     `json:"skipped"`
	Conflicts        []debugIncidentMergeConflict `json:"conflicts"`
	Fingerprint      string                       `json:"plan_fingerprint"`
	Command          string                       `json:"planned_command,omitempty"`
	Outcome          string                       `json:"outcome,omitempty"`
	sameArtifacts    bool
}

type debugIncidentMergeArtifactPin struct {
	Name   string
	SHA256 string
}

type debugIncidentMergeConflict struct {
	Code        string                        `json:"code"`
	Artifact    string                        `json:"artifact"`
	Message     string                        `json:"message"`
	Destination *debugIncidentBaselineDetails `json:"destination_baseline,omitempty"`
	Archive     *debugIncidentBaselineDetails `json:"archive_baseline,omitempty"`
}

type debugIncidentBaselineDetails struct {
	Fingerprint     string                   `json:"fingerprint"`
	CapturedAt      time.Time                `json:"captured_at"`
	Window          *debugBundleReviewWindow `json:"observation_window,omitempty"`
	ServingReleases []string                 `json:"serving_deployment_ids,omitempty"`
}

func (c debugIncidentMergeConflict) Error() string {
	if c.Destination == nil || c.Archive == nil {
		return c.Message
	}
	return fmt.Sprintf("%s\n    Destination %s\n    Archive %s", c.Message, c.Destination.summary(), c.Archive.summary())
}

func describeDebugIncidentBaseline(review debugBundleReview) *debugIncidentBaselineDetails {
	details := &debugIncidentBaselineDetails{
		Fingerprint: review.incidentDigest, CapturedAt: review.CapturedAt,
		Window: review.Window, ServingReleases: review.ServingReleases,
	}
	if details.Window == nil && review.baseline != nil {
		if latency := review.baseline.Latency; latency != nil {
			details.Window = &debugBundleReviewWindow{Start: latency.Regressed.WindowStart, End: latency.Regressed.WindowEnd}
		} else if observation := review.baseline.Baseline; observation.WindowSeconds > 0 && !observation.MetricsAsOf.IsZero() {
			end := observation.MetricsAsOf
			details.Window = &debugBundleReviewWindow{Start: end.Add(-time.Duration(observation.WindowSeconds) * time.Second), End: end}
		}
	}
	return details
}

func (b debugIncidentBaselineDetails) summary() string {
	parts := []string{"captured " + b.CapturedAt.Format(time.RFC3339Nano), "fingerprint " + b.Fingerprint}
	if b.Window != nil {
		parts = append(parts, "observation "+b.Window.Start.Format(time.RFC3339Nano)+" to "+b.Window.End.Format(time.RFC3339Nano))
	}
	if len(b.ServingReleases) > 0 {
		parts = append(parts, "serving "+strings.Join(b.ServingReleases, ", "))
	}
	return strings.Join(parts, " · ")
}

func cmdDebugIncidentMerge(args []string) int {
	fs := newFlagSet("debug incidents merge", flag.ContinueOnError)
	directory := fs.String("incident-dir", "", "existing private incident directory to update")
	dryRun := fs.Bool("dry-run", false, "preview the merge without writing saved artifacts")
	expectedPlan := fs.String("expect-plan", "", debugIncidentMergeExpectPlanHelp)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" || *directory == "" {
		return printErr("Invalid incident merge options", errors.New("pass an archive path and --incident-dir DIR"))
	}
	var expectedPlanSet bool
	fs.Visit(func(f *flag.Flag) { expectedPlanSet = expectedPlanSet || f.Name == "expect-plan" })
	if expectedPlanSet {
		fingerprint, err := normalizeDebugIncidentSHA256(*expectedPlan, "--expect-plan")
		if err != nil {
			return printErr("Invalid merge plan fingerprint", err)
		}
		*expectedPlan = fingerprint
	}
	input, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return printErr("Could not resolve the archive path", err)
	}
	path, err := filepath.Abs(*directory)
	if err != nil {
		return printErr("Could not resolve the incident directory", err)
	}
	archive, err := readDebugIncidentArchive(input)
	if err != nil {
		return printErr("Could not read the incident archive", err)
	}
	if _, err := archive.handoff(); err != nil {
		return printErr("Could not verify the incident archive", err)
	}
	dir, err := openDebugIncidentDirectory(path, false)
	if err != nil {
		return printErr("Could not open incident directory", err)
	}
	defer func() { _ = dir.root.Close() }()
	preview, status, err := dir.mergeIncidentReports(input, archive.Files, *dryRun, *expectedPlan)
	if err != nil {
		return printErr("Could not merge the incident", err)
	}
	if *dryRun || preview.Outcome == debugIncidentMergeStalePlan {
		return renderDebugIncidentMergePreview(preview)
	}
	if len(preview.Conflicts) > 0 {
		conflicts := make([]error, 0, len(preview.Conflicts))
		for _, conflict := range preview.Conflicts {
			conflicts = append(conflicts, conflict)
		}
		return printErr("Could not merge the incident", errors.Join(conflicts...))
	}
	receipt := debugIncidentMergeReceipt{
		SchemaVersion: debugIncidentMergeSchema, debugIncidentMergeTarget: preview.debugIncidentMergeTarget,
		BaselineAdded: preview.WouldAddBaseline, Added: preview.WouldAdd, Skipped: preview.Skipped,
		debugIncidentReceiptStatus: status,
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	message := fmt.Sprintf("Added %d verification reports to %q. Skipped %d duplicates.\n",
		len(receipt.Added), receipt.IncidentDir, len(receipt.Skipped))
	if slices.ContainsFunc(receipt.Added, func(name string) bool { return strings.HasPrefix(name, debugVerificationInvestigationPrefix) }) {
		message = fmt.Sprintf("Added %d verification reports and evidence files to %q. Skipped %d duplicates.\n",
			len(receipt.Added), receipt.IncidentDir, len(receipt.Skipped))
	}
	if receipt.BaselineAdded {
		message = "Saved the completed baseline.\n" + message
	}
	if _, err := fmt.Fprint(osStdout, mcpSafeTerminalText(message)+receipt.render()); err != nil {
		return printErr("Could not write the incident merge result", err)
	}
	return 0
}

func renderDebugIncidentMergePreview(preview debugIncidentMergePreview) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(preview)); code != 0 {
			return code
		}
	} else {
		var out strings.Builder
		if preview.Outcome == debugIncidentMergeStalePlan {
			_, _ = fmt.Fprintln(&out, "The saved merge plan changed. Review the current plan.")
		}
		_, _ = fmt.Fprintf(&out, "Merge preview for %q\n", preview.IncidentDir)
		addLabel := "Would add"
		if len(preview.Conflicts) > 0 {
			_, _ = fmt.Fprintln(&out, "Merge blocked. Resolve the conflicts to apply eligible changes.")
			addLabel = "Eligible to add"
		}
		if preview.WouldAddBaseline {
			_, _ = fmt.Fprintf(&out, "  %s baseline %s\n", addLabel, debugIncidentResumedBaseline)
		}
		for _, name := range preview.WouldAdd {
			kind := "report"
			if strings.HasPrefix(name, debugVerificationInvestigationPrefix) {
				kind = "investigation evidence"
			}
			_, _ = fmt.Fprintf(&out, "  %s %s %q\n", addLabel, kind, name)
		}
		for _, name := range preview.Skipped {
			_, _ = fmt.Fprintf(&out, "  Skip duplicate report %q\n", name)
		}
		for _, conflict := range preview.Conflicts {
			_, _ = fmt.Fprintf(&out, "  Conflict %s\n", conflict.Error())
		}
		if !preview.WouldAddBaseline && len(preview.WouldAdd) == 0 && len(preview.Conflicts) == 0 {
			_, _ = fmt.Fprintln(&out, "  No additions planned.")
		}
		if preview.Command != "" {
			_, _ = fmt.Fprintf(&out, "\nApply the reviewed merge\n  %s\n", preview.Command)
		}
		if _, err := fmt.Fprint(osStdout, mcpSafeTerminalText(out.String())); err != nil {
			return printErr("Could not write the incident merge preview", err)
		}
	}
	if len(preview.Conflicts) > 0 || preview.Outcome == debugIncidentMergeStalePlan {
		return 1
	}
	return 0
}

func (d *debugIncidentDirectory) mergeIncidentReports(input string, incoming []debugIncidentArchiveFile, dryRun bool, expectedPlan string) (debugIncidentMergePreview, debugIncidentReceiptStatus, error) {
	// Apply keeps the lock through publication and the receipt's status read.
	mode := syscall.LOCK_EX
	if dryRun {
		mode = syscall.LOCK_SH
	}
	lock, err := d.lockArtifacts(mode)
	if err != nil {
		return debugIncidentMergePreview{}, debugIncidentReceiptStatus{}, err
	}
	defer func() { _ = lock.Close() }()
	preview, artifacts, err := d.planIncidentMerge(input, incoming)
	if err == nil && expectedPlan != "" && expectedPlan != preview.Fingerprint {
		preview.Outcome = debugIncidentMergeStalePlan
		return preview, debugIncidentReceiptStatus{}, nil
	}
	if err != nil || dryRun || len(preview.Conflicts) > 0 {
		return preview, debugIncidentReceiptStatus{}, err
	}
	if err := publishDebugIncidentArtifacts(d.root, artifacts); err != nil {
		return preview, debugIncidentReceiptStatus{}, err
	}
	return preview, makeDebugIncidentReceiptStatus(d.status()), nil
}

func (d *debugIncidentDirectory) planIncidentMerge(input string, incoming []debugIncidentArchiveFile) (debugIncidentMergePreview, []debugIncidentArchiveFile, error) {
	preview := debugIncidentMergePreview{
		SchemaVersion:            debugIncidentMergePreviewSchema,
		debugIncidentMergeTarget: debugIncidentMergeTarget{Archive: input, IncidentDir: d.path},
		WouldAdd:                 []string{}, Skipped: []string{}, Conflicts: []debugIncidentMergeConflict{},
	}
	captures, incident, err := d.captureHistory()
	if err != nil {
		return preview, nil, err
	}
	preview.App, preview.Scope = incident.App, incident.Scope
	saved := make([]debugIncidentMergeArtifactPin, 0, len(captures))
	byFingerprint := make(map[string]debugBundleReview, len(captures))
	for _, capture := range captures {
		byFingerprint[capture.review.incidentDigest] = capture.review
		saved = append(saved, debugIncidentMergeArtifactPin{capture.name, capture.review.incidentDigest})
	}
	baseline, review, err := planDebugIncidentBaselineMerge(captures, incident, incoming)
	if err != nil {
		var conflict *debugIncidentMergeConflict
		if !errors.As(err, &conflict) {
			return preview, nil, err
		}
		preview.Conflicts = append(preview.Conflicts, *conflict)
	}
	if baseline.Name != "" {
		byFingerprint[review.incidentDigest] = review
	}
	original := debugOriginalIncident(captures)
	incomingOriginal := ""
	for _, file := range incoming {
		if file.Name == debugIncidentBundleName {
			incomingOriginal = file.SHA256
			break
		}
	}
	names, err := d.reportNames()
	if err != nil {
		return preview, nil, err
	}
	evidenceNames, err := d.artifactNames(debugVerificationInvestigationPrefix)
	if err != nil {
		return preview, nil, err
	}
	names = append(names, evidenceNames...)
	byName := make(map[string]string, len(names))
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		data, err := d.readIncidentArtifact(name, debugIncidentArtifactLimit(name))
		if err != nil {
			return preview, nil, err
		}
		key, fingerprint := strings.ToLower(name), debugVerificationIncidentDigest(data)
		saved = append(saved, debugIncidentMergeArtifactPin{name, fingerprint})
		if existing, ok := byName[key]; ok && existing != fingerprint {
			preview.Conflicts = append(preview.Conflicts, debugIncidentMergeConflict{
				Code: "filename_conflict", Artifact: name, Message: fmt.Sprintf("destination has conflicting verification filenames for %q", name),
			})
			continue
		}
		byName[key], seen[fingerprint] = fingerprint, true
	}
	var additions, investigationAdditions, followUpResultAdditions, derivedCompletionAdditions []debugIncidentArchiveFile
	var reopeningAdditions []debugIncidentArchiveFile
	checkFollowUpTransitions := false
	for _, file := range incoming {
		investigation := strings.HasPrefix(file.Name, debugVerificationInvestigationPrefix)
		if !investigation && !strings.HasPrefix(file.Name, debugIncidentVerificationPrefix) {
			continue
		}
		if existing, ok := byName[strings.ToLower(file.Name)]; ok && existing != file.SHA256 {
			preview.Conflicts = append(preview.Conflicts, debugIncidentMergeConflict{
				Code: "filename_conflict", Artifact: file.Name, Message: fmt.Sprintf("verification file %q already exists with different contents", file.Name),
			})
			continue
		}
		if seen[file.SHA256] {
			preview.Skipped = append(preview.Skipped, file.Name)
			continue
		}
		if investigation {
			evidence := &investigationAdditions
			if strings.HasPrefix(file.Name, debugIncidentNotePrefix) {
				note, err := decodeDebugIncidentNote(file.Data)
				if err != nil {
					return preview, nil, fmt.Errorf("read note %q: %w", file.Name, err)
				}
				if !note.belongsTo(original) || (note.IncidentSHA256 == "" && incomingOriginal != original.incidentDigest) {
					preview.Conflicts = append(preview.Conflicts, debugIncidentMergeConflict{
						Code: "note_incident_mismatch", Artifact: file.Name, Message: "the note needs the same original incident capture",
					})
					continue
				}
				checkFollowUpTransitions = checkFollowUpTransitions || note.Completes != "" || note.Reopens != ""
				if note.Reopens != "" {
					evidence = &reopeningAdditions
				} else if note.FromResult != "" {
					evidence = &derivedCompletionAdditions
				} else if note.followUpTarget() != "" {
					evidence = &followUpResultAdditions
				}
			}
			// The input archive already validated the saved evidence.
			*evidence = append(*evidence, file)
			preview.WouldAdd = append(preview.WouldAdd, file.Name)
			seen[file.SHA256] = true
			continue
		}
		report, err := decodeDebugVerificationReport(bytes.NewReader(file.Data))
		if err != nil {
			return preview, nil, fmt.Errorf("read verification report %q: %w", file.Name, err)
		}
		fingerprint, err := report.bundleDigest()
		if err != nil {
			return preview, nil, fmt.Errorf("read verification report %q: %w", file.Name, err)
		}
		capture, ok := byFingerprint[fingerprint]
		if !ok || fingerprint == "" {
			preview.Conflicts = append(preview.Conflicts, debugIncidentMergeConflict{
				Code: "missing_capture", Artifact: file.Name,
				Message: fmt.Sprintf("verification report %q needs an exact matching capture fingerprint in the destination", file.Name),
			})
			continue
		}
		if _, err := debugHandoffAssociation(capture, report); err != nil {
			preview.Conflicts = append(preview.Conflicts, debugIncidentMergeConflict{
				Code: "report_mismatch", Artifact: file.Name, Message: fmt.Sprintf("match verification report %q: %v", file.Name, err),
			})
			continue
		}
		additions = append(additions, file)
		preview.WouldAdd = append(preview.WouldAdd, file.Name)
		seen[file.SHA256] = true
	}
	if checkFollowUpTransitions && len(preview.Conflicts) == 0 {
		conflicts, err := d.followUpMergeConflicts(original, incoming)
		if err != nil {
			return preview, nil, err
		}
		preview.Conflicts = append(preview.Conflicts, conflicts...)
		blocked := make(map[string]bool, len(conflicts))
		for _, conflict := range conflicts {
			blocked[conflict.Artifact] = true
		}
		preview.WouldAdd = slices.DeleteFunc(preview.WouldAdd, func(name string) bool { return blocked[name] })
	}
	// Publish reports and follow-ups before their dependent artifacts.
	artifacts := append(additions, investigationAdditions...)
	artifacts = append(artifacts, followUpResultAdditions...)
	artifacts = append(artifacts, derivedCompletionAdditions...)
	artifacts = append(artifacts, reopeningAdditions...)
	if baseline.Name != "" {
		// Publish the capture before any report that references it. A retry can
		// reuse the capture and any complete reports if publication is interrupted.
		artifacts = append([]debugIncidentArchiveFile{baseline}, artifacts...)
	}
	preview.WouldAddBaseline = baseline.Name != ""
	preview.sameArtifacts = debugIncidentArtifactDigestsMatch(saved, incoming)
	preview.setPlanFingerprint(saved, incoming)
	return preview, artifacts, nil
}

func (d *debugIncidentDirectory) followUpMergeConflicts(original debugBundleReview, incoming []debugIncidentArchiveFile) ([]debugIncidentMergeConflict, error) {
	local, err := d.readNotes(original)
	if err != nil {
		return nil, err
	}
	var names []string
	files := make(map[string][]byte)
	fileByID := make(map[string]string)
	for _, file := range incoming {
		if strings.HasPrefix(file.Name, debugIncidentNotePrefix) {
			names = append(names, file.Name)
			files[file.Name] = file.Data
			if fileByID[file.SHA256] == "" {
				fileByID[file.SHA256] = file.Name
			}
		}
	}
	slices.Sort(names)
	returned, err := readDebugIncidentNotes(original, names, func(name string) ([]byte, error) {
		return files[name], nil
	})
	if err != nil {
		return nil, err
	}

	// Immutable transition IDs identify shared history even when older notes
	// are copied under other filenames or operators' clocks differ.
	localIDs, returnedIDs := debugFollowUpTransitionIDs(local), debugFollowUpTransitionIDs(returned)
	localChanges := make(map[string]bool)
	for id, step := range localIDs {
		if returnedIDs[id] == "" {
			localChanges[step] = true
		}
	}
	var conflicts []debugIncidentMergeConflict
	for _, note := range returned {
		step := returnedIDs[note.NoteID]
		if localChanges[step] && localIDs[note.NoteID] == "" {
			conflicts = append(conflicts, debugIncidentMergeConflict{
				Code: "follow_up_conflict", Artifact: fileByID[note.NoteID],
				Message: fmt.Sprintf("the destination and archive both changed the state of follow-up %s", step),
			})
		}
	}
	return conflicts, nil
}

func debugFollowUpTransitionIDs(notes []debugHandoffNote) map[string]string {
	ids := make(map[string]string)
	for _, note := range notes {
		if step := cmp.Or(note.Completes, note.reopenedFollowUpID); step != "" {
			ids[note.NoteID] = step
		}
	}
	return ids
}

func debugIncidentArtifactDigestsMatch(saved []debugIncidentMergeArtifactPin, incoming []debugIncidentArchiveFile) bool {
	directoryDigests := make(map[string]struct{}, len(saved))
	for _, artifact := range saved {
		directoryDigests[artifact.SHA256] = struct{}{}
	}
	archiveDigests := make(map[string]struct{}, len(incoming))
	for _, artifact := range incoming {
		archiveDigests[artifact.SHA256] = struct{}{}
	}
	return maps.Equal(directoryDigests, archiveDigests)
}

func (preview *debugIncidentMergePreview) setPlanFingerprint(saved []debugIncidentMergeArtifactPin, incoming []debugIncidentArchiveFile) {
	// Hash the artifact identities, including files that were skipped and the
	// incoming order used by the planner. Archive JSON formatting is immaterial.
	inputs := struct {
		Version     string
		Archive     string
		Destination string
		Saved       []debugIncidentMergeArtifactPin
		Incoming    []debugIncidentMergeArtifactPin
	}{
		Version: debugIncidentMergePlanSchema, Archive: preview.Archive, Destination: preview.IncidentDir,
		Saved: saved, Incoming: make([]debugIncidentMergeArtifactPin, 0, len(incoming)),
	}
	for _, file := range incoming {
		inputs.Incoming = append(inputs.Incoming, debugIncidentMergeArtifactPin{file.Name, file.SHA256})
	}
	data, _ := json.Marshal(inputs) // The inputs contain only strings and slices of string pairs.
	preview.Fingerprint = debugVerificationIncidentDigest(data)
	if len(preview.Conflicts) == 0 && (preview.WouldAddBaseline || len(preview.WouldAdd) > 0) {
		preview.Command = deployRecoveryCLI() + " debug incidents merge " + recoveryArgument(preview.Archive) +
			" --incident-dir " + recoveryArgument(preview.IncidentDir) + " --expect-plan " + preview.Fingerprint
	}
}

func planDebugIncidentBaselineMerge(captures []debugIncidentCapture, active debugBundleReview, incoming []debugIncidentArchiveFile) (debugIncidentArchiveFile, debugBundleReview, error) {
	var baseline debugIncidentArchiveFile
	var originalFingerprint string
	for _, file := range incoming {
		switch file.Name {
		case debugIncidentBundleName:
			originalFingerprint = file.SHA256
		case debugIncidentResumedBaseline:
			baseline = file
		}
	}
	var none debugIncidentArchiveFile
	var empty debugBundleReview
	if baseline.Name == "" {
		return none, empty, nil
	}
	var original, currentBaseline debugBundleReview
	for _, capture := range captures {
		switch capture.name {
		case debugIncidentBundleName:
			original = capture.review
		case debugIncidentResumedBaseline:
			currentBaseline = capture.review
		}
	}
	if currentBaseline.incidentDigest == baseline.SHA256 {
		return none, empty, nil
	}
	if original.incidentDigest != originalFingerprint {
		return none, empty, &debugIncidentMergeConflict{
			Code: "original_capture_mismatch", Artifact: baseline.Name,
			Message: fmt.Sprintf("the archive and destination have different original capture fingerprints (completed baseline %q)", baseline.Name),
		}
	}
	review, err := readDebugIncidentResumedBaseline(original, func(name string) (debugBundleReview, error) {
		return decodeDebugBundleReview(bytes.NewReader(baseline.Data), name)
	})
	if err != nil {
		return none, empty, err
	}
	if currentBaseline.incidentDigest != "" {
		return none, empty, &debugIncidentMergeConflict{
			Code: "baseline_conflict", Artifact: baseline.Name,
			Message:     fmt.Sprintf("completed baseline conflict for %q", baseline.Name),
			Destination: describeDebugIncidentBaseline(currentBaseline), Archive: describeDebugIncidentBaseline(review),
		}
	}
	if !original.canResumeCapture() || active.Verification.Ready {
		return none, empty, &debugIncidentMergeConflict{
			Code: "destination_not_pending", Artifact: baseline.Name,
			Message: fmt.Sprintf("the destination must have a pending capture to adopt a completed baseline (%q)", baseline.Name),
		}
	}
	return baseline, review, nil
}

func publishDebugIncidentArtifacts(root *os.Root, artifacts []debugIncidentArchiveFile) (err error) {
	staged := make([]string, 0, len(artifacts))
	published := 0
	defer func() {
		for i := len(staged) - 1; i >= 0; i-- {
			temp := staged[i]
			if err != nil && i < published {
				name := artifacts[i].Name
				original, firstErr := root.Lstat(temp)
				current, secondErr := root.Lstat(name)
				if firstErr == nil && secondErr == nil && os.SameFile(original, current) {
					err = errors.Join(err, root.Remove(name))
				}
			}
			_ = root.Remove(temp)
		}
	}()
	for _, artifact := range artifacts {
		temp, err := stageDebugArtifact(root, artifact.Data)
		if err != nil {
			return fmt.Errorf("stage incident artifact %q: %w", artifact.Name, err)
		}
		staged = append(staged, temp)
	}
	for i, temp := range staged {
		if err := root.Link(temp, artifacts[i].Name); err != nil {
			return fmt.Errorf("publish incident artifact %q: %w", artifacts[i].Name, err)
		}
		published++
	}
	return nil
}
