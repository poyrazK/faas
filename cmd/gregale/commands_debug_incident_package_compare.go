package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

const debugIncidentPackageComparisonSchema = "gregale.debug.incident-package-comparison/v1"

type debugIncidentPackageComparison struct {
	SchemaVersion string                                `json:"schema_version"`
	Package       string                                `json:"package"`
	Root          string                                `json:"root"`
	Archives      []debugIncidentPackageComparisonEntry `json:"archives"`
}

type debugIncidentPackageComparisonEntry struct {
	Archive     string                            `json:"archive"`
	ArchivePath string                            `json:"archive_path,omitempty"`
	App         string                            `json:"app,omitempty"`
	Scope       string                            `json:"scope,omitempty"`
	Status      string                            `json:"status"`
	IncidentDir string                            `json:"incident_dir,omitempty"`
	Selection   *debugIncidentComparisonSelection `json:"selection,omitempty"`
	MergePlan   *debugIncidentMergePreview        `json:"merge_plan,omitempty"`
	Next        *debugIncidentComparisonAction    `json:"next_action,omitempty"`
	Error       string                            `json:"error,omitempty"`
}

func runDebugIncidentPackageComparison(directory, searchRoot string) int {
	root, manifest, err := openDebugFollowUpPackage(directory)
	if err != nil {
		return printErr("Could not open the shift handoff", err)
	}
	defer func() { _ = root.Close() }()
	path, err := filepath.Abs(searchRoot)
	if err != nil {
		return printErr("Could not resolve the incident search directory", err)
	}
	matches, err := indexDebugIncidentCaptures(path)
	if err != nil {
		return printErr("Could not search for saved incidents", err)
	}
	report := debugIncidentPackageComparison{
		SchemaVersion: debugIncidentPackageComparisonSchema,
		Package:       root.Name(),
		Root:          path,
		Archives:      []debugIncidentPackageComparisonEntry{},
	}
	exit := 0
	visitDebugFollowUpPackageArchives(root, manifest, func(name string, archive debugFollowUpPackageArchive, err error) {
		entry := debugIncidentPackageComparisonEntry{Archive: name}
		if err != nil {
			entry.Status, entry.Error = "invalid_archive", err.Error()
		} else {
			entry = compareDebugIncidentPackageArchive(name, archive, path, matches)
		}
		switch entry.Status {
		case "invalid_archive", "multiple_matches", "conflict", "local_error":
			exit = 1
		}
		report.Archives = append(report.Archives, entry)
	})
	if jsonOutput {
		if code := jsonOut(writeJSON(report)); code != 0 {
			return code
		}
	} else if _, err := fmt.Fprint(osStdout, renderDebugIncidentPackageComparison(report)); err != nil {
		return printErr("Could not write the package comparison", err)
	}
	return exit
}

func compareDebugIncidentPackageArchive(name string, archive debugFollowUpPackageArchive, root string, matches map[string][]string) debugIncidentPackageComparisonEntry {
	selection := debugIncidentComparisonSelectionForArchive(root, matches, archive.archive)
	entry := debugIncidentPackageComparisonEntry{
		Archive: name, ArchivePath: archive.path, App: archive.handoff.Incident.App, Scope: archive.handoff.Incident.Scope,
		Selection: &selection,
	}
	if selection.Status != "matched" {
		next := nextDebugIncidentSelectionAction(archive.path, selection)
		entry.Status, entry.Next = selection.Status, &next
		return entry
	}
	entry.IncidentDir = selection.Candidates[0]
	comparison, err := compareDebugIncidentDirectory(entry.IncidentDir, archive.path, archive.archive, archive.handoff, &selection)
	if err != nil {
		entry.Status, entry.Error = "local_error", err.Error()
		return entry
	}
	entry.MergePlan, entry.Next = &comparison.MergePlan, &comparison.Next
	switch {
	case len(comparison.MergePlan.Conflicts) > 0:
		entry.Status = "conflict"
	case comparison.Next.Kind == "merge":
		entry.Status = "merge_available"
	default:
		entry.Status = "up_to_date"
		entry.Next.Summary = "The local incident is up to date with this archive."
	}
	return entry
}

func renderDebugIncidentPackageComparison(report debugIncidentPackageComparison) string {
	var out strings.Builder
	_, _ = fmt.Fprintf(&out, "Shift handoff %q\nLocal search %q\n", report.Package, report.Root)
	if len(report.Archives) == 0 {
		_, _ = fmt.Fprintln(&out, "\nThe handoff has no incident archives.")
	}
	for _, entry := range report.Archives {
		_, _ = fmt.Fprintf(&out, "\n%q · %s\n", entry.Archive, strings.ReplaceAll(entry.Status, "_", " "))
		if entry.App != "" {
			target := entry.App
			if entry.Scope != "" {
				target += " (" + entry.Scope + ")"
			}
			_, _ = fmt.Fprintln(&out, "  "+target)
		}
		if entry.IncidentDir != "" {
			_, _ = fmt.Fprintf(&out, "  Local incident  %q\n", entry.IncidentDir)
		}
		if entry.Status == "multiple_matches" {
			for _, path := range entry.Selection.Candidates {
				_, _ = fmt.Fprintf(&out, "  Candidate  %q\n", path)
			}
		}
		if plan := entry.MergePlan; plan != nil {
			if plan.WouldAddBaseline {
				_, _ = fmt.Fprintln(&out, "  Completed baseline eligible to add")
			}
			for _, name := range plan.WouldAdd {
				_, _ = fmt.Fprintf(&out, "  Eligible to add  %q\n", name)
			}
			for _, conflict := range plan.Conflicts {
				_, _ = fmt.Fprintf(&out, "  Conflict  %s\n", conflict.Error())
			}
		}
		if entry.Error != "" {
			_, _ = fmt.Fprintln(&out, "  "+entry.Error)
		}
		if entry.Next != nil {
			_, _ = fmt.Fprintln(&out, "  "+entry.Next.Summary)
			if entry.Next.Command != "" {
				_, _ = fmt.Fprintln(&out, "  "+entry.Next.Command)
			}
		}
	}
	return mcpSafeTerminalText(out.String())
}
