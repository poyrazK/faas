package main

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const debugIncidentListSchema = "gregale.debug.incident-list/v1"
const debugIncidentFollowUpsHelp = "show open investigation follow-ups oldest first"
const debugIncidentCompletedFollowUpsHelp = "show completed follow-ups newest first (requires --follow-ups)"
const debugIncidentFollowUpActivityHelp = "show follow-up activity newest first (requires --follow-ups)"
const debugIncidentFollowUpSinceHelp = "filter follow-up activity by duration or RFC3339 timestamp (requires --activity)"
const debugIncidentFollowUpUntilHelp = "exclude activity at or after this RFC3339 timestamp (requires --activity)"
const debugIncidentFollowUpSummaryHelp = "show one row per changed follow-up (requires --activity)"
const debugIncidentFollowUpExportHelp = "write the summary and incident archives to a new directory (requires --summary)"

type debugIncidentList struct {
	SchemaVersion   string                   `json:"schema_version"`
	Root            string                   `json:"root"`
	Incidents       []debugIncidentListEntry `json:"incidents"`
	Skipped         []debugIncidentListSkip  `json:"skipped,omitempty"`
	Actionable      bool                     `json:"actionable,omitempty"`
	WaitingCount    int                      `json:"waiting_count,omitempty"`
	EarliestRetryAt *time.Time               `json:"earliest_retry_at,omitempty"`
}

type debugIncidentListEntry struct {
	IncidentDir string                  `json:"incident_dir"`
	App         string                  `json:"app"`
	Scope       string                  `json:"scope,omitempty"`
	State       string                  `json:"state"`
	RecordedAt  time.Time               `json:"recorded_at"`
	Next        debugIncidentNextAction `json:"next_action"`
}

type debugIncidentListSkip struct {
	IncidentDir string `json:"incident_dir"`
	Reason      string `json:"reason"`
}

func cmdDebugIncidents(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "compare":
			return cmdDebugIncidentCompare(args[1:])
		case "export":
			return cmdDebugIncidentExport(args[1:])
		case "import":
			return cmdDebugIncidentImport(args[1:])
		case "merge":
			return cmdDebugIncidentMerge(args[1:])
		case "note":
			return cmdDebugIncidentNote(args[1:])
		}
	}
	fs := newFlagSet("debug incidents", flag.ContinueOnError)
	root := fs.String("root", ".", "directory to search (defaults to the current directory)")
	app := fs.String("app", "", "filter by saved app slug")
	environment := fs.String("environment", "", "filter by saved environment")
	actionable := fs.Bool("actionable", false, "show unresolved incidents that can be acted on now")
	followUps := fs.Bool("follow-ups", false, debugIncidentFollowUpsHelp)
	completed := fs.Bool("completed", false, debugIncidentCompletedFollowUpsHelp)
	activity := fs.Bool("activity", false, debugIncidentFollowUpActivityHelp)
	since := fs.String("since", "", debugIncidentFollowUpSinceHelp)
	until := fs.String("until", "", debugIncidentFollowUpUntilHelp)
	summary := fs.Bool("summary", false, debugIncidentFollowUpSummaryHelp)
	export := fs.String("export", "", debugIncidentFollowUpExportHelp)
	if err := fs.Parse(args); err != nil {
		return 1
	}
	var sinceInput, untilInput *string
	var exportSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "since":
			sinceInput = since
		case "until":
			untilInput = until
		case "export":
			exportSet = true
		}
	})
	if fs.NArg() != 0 || *root == "" {
		return printErr("Invalid incident list options", errors.New("use --root DIR, --app SLUG, or --environment ENV to narrow the list"))
	}
	if *actionable && *followUps {
		return printErr("Invalid incident list options", errors.New("choose either --actionable or --follow-ups"))
	}
	if *completed && !*followUps {
		return printErr("Invalid incident list options", errors.New("--completed requires --follow-ups"))
	}
	if *activity && !*followUps {
		return printErr("Invalid incident list options", errors.New("--activity requires --follow-ups"))
	}
	if *activity && *completed {
		return printErr("Invalid incident list options", errors.New("choose either --activity or --completed"))
	}
	if sinceInput != nil && !*activity {
		return printErr("Invalid incident list options", errors.New("--since requires --activity"))
	}
	if untilInput != nil && !*activity {
		return printErr("Invalid incident list options", errors.New("--until requires --activity"))
	}
	if *summary && !*activity {
		return printErr("Invalid incident list options", errors.New("--summary requires --activity"))
	}
	if exportSet && (!*summary || strings.TrimSpace(*export) == "") {
		return printErr("Invalid incident list options", errors.New("--export requires --summary and a new directory path"))
	}
	path, err := filepath.Abs(*root)
	if err != nil {
		return printErr("Could not resolve the incident search directory", err)
	}
	if *completed {
		return runDebugIncidentCompletedFollowUpList(path, *app, *environment)
	}
	if *activity {
		window, err := parseDebugFollowUpActivityWindow(sinceInput, untilInput, time.Now())
		if err != nil {
			return printErr("Invalid follow-up activity window", err)
		}
		if exportSet {
			return runDebugIncidentFollowUpExport(path, *app, *environment, window, *export)
		}
		if *summary {
			return runDebugIncidentFollowUpActivitySummary(path, *app, *environment, window)
		}
		return runDebugIncidentFollowUpActivity(path, *app, *environment, window)
	}
	if *followUps {
		return runDebugIncidentFollowUpList(path, *app, *environment)
	}
	report, err := listDebugIncidents(path, *app, *environment)
	if err != nil {
		return printErr("Could not search for saved incidents", err)
	}
	if *actionable {
		report.filterActionable(time.Now())
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	if _, err := fmt.Fprint(osStdout, renderDebugIncidentList(report)); err != nil {
		return printErr("Could not write the saved incident list", err)
	}
	return 0
}

func listDebugIncidents(path, app, environment string) (debugIncidentList, error) {
	report := debugIncidentList{
		SchemaVersion: debugIncidentListSchema, Root: path, Incidents: []debugIncidentListEntry{},
	}
	skipped, err := scanDebugIncidentDirectories(path, func(candidate string) error {
		status, err := readDebugIncidentStatus(candidate)
		if err != nil {
			return err
		}
		if (app != "" && app != status.App) || (environment != "" && environment != status.Scope) {
			return nil
		}
		report.Incidents = append(report.Incidents, debugIncidentListEntry{
			IncidentDir: candidate, App: status.App, Scope: status.Scope, State: status.State,
			RecordedAt: status.RecordedAt, Next: status.Next,
		})
		return nil
	})
	if err != nil {
		return report, err
	}
	report.Skipped = skipped
	slices.SortFunc(report.Incidents, func(a, b debugIncidentListEntry) int {
		return cmp.Or(b.RecordedAt.Compare(a.RecordedAt), cmp.Compare(a.IncidentDir, b.IncidentDir))
	})
	return report, nil
}

func scanDebugIncidentDirectories(path string, visit func(string) error) ([]debugIncidentListSkip, error) {
	dirs, err := debugIncidentDirectories(path)
	if err != nil {
		return nil, err
	}
	var skipped []debugIncidentListSkip
	for _, candidate := range dirs {
		// A bundle marker identifies a candidate. The usual incident readers
		// enforce private directories and validate the saved artifacts.
		if _, err := os.Lstat(filepath.Join(candidate, debugIncidentBundleName)); err != nil {
			if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrPermission) {
				skipped = append(skipped, debugIncidentListSkip{candidate, err.Error()})
			}
			continue
		}
		if err := visit(candidate); err != nil {
			skipped = append(skipped, debugIncidentListSkip{candidate, err.Error()})
		}
	}
	return skipped, nil
}

func (report *debugIncidentList) filterActionable(now time.Time) {
	report.Actionable = true
	incidents := report.Incidents[:0]
	for _, incident := range report.Incidents {
		if incident.State == "recovered" {
			continue
		}
		retryAt := incident.Next.RetryAt
		if retryAt != nil && retryAt.After(now) {
			report.WaitingCount++
			if report.EarliestRetryAt == nil || retryAt.Before(*report.EarliestRetryAt) {
				report.EarliestRetryAt = retryAt
			}
			continue
		}
		incidents = append(incidents, incident)
	}
	report.Incidents = incidents
}

func debugIncidentDirectories(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	dirs := []string{root}
	for _, entry := range entries {
		if entry.IsDir() {
			dirs = append(dirs, filepath.Join(root, entry.Name()))
		}
	}
	return dirs, nil
}

func renderDebugIncidentList(report debugIncidentList) string {
	var out strings.Builder
	if len(report.Incidents) == 0 {
		if report.Actionable {
			_, _ = fmt.Fprintf(&out, "No actionable saved incidents in %q.\n", report.Root)
		} else {
			_, _ = fmt.Fprintf(&out, "No matching saved incidents in %q.\n", report.Root)
		}
	}
	for i, incident := range report.Incidents {
		if i > 0 {
			_ = out.WriteByte('\n')
		}
		_, _ = fmt.Fprintf(&out, "%s (%s) — %s · %s\n  %s\n",
			incident.App, cmp.Or(incident.Scope, "exact request"), strings.ReplaceAll(incident.State, "_", " "),
			incident.RecordedAt.Format(time.RFC3339Nano), incident.IncidentDir)
		if incident.Next.RetryAt != nil {
			_, _ = fmt.Fprintf(&out, "  Eligible at %s\n", incident.Next.RetryAt.Format(time.RFC3339Nano))
		}
		_, _ = fmt.Fprintln(&out, "  Next     "+incident.Next.Command)
	}
	if report.EarliestRetryAt != nil {
		_, _ = fmt.Fprintf(&out, "\nWaiting for retry  %d · Earliest retry %s\n", report.WaitingCount,
			report.EarliestRetryAt.Format(time.RFC3339Nano))
	}
	for _, skip := range report.Skipped {
		_, _ = fmt.Fprintf(&out, "Skipped %q — %s\n", skip.IncidentDir, skip.Reason)
	}
	return mcpSafeTerminalText(out.String())
}
