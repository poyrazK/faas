package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const debugIncidentComparisonSchema = "gregale.debug.incident-comparison/v1"
const debugIncidentComparisonSelectionSchema = "gregale.debug.incident-comparison-selection/v1"
const debugIncidentComparePackageHelp = "portable shift handoff directory to compare"

type debugIncidentComparison struct {
	SchemaVersion   string                            `json:"schema_version"`
	Directory       debugIncidentComparisonSide       `json:"directory"`
	Archive         debugIncidentComparisonSide       `json:"archive"`
	SameCapture     bool                              `json:"same_capture"`
	FirstDifference *debugIncidentTimelineDifference  `json:"first_difference,omitempty"`
	Comparable      bool                              `json:"comparable"`
	Reason          string                            `json:"reason,omitempty"`
	Summary         string                            `json:"summary,omitempty"`
	Delta           *debugVerificationComparisonDelta `json:"delta,omitempty"`
	MergePlan       debugIncidentMergePreview         `json:"merge_plan"`
	Selection       *debugIncidentComparisonSelection `json:"selection,omitempty"`
	Next            debugIncidentComparisonAction     `json:"next_action"`
}

type debugIncidentComparisonSelection struct {
	Status                     string   `json:"status"`
	Root                       string   `json:"root"`
	OriginalCaptureFingerprint string   `json:"original_capture_fingerprint"`
	Candidates                 []string `json:"candidates"`
}

type debugIncidentComparisonSelectionResult struct {
	SchemaVersion string                           `json:"schema_version"`
	Archive       debugIncidentComparisonSide      `json:"archive"`
	Selection     debugIncidentComparisonSelection `json:"selection"`
	Next          debugIncidentComparisonAction    `json:"next_action"`
}

type debugIncidentComparisonAction struct {
	debugIncidentNextAction
	Summary string `json:"summary"`
}

type debugIncidentComparisonSide struct {
	Path               string                        `json:"path"`
	App                string                        `json:"app"`
	Scope              string                        `json:"scope,omitempty"`
	Route              *api.DebugRouteSelector       `json:"route,omitempty"`
	Capture            *debugIncidentBaselineDetails `json:"capture"`
	BaselineReady      bool                          `json:"baseline_ready"`
	VerificationChecks int                           `json:"verification_checks"`
	Latest             *debugHandoffCheck            `json:"latest,omitempty"`
}

type debugIncidentTimelineDifference struct {
	Position  int                           `json:"position"`
	Directory *debugIncidentComparisonCheck `json:"directory,omitempty"`
	Archive   *debugIncidentComparisonCheck `json:"archive,omitempty"`
}

type debugIncidentComparisonCheck struct {
	debugHandoffCheck
	Fingerprint string `json:"fingerprint"`
}

func cmdDebugIncidentCompare(args []string) int {
	fs := newFlagSet("debug incidents compare", flag.ContinueOnError)
	archivePath := fs.String("archive", "", "saved incident archive to compare")
	packageDir := fs.String("package", "", debugIncidentComparePackageHelp)
	directory := fs.String("incident-dir", "", "existing private incident directory to compare")
	root := fs.String("root", ".", "directory to search for an archive match (defaults to the current directory)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	var archiveSet, packageSet, directorySet, rootSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "archive":
			archiveSet = true
		case "package":
			packageSet = true
		case "incident-dir":
			directorySet = true
		case "root":
			rootSet = true
		}
	})
	switch {
	case packageSet && (archiveSet || directorySet || fs.NArg() != 0 || *packageDir == "" || *root == ""):
		return printErr("Invalid incident comparison options", errors.New("use --package DIR with an optional --root DIR"))
	case packageSet:
		return runDebugIncidentPackageComparison(*packageDir, *root)
	case fs.NArg() != 0 || *archivePath == "":
		return printErr("Invalid incident comparison options", errors.New("choose --archive PATH or --package DIR"))
	case directorySet && *directory == "", *root == "":
		return printErr("Invalid incident comparison options", errors.New("pass a non-empty directory for --incident-dir or --root"))
	case directorySet && rootSet:
		return printErr("Invalid incident comparison options", errors.New("choose either --incident-dir DIR or --root DIR"))
	}
	inputPath, err := filepath.Abs(*archivePath)
	if err != nil {
		return printErr("Could not resolve the incident archive", err)
	}
	archive, err := readDebugIncidentArchive(inputPath)
	if err != nil {
		return printErr("Could not read the incident archive", err)
	}
	returned, err := archive.handoff()
	if err != nil {
		return printErr("Could not verify the incident archive", err)
	}
	var localPath string
	var selection *debugIncidentComparisonSelection
	if directorySet {
		localPath, err = filepath.Abs(*directory)
		if err != nil {
			return printErr("Could not resolve the incident directory", err)
		}
	} else {
		result, err := selectDebugIncidentComparison(*root, archive)
		if err != nil {
			return printErr("Could not search for the saved incident", err)
		}
		if result.Status != "matched" {
			return renderDebugIncidentComparisonSelection(inputPath, returned, result)
		}
		localPath, selection = result.Candidates[0], &result
	}
	comparison, err := compareDebugIncidentDirectory(localPath, inputPath, archive, returned, selection)
	if err != nil {
		return printErr("Could not compare the saved incident", err)
	}
	return renderDebugIncidentComparison(comparison)
}

func compareDebugIncidentDirectory(localPath, inputPath string, archive debugIncidentArchive, returned debugHandoffReport, selection *debugIncidentComparisonSelection) (debugIncidentComparison, error) {
	dir, err := openDebugIncidentDirectory(localPath, false)
	if err != nil {
		return debugIncidentComparison{}, fmt.Errorf("open incident directory: %w", err)
	}
	defer func() { _ = dir.root.Close() }()
	lock, err := dir.lockArtifacts(syscall.LOCK_SH)
	if err != nil {
		return debugIncidentComparison{}, fmt.Errorf("lock incident directory: %w", err)
	}
	defer func() { _ = lock.Close() }()
	if selection != nil {
		digest, err := dir.originalCaptureFingerprint()
		if err != nil {
			return debugIncidentComparison{}, fmt.Errorf("read the selected incident: %w", err)
		}
		if digest != selection.OriginalCaptureFingerprint {
			return debugIncidentComparison{}, errors.New("the original capture changed during selection")
		}
	}
	local, err := dir.handoff()
	if err != nil {
		return debugIncidentComparison{}, fmt.Errorf("read incident directory: %w", err)
	}
	preview, _, err := dir.planIncidentMerge(inputPath, archive.Files)
	if err != nil {
		return debugIncidentComparison{}, fmt.Errorf("plan incident merge: %w", err)
	}
	comparison := compareDebugIncidentHandoffs(local, returned)
	comparison.Directory.Path, comparison.Archive.Path = localPath, inputPath
	comparison.MergePlan = preview
	comparison.Selection = selection
	comparison.Next = nextDebugIncidentComparisonAction(preview, comparison.SameCapture && comparison.FirstDifference == nil && preview.sameArtifacts)
	return comparison, nil
}

func selectDebugIncidentComparison(root string, archive debugIncidentArchive) (debugIncidentComparisonSelection, error) {
	path, err := filepath.Abs(root)
	if err != nil {
		return debugIncidentComparisonSelection{}, err
	}
	matches, err := indexDebugIncidentCaptures(path)
	if err != nil {
		return debugIncidentComparisonSelection{}, err
	}
	return debugIncidentComparisonSelectionForArchive(path, matches, archive), nil
}

func debugIncidentComparisonSelectionForArchive(root string, matches map[string][]string, archive debugIncidentArchive) debugIncidentComparisonSelection {
	selection := debugIncidentComparisonSelection{Root: root}
	for _, file := range archive.Files {
		if file.Name == debugIncidentBundleName {
			selection.OriginalCaptureFingerprint = file.SHA256
			break
		}
	}
	selection.Candidates = matches[selection.OriginalCaptureFingerprint]
	switch len(selection.Candidates) {
	case 0:
		selection.Status = "no_match"
		selection.Candidates = []string{}
	case 1:
		selection.Status = "matched"
	default:
		selection.Status = "multiple_matches"
	}
	return selection
}

func renderDebugIncidentComparisonSelection(path string, archive debugHandoffReport, selection debugIncidentComparisonSelection) int {
	var out strings.Builder
	_, _ = fmt.Fprintf(&out, "Archive %q\n", path)
	next := nextDebugIncidentSelectionAction(path, selection)
	if selection.Status == "no_match" {
		_, _ = fmt.Fprintf(&out, "No saved incident matches the original capture under %q.\n", selection.Root)
	} else {
		_, _ = fmt.Fprintf(&out, "Multiple saved incidents match the original capture under %q.\n", selection.Root)
		for _, candidate := range selection.Candidates {
			_, _ = fmt.Fprintf(&out, "  %q\n", candidate)
		}
	}
	if jsonOutput {
		side := describeDebugIncidentComparisonSide(archive, len(uniqueDebugIncidentChecks(archive.Timeline)))
		side.Path = path
		result := debugIncidentComparisonSelectionResult{
			SchemaVersion: debugIncidentComparisonSelectionSchema, Archive: side, Selection: selection, Next: next,
		}
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		renderDebugIncidentComparisonNext(&out, next)
		if _, err := fmt.Fprint(osStdout, mcpSafeTerminalText(out.String())); err != nil {
			return printErr("Could not write the incident selection", err)
		}
	}
	return 1
}

func nextDebugIncidentSelectionAction(path string, selection debugIncidentComparisonSelection) debugIncidentComparisonAction {
	if selection.Status == "no_match" {
		name := strings.TrimSuffix(strings.TrimSuffix(filepath.Base(path), filepath.Ext(path)), ".incident")
		if name == "" {
			name = "incident"
		}
		return nextDebugIncidentImportAction(path, filepath.Join(selection.Root, name+"-archive"), "no_match",
			"Import the archive as a new incident.")
	}
	return debugIncidentComparisonAction{
		debugIncidentNextAction: debugIncidentNextAction{
			Kind: "choose_incident", Reason: "multiple_matches",
			Command: deployRecoveryCLI() + " debug incidents compare --archive " + recoveryArgument(path) + " --incident-dir \"$INCIDENT_DIR\"",
			Inputs:  []debugIncidentActionInput{{Flag: "--incident-dir", Format: "one of the matching directory paths"}},
		},
		Summary: "Pass --incident-dir with one of the matching paths.",
	}
}

func nextDebugIncidentComparisonAction(preview debugIncidentMergePreview, copiesMatch bool) debugIncidentComparisonAction {
	if len(preview.Conflicts) > 0 {
		reason := preview.Conflicts[0].Code
		summary := "The merge has conflicts. Open the archive as a separate incident."
		if reason == "baseline_conflict" {
			summary = "The completed baselines differ. Open the archive as a separate incident."
		}
		return nextDebugIncidentImportAction(preview.Archive, preview.IncidentDir+"-archive", reason, summary)
	}
	if preview.Command != "" {
		return debugIncidentComparisonAction{
			debugIncidentNextAction: debugIncidentNextAction{
				Kind: "merge", Reason: "merge_ready",
				Command: preview.Command,
			},
			Summary: "Apply the merge to add the archive's saved changes.",
		}
	}
	summary := "The incident directory is up to date with the archive's mergeable changes."
	if copiesMatch {
		summary = "The two copies are in sync."
	}
	return debugIncidentComparisonAction{
		debugIncidentNextAction: debugIncidentNextAction{Kind: "up_to_date", Reason: "no_mergeable_changes"},
		Summary:                 summary,
	}
}

func nextDebugIncidentImportAction(archive, stem, reason, summary string) debugIncidentComparisonAction {
	action := debugIncidentComparisonAction{
		debugIncidentNextAction: debugIncidentNextAction{Kind: "import", Reason: reason},
		Summary:                 summary,
	}
	destination := unusedDebugIncidentImportDirectory(stem)
	argument := "\"$NEW_INCIDENT_DIR\""
	if destination != "" {
		argument = recoveryArgument(destination)
	} else {
		action.Inputs = []debugIncidentActionInput{{Flag: "--incident-dir", Format: "new directory path"}}
	}
	action.Command = deployRecoveryCLI() + " debug incidents import " + recoveryArgument(archive) + " --incident-dir " + argument
	return action
}

func unusedDebugIncidentImportDirectory(stem string) string {
	candidate := stem
	for suffix := 2; ; suffix++ {
		_, err := os.Lstat(candidate)
		if errors.Is(err, os.ErrNotExist) {
			return candidate
		}
		if err != nil {
			return ""
		}
		candidate = fmt.Sprintf("%s-%d", stem, suffix)
	}
}

func compareDebugIncidentHandoffs(local, archive debugHandoffReport) debugIncidentComparison {
	left, right := uniqueDebugIncidentChecks(local.Timeline), uniqueDebugIncidentChecks(archive.Timeline)
	comparison := debugIncidentComparison{
		SchemaVersion:   debugIncidentComparisonSchema,
		Directory:       describeDebugIncidentComparisonSide(local, len(left)),
		Archive:         describeDebugIncidentComparisonSide(archive, len(right)),
		SameCapture:     local.Incident.incidentDigest == archive.Incident.incidentDigest,
		FirstDifference: firstDebugIncidentTimelineDifference(left, right),
	}
	if local.Latest == nil || archive.Latest == nil {
		comparison.Reason = "verification_missing"
		comparison.Summary = "A metric delta requires a saved verification check on each side."
		return comparison
	}
	metrics := compareDebugVerificationMeasurements(local.Latest.debugVerificationComparisonSide, archive.Latest.debugVerificationComparisonSide)
	comparison.Comparable, comparison.Reason, comparison.Summary, comparison.Delta = metrics.Comparable, metrics.Reason, metrics.Summary, metrics.Delta
	return comparison
}

func describeDebugIncidentComparisonSide(handoff debugHandoffReport, checks int) debugIncidentComparisonSide {
	incident := handoff.Incident
	return debugIncidentComparisonSide{
		App: incident.App, Scope: incident.Scope, Route: incident.Route,
		Capture: describeDebugIncidentBaseline(incident), BaselineReady: incident.Verification.Ready,
		VerificationChecks: checks, Latest: handoff.Latest,
	}
}

func uniqueDebugIncidentChecks(timeline []debugHandoffCheck) []debugHandoffCheck {
	checks := make([]debugHandoffCheck, 0, len(timeline))
	seen := make(map[string]bool, len(timeline))
	for _, check := range timeline {
		if seen[check.artifactFingerprint] {
			continue
		}
		seen[check.artifactFingerprint] = true
		checks = append(checks, check)
	}
	return checks
}

func firstDebugIncidentTimelineDifference(left, right []debugHandoffCheck) *debugIncidentTimelineDifference {
	for i := 0; i < max(len(left), len(right)); i++ {
		if i < len(left) && i < len(right) && left[i].artifactFingerprint == right[i].artifactFingerprint {
			continue
		}
		difference := &debugIncidentTimelineDifference{Position: i + 1}
		if i < len(left) {
			difference.Directory = &debugIncidentComparisonCheck{debugHandoffCheck: left[i], Fingerprint: left[i].artifactFingerprint}
		}
		if i < len(right) {
			difference.Archive = &debugIncidentComparisonCheck{debugHandoffCheck: right[i], Fingerprint: right[i].artifactFingerprint}
		}
		return difference
	}
	return nil
}

func renderDebugIncidentComparison(comparison debugIncidentComparison) int {
	if jsonOutput {
		return jsonOut(writeJSON(comparison))
	}
	var out strings.Builder
	renderDebugIncidentComparisonSide(&out, "Directory", comparison.Directory)
	renderDebugIncidentComparisonSide(&out, "Archive", comparison.Archive)
	if comparison.SameCapture {
		_, _ = fmt.Fprintln(&out, "\nBoth sides use the same saved capture.")
	} else {
		_, _ = fmt.Fprintln(&out, "\nThe sides use different saved captures.")
	}
	if difference := comparison.FirstDifference; difference != nil {
		_, _ = fmt.Fprintf(&out, "First timeline difference at check %d\n", difference.Position)
		_, _ = fmt.Fprintf(&out, "  Directory  %s\n  Archive    %s\n",
			describeDebugIncidentDifference(difference.Directory), describeDebugIncidentDifference(difference.Archive))
	} else {
		_, _ = fmt.Fprintln(&out, "Verification timelines match.")
	}
	switch {
	case comparison.Delta == nil:
		_, _ = fmt.Fprintln(&out, comparison.Summary)
	case comparison.Delta.P95MS != nil:
		_, _ = fmt.Fprintf(&out, "Archive p95 change  %+d ms\n", *comparison.Delta.P95MS)
	default:
		_, _ = fmt.Fprintf(&out, "Archive 5xx rate change  %+.2f percentage points\n", *comparison.Delta.ErrorRatePercentagePoints)
	}
	plan := comparison.MergePlan
	baselineToAdd := "no"
	if plan.WouldAddBaseline {
		baselineToAdd = "yes"
	}
	_, _ = fmt.Fprintf(&out, "\nMerge plan\n  Completed baseline eligible to add  %s\n", baselineToAdd)
	_, _ = fmt.Fprintf(&out, "  Reports eligible to add  %d · Duplicates to skip  %d\n", len(plan.WouldAdd), len(plan.Skipped))
	for _, conflict := range plan.Conflicts {
		_, _ = fmt.Fprintf(&out, "  Conflict  %s\n", conflict.Error())
	}
	renderDebugIncidentComparisonNext(&out, comparison.Next)
	if _, err := fmt.Fprint(osStdout, mcpSafeTerminalText(out.String())); err != nil {
		return printErr("Could not write the incident comparison", err)
	}
	return 0
}

func renderDebugIncidentComparisonNext(out *strings.Builder, next debugIncidentComparisonAction) {
	_, _ = fmt.Fprintf(out, "\nNext  %s\n", next.Summary)
	if next.Command != "" {
		_, _ = fmt.Fprintf(out, "  %s\n", next.Command)
	}
}

func renderDebugIncidentComparisonSide(out *strings.Builder, label string, side debugIncidentComparisonSide) {
	target := side.App
	if side.Scope != "" {
		target += " (" + side.Scope + ")"
	}
	_, _ = fmt.Fprintf(out, "%s %q\n  %s\n", label, side.Path, target)
	if side.Route != nil {
		_, _ = fmt.Fprintf(out, "  Route %s %s\n", side.Route.Method, side.Route.Path)
	}
	baseline := "unavailable"
	if side.BaselineReady {
		baseline = "ready"
	}
	_, _ = fmt.Fprintf(out, "  Baseline %s · %s\n  Verification checks %d\n", baseline, side.Capture.summary(), side.VerificationChecks)
	if check := side.Latest; check != nil {
		_, _ = fmt.Fprintf(out, "  Latest verdict %s at %s\n", check.verdictLabel(), check.CheckedAt.Format(time.RFC3339Nano))
		if value := check.P95MS; value != nil {
			_, _ = fmt.Fprintf(out, "  Latest p95 %d ms\n", *value)
		}
		if value := check.ErrorRatePct; value != nil {
			_, _ = fmt.Fprintf(out, "  Latest 5xx rate %.2f%%\n", *value)
		}
	}
}

func describeDebugIncidentDifference(check *debugIncidentComparisonCheck) string {
	if check == nil {
		return "—"
	}
	return fmt.Sprintf("%s at %s · %s", check.verdictLabel(), check.CheckedAt.Format(time.RFC3339Nano), check.Fingerprint)
}
