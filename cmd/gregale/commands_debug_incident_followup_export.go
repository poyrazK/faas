package main

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const debugFollowUpExportSchema = "gregale.debug.follow-up-handoff-export/v1"
const debugFollowUpExportMarkdown = "summary.md"
const debugFollowUpExportJSON = "summary.json"
const debugFollowUpExportMaxSummaryBytes = debugIncidentArchiveMaxBytes

type debugFollowUpExportReceipt struct {
	SchemaVersion   string                  `json:"schema_version"`
	Directory       string                  `json:"directory"`
	SummaryMarkdown string                  `json:"summary_markdown"`
	SummaryJSON     string                  `json:"summary_json"`
	IncidentCount   int                     `json:"incident_count"`
	FollowUpCount   int                     `json:"follow_up_count"`
	Skipped         []debugIncidentListSkip `json:"skipped,omitempty"`
}

type debugFollowUpExportSummary struct {
	debugIncidentFollowUpActivitySummary
	SkippedCount int `json:"skipped_count,omitempty"`
}

func runDebugIncidentFollowUpExport(path, app, environment string, window debugFollowUpActivityWindow, output string) int {
	destination, err := filepath.Abs(output)
	if err != nil {
		return printErr("Could not resolve the handoff export directory", err)
	}
	summary, err := listDebugIncidentFollowUpActivitySummary(path, app, environment, window)
	if err != nil {
		return printErr("Could not summarize follow-up activity", err)
	}
	receipt, err := writeDebugIncidentFollowUpExport(destination, summary)
	if err != nil {
		return printErr("Could not export the follow-up handoff", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	if _, err := fmt.Fprintf(osStdout, "Exported %d follow-up%s and %d incident archive%s to %q.\nSummary  %q\n",
		receipt.FollowUpCount, pluralOne(receipt.FollowUpCount), receipt.IncidentCount, pluralOne(receipt.IncidentCount),
		receipt.Directory, receipt.SummaryMarkdown); err != nil {
		return printErr("Could not write the handoff export receipt", err)
	}
	for _, skip := range receipt.Skipped {
		_, _ = fmt.Fprintln(osStdout, mcpSafeTerminalText(fmt.Sprintf("Skipped %q — %s", skip.IncidentDir, skip.Reason)))
	}
	return 0
}

func writeDebugIncidentFollowUpExport(destination string, source debugIncidentFollowUpActivitySummary) (debugFollowUpExportReceipt, error) {
	receipt := debugFollowUpExportReceipt{
		SchemaVersion: debugFollowUpExportSchema, Directory: destination,
		SummaryMarkdown: filepath.Join(destination, debugFollowUpExportMarkdown),
		SummaryJSON:     filepath.Join(destination, debugFollowUpExportJSON), Skipped: source.Skipped,
	}
	parent, err := os.OpenRoot(filepath.Dir(destination))
	if err != nil {
		return receipt, err
	}
	defer func() { _ = parent.Close() }()
	name := filepath.Base(destination)
	if err := parent.Mkdir(name, 0o700); err != nil {
		return receipt, err
	}
	created, err := parent.Lstat(name)
	if err != nil {
		return receipt, err
	}
	if !created.IsDir() || created.Mode().Perm()&0o077 != 0 {
		return receipt, errors.New("the destination changed while creating the private handoff directory")
	}
	complete := false
	defer func() {
		if current, err := parent.Lstat(name); !complete && err == nil && os.SameFile(created, current) {
			_ = parent.Remove(name)
		}
	}()
	root, err := parent.OpenRoot(name)
	if err != nil {
		return receipt, err
	}
	defer func() { _ = root.Close() }()
	if opened, err := root.Stat("."); err != nil || !os.SameFile(created, opened) || opened.Mode().Perm()&0o077 != 0 {
		return receipt, errors.New("the destination changed while opening the private handoff directory")
	}
	var written []string
	defer func() {
		if !complete {
			for _, file := range written {
				_ = root.Remove(file)
			}
		}
	}()

	report := debugFollowUpExportSummary{
		debugIncidentFollowUpActivitySummary: debugIncidentFollowUpActivitySummary{
			SchemaVersion: debugIncidentFollowUpListSchema, Root: ".",
			debugFollowUpActivityWindow: source.debugFollowUpActivityWindow,
			FollowUps:                   []debugFollowUpActivitySummaryRow{},
		},
		SkippedCount: len(source.Skipped),
	}
	incidents := make(map[string]debugIncidentFollowUpActivity)
	for _, row := range source.FollowUps {
		event := row.LatestEvent
		incidents[event.IncidentDir] = event
	}
	for _, path := range slices.Sorted(maps.Keys(incidents)) {
		archiveName := fmt.Sprintf("incident-%03d.incident.json", receipt.IncidentCount+1)
		added, err := report.addIncident(root, path, archiveName, incidents[path])
		if err != nil {
			return receipt, fmt.Errorf("export incident %q: %w", path, err)
		}
		if added {
			written = append(written, archiveName)
			receipt.IncidentCount++
		}
	}
	report.sortRows()
	receipt.FollowUpCount = len(report.FollowUps)
	var jsonData bytes.Buffer
	if err := writeJSONTo(&jsonData, report); err != nil {
		return receipt, err
	}
	if jsonData.Len() > debugFollowUpExportMaxSummaryBytes {
		return receipt, errors.New("summary.json exceeds the handoff summary size limit")
	}
	if err := writeNewDebugArtifact(root, debugFollowUpExportJSON, jsonData.Bytes()); err != nil {
		return receipt, err
	}
	written = append(written, debugFollowUpExportJSON)
	intro := "Run the review and verification commands from this folder."
	if len(report.FollowUps) == 0 {
		intro = "No matching follow-up activity."
	}
	markdown := renderDebugFollowUpHandoffMarkdown(report, intro)
	if err := writeNewDebugArtifact(root, debugFollowUpExportMarkdown, []byte(markdown)); err != nil {
		return receipt, err
	}
	complete = true
	return receipt, nil
}

func (report *debugFollowUpExportSummary) addIncident(root *os.Root, path, name string, selected debugIncidentFollowUpActivity) (bool, error) {
	dir, err := openDebugIncidentDirectory(path, false)
	if err != nil {
		return false, err
	}
	defer func() { _ = dir.root.Close() }()
	archive, err := dir.readIncidentArchive()
	if err != nil {
		return false, err
	}
	snapshot, err := archive.handoff()
	if err != nil {
		return false, err
	}
	if snapshot.Incident.App != selected.App || snapshot.Incident.Scope != selected.Scope {
		return false, errors.New("the saved app or environment changed during export")
	}

	rows := debugFollowUpArchiveRows(snapshot, report.debugFollowUpActivityWindow, name)
	if len(rows) == 0 {
		return false, nil
	}
	if err := archive.writeAt(root, name); err != nil {
		return false, err
	}
	report.FollowUps = append(report.FollowUps, rows...)
	return true, nil
}

func debugFollowUpArchiveRows(snapshot debugHandoffReport, window debugFollowUpActivityWindow, path string) []debugFollowUpActivitySummaryRow {
	// Build the summary from the saved notes and verification history in the archive.
	notes := debugFollowUpNotesBefore(snapshot.Notes, window.Until)
	events := debugFollowUpActivityEvents(path, snapshot.Incident, notes, window)
	verifications := make(map[string]bool, len(snapshot.Timeline))
	for _, check := range snapshot.Timeline {
		verifications[check.artifactFingerprint] = true
	}
	for i := range events {
		event := &events[i]
		event.IncidentDir, event.Archive = "", path
		event.ReviewCommand = debugFollowUpReviewCommand("--archive", path, event.FollowUpNoteID, window.Until)
		event.VerificationCommand = ""
		if event.VerificationSHA256 != "" && verifications[event.VerificationSHA256] {
			event.VerificationCommand = "gregale debug verify --archive " + recoveryArgument(path) + " --verification-sha256 " + event.VerificationSHA256
		}
	}
	var report debugIncidentFollowUpActivitySummary
	report.appendIncident(notes, events)
	return report.FollowUps
}

func renderDebugFollowUpHandoffMarkdown(report debugFollowUpExportSummary, intro string) string {
	var out strings.Builder
	_, _ = fmt.Fprint(&out, "# Shift handoff\n\n")
	if heading := report.title("Follow-up activity"); heading != "" {
		_, _ = fmt.Fprint(&out, heading+"\n\n")
	}
	_, _ = fmt.Fprintln(&out, intro)
	if report.SkippedCount > 0 {
		_, _ = fmt.Fprintf(&out, "\nUnreadable incident directories skipped during export  %d\n", report.SkippedCount)
	}
	for _, row := range report.FollowUps {
		event := row.LatestEvent
		_, _ = fmt.Fprintf(&out, "\n## %s\n\n%s (%s) · %s · %d change%s\n\n",
			debugHandoffText(event.FollowUpText), debugHandoffText(event.App), debugHandoffText(cmp.Or(event.Scope, "exact request")),
			row.Status, row.EventCount, pluralOne(row.EventCount))
		_, _ = fmt.Fprintf(&out, "- **Latest update** %s · %s", event.RecordedAt.Format(time.RFC3339Nano), debugFollowUpActivityLabels[event.Kind])
		if event.Kind != "opened" {
			_, _ = fmt.Fprint(&out, " · "+debugHandoffText(event.Text))
		}
		_ = out.WriteByte('\n')
		_, _ = fmt.Fprintln(&out, "- **Review follow-up** "+debugHandoffEvidenceCommand(event.ReviewCommand))
		if row.VerificationCommand != "" {
			_, _ = fmt.Fprintln(&out, "- **Open verification** "+debugHandoffEvidenceCommand(row.VerificationCommand))
		}
	}
	return out.String()
}
