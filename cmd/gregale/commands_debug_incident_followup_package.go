package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const debugFollowUpPackageSchema = "gregale.debug.follow-up-handoff-package/v1"

type debugFollowUpPackageReport struct {
	debugFollowUpExportSummary
	ArchiveIssues []debugFollowUpPackageIssue `json:"archive_issues"`
}

type debugFollowUpPackageIssue struct {
	Archive string `json:"archive"`
	Reason  string `json:"reason"`
}

func runDebugFollowUpPackage(directory string) int {
	report, err := readDebugFollowUpPackage(directory)
	if err != nil {
		return printErr("Could not open the shift handoff", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if _, err := fmt.Fprint(osStdout, renderDebugFollowUpPackage(report)); err != nil {
		return printErr("Could not write the shift handoff", err)
	}
	if len(report.ArchiveIssues) > 0 {
		return 1
	}
	return 0
}

func readDebugFollowUpPackage(directory string) (debugFollowUpPackageReport, error) {
	root, manifest, err := openDebugFollowUpPackage(directory)
	if err != nil {
		return debugFollowUpPackageReport{}, err
	}
	defer func() { _ = root.Close() }()

	report := debugFollowUpPackageReport{
		debugFollowUpExportSummary: debugFollowUpExportSummary{
			debugIncidentFollowUpActivitySummary: debugIncidentFollowUpActivitySummary{
				SchemaVersion: debugFollowUpPackageSchema, Root: root.Name(),
				debugFollowUpActivityWindow: manifest.debugFollowUpActivityWindow,
				FollowUps:                   []debugFollowUpActivitySummaryRow{},
			},
			SkippedCount: manifest.SkippedCount,
		},
		ArchiveIssues: []debugFollowUpPackageIssue{},
	}
	visitDebugFollowUpPackageArchives(root, manifest, func(name string, archive debugFollowUpPackageArchive, err error) {
		if err != nil {
			report.ArchiveIssues = append(report.ArchiveIssues, debugFollowUpPackageIssue{Archive: name, Reason: err.Error()})
			return
		}
		report.FollowUps = append(report.FollowUps, archive.rows...)
	})
	report.sortRows()
	return report, nil
}

func openDebugFollowUpPackage(directory string) (*os.Root, debugFollowUpExportSummary, error) {
	path, err := filepath.Abs(directory)
	if err != nil {
		return nil, debugFollowUpExportSummary{}, err
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, debugFollowUpExportSummary{}, err
	}
	manifest, err := readDebugFollowUpPackageManifest(root)
	if err != nil {
		_ = root.Close()
		return nil, manifest, fmt.Errorf("%s: %w", debugFollowUpExportJSON, err)
	}
	return root, manifest, nil
}

type debugFollowUpPackageArchive struct {
	path    string
	archive debugIncidentArchive
	handoff debugHandoffReport
	rows    []debugFollowUpActivitySummaryRow
}

func visitDebugFollowUpPackageArchives(root *os.Root, manifest debugFollowUpExportSummary, visit func(string, debugFollowUpPackageArchive, error)) {
	byArchive := make(map[string][]debugFollowUpActivitySummaryRow)
	for _, row := range manifest.FollowUps {
		archive := row.LatestEvent.Archive
		byArchive[archive] = append(byArchive[archive], row)
	}
	for _, name := range slices.Sorted(maps.Keys(byArchive)) {
		archive, err := readDebugFollowUpPackageArchive(root, name, manifest.debugFollowUpActivityWindow, byArchive[name])
		visit(name, archive, err)
	}
}

func readDebugFollowUpPackageManifest(root *os.Root) (debugFollowUpExportSummary, error) {
	var manifest debugFollowUpExportSummary
	file, err := openDebugSavedFile(root, debugFollowUpExportJSON)
	if err != nil {
		return manifest, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, debugFollowUpExportMaxSummaryBytes+1))
	if err != nil {
		return manifest, err
	}
	if len(data) > debugFollowUpExportMaxSummaryBytes {
		return manifest, errors.New("exceeds the handoff summary size limit")
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return manifest, err
	}
	if manifest.SchemaVersion != debugIncidentFollowUpListSchema || manifest.Root != "." || manifest.FollowUps == nil || manifest.SkippedCount < 0 {
		return manifest, errors.New("expected the summary from debug incidents --follow-ups --activity --summary --export DIR")
	}
	if manifest.Since != nil && manifest.Until != nil && manifest.Until.Before(*manifest.Since) {
		return manifest, errors.New("the handoff end time must be at or after its start time")
	}
	return manifest, nil
}

func readDebugFollowUpPackageArchive(root *os.Root, name string, window debugFollowUpActivityWindow, declared []debugFollowUpActivitySummaryRow) (debugFollowUpPackageArchive, error) {
	if !validDebugIncidentArtifactName(name) || !strings.HasSuffix(name, ".incident.json") {
		return debugFollowUpPackageArchive{}, errors.New("expected an incident archive filename in the handoff directory")
	}
	file, err := openDebugSavedFile(root, name)
	if err != nil {
		return debugFollowUpPackageArchive{}, err
	}
	defer func() { _ = file.Close() }()
	archive, err := decodeDebugIncidentArchive(file)
	if err != nil {
		return debugFollowUpPackageArchive{}, err
	}
	snapshot, err := archive.handoff()
	if err != nil {
		return debugFollowUpPackageArchive{}, err
	}
	path := filepath.Join(root.Name(), name)
	rows := debugFollowUpArchiveRows(snapshot, window, path)
	if !debugFollowUpPackageRowsMatch(declared, rows) {
		return debugFollowUpPackageArchive{}, errors.New("the archive's follow-up history does not match summary.json")
	}
	return debugFollowUpPackageArchive{path: path, archive: archive, handoff: snapshot, rows: rows}, nil
}

func debugFollowUpPackageRowsMatch(declared, actual []debugFollowUpActivitySummaryRow) bool {
	if len(declared) != len(actual) {
		return false
	}
	byID := make(map[string]debugFollowUpActivitySummaryRow, len(declared))
	for _, row := range declared {
		byID[row.LatestEvent.FollowUpNoteID] = row
	}
	for _, row := range actual {
		event := row.LatestEvent
		want, ok := byID[event.FollowUpNoteID]
		// Earlier exports selected the latest event by recording time. Rebuild
		// the summary from the archive even when the manifest used that order.
		if !ok || (want.LatestEvent.NoteID != event.NoteID && want.LatestEvent.NoteID != row.recordedLatestNoteID) || want.LatestEvent.App != event.App ||
			want.LatestEvent.Scope != event.Scope || want.Status != row.Status || want.EventCount != row.EventCount {
			return false
		}
	}
	return true
}

func renderDebugFollowUpPackage(report debugFollowUpPackageReport) string {
	intro := "The review and verification commands use absolute archive paths."
	if len(report.FollowUps) == 0 {
		intro = "No matching follow-up activity."
		if len(report.ArchiveIssues) > 0 {
			intro = "No follow-ups could be verified. See the archive issues below."
		}
	}
	markdown := renderDebugFollowUpHandoffMarkdown(report.debugFollowUpExportSummary, intro)
	if len(report.ArchiveIssues) == 0 {
		return markdown
	}
	var out strings.Builder
	out.WriteString(markdown)
	out.WriteString("\n## Archive issues\n\n")
	for _, issue := range report.ArchiveIssues {
		_, _ = fmt.Fprintf(&out, "- %s · %s\n", debugHandoffText(fmt.Sprintf("%q", issue.Archive)), debugHandoffText(issue.Reason))
	}
	return out.String()
}
