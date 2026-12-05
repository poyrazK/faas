package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

const debugIncidentFollowUpListSchema = "gregale.debug.incident-follow-ups/v1"

type debugIncidentFollowUpList struct {
	SchemaVersion string                  `json:"schema_version"`
	Root          string                  `json:"root"`
	OpenFollowUps []debugIncidentFollowUp `json:"open_follow_ups"`
	Skipped       []debugIncidentListSkip `json:"skipped,omitempty"`
}

type debugIncidentCompletedFollowUpList struct {
	SchemaVersion      string                           `json:"schema_version"`
	Root               string                           `json:"root"`
	CompletedFollowUps []debugIncidentCompletedFollowUp `json:"completed_follow_ups"`
	Skipped            []debugIncidentListSkip          `json:"skipped,omitempty"`
}

type debugIncidentFollowUpEntry struct {
	IncidentDir    string    `json:"incident_dir"`
	App            string    `json:"app"`
	Scope          string    `json:"scope,omitempty"`
	NoteID         string    `json:"note_id"`
	Text           string    `json:"text"`
	RecordedAt     time.Time `json:"recorded_at"`
	HandoffCommand string    `json:"handoff_command"`
	ReviewCommand  string    `json:"review_command"`
}

type debugIncidentFollowUp struct {
	debugIncidentFollowUpEntry
	ProgressCount  int                      `json:"progress_count"`
	LatestProgress *debugFollowUpListResult `json:"latest_progress,omitempty"`
	Reopening      *debugFollowUpListResult `json:"reopening,omitempty"`
}

type debugIncidentCompletedFollowUp struct {
	debugIncidentFollowUpEntry
	Completion debugFollowUpListResult `json:"completion"`
}

type debugFollowUpListResult struct {
	NoteID              string    `json:"note_id"`
	Text                string    `json:"text"`
	RecordedAt          time.Time `json:"recorded_at"`
	FromResult          string    `json:"from_result,omitempty"`
	Reopens             string    `json:"reopens,omitempty"`
	VerificationSHA256  string    `json:"verification_sha256,omitempty"`
	VerificationCommand string    `json:"verification_command,omitempty"`
}

func runDebugIncidentFollowUpList(path, app, environment string) int {
	report, err := listDebugIncidentFollowUps(path, app, environment)
	if err != nil {
		return printErr("Could not search for open follow-ups", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	if _, err := fmt.Fprint(osStdout, renderDebugIncidentFollowUpList(report)); err != nil {
		return printErr("Could not write the follow-up list", err)
	}
	return 0
}

func scanDebugIncidentFollowUps(path, app, environment string, visit func(string, debugBundleReview, []debugHandoffNote)) ([]debugIncidentListSkip, error) {
	return scanDebugIncidentDirectories(path, func(candidate string) error {
		dir, err := openDebugIncidentDirectory(candidate, false)
		if err != nil {
			return err
		}
		defer func() { _ = dir.root.Close() }()
		incident, err := dir.readBundleReview(debugIncidentBundleName)
		if err != nil {
			return err
		}
		if (app != "" && app != incident.App) || (environment != "" && environment != incident.Scope) {
			return nil
		}
		notes, err := dir.readNotes(incident)
		if err != nil {
			return err
		}
		visit(candidate, incident, notes)
		return nil
	})
}

func newDebugIncidentFollowUpEntry(path string, incident debugBundleReview, note debugHandoffNote) debugIncidentFollowUpEntry {
	handoff := "gregale debug handoff --incident-dir " + recoveryArgument(path)
	return debugIncidentFollowUpEntry{
		IncidentDir: path, App: incident.App, Scope: incident.Scope, NoteID: note.NoteID,
		Text: note.Text, RecordedAt: note.RecordedAt,
		HandoffCommand: handoff, ReviewCommand: handoff + " --follow-up " + note.NoteID,
	}
}

func summarizeDebugFollowUpResult(path string, note debugHandoffNote) debugFollowUpListResult {
	result := debugFollowUpListResult{
		NoteID: note.NoteID, Text: note.Text, RecordedAt: note.RecordedAt, FromResult: note.FromResult,
		Reopens: note.Reopens, VerificationSHA256: note.VerificationSHA256,
	}
	if result.VerificationSHA256 == "" && note.Source != nil && note.Source.Kind == "verification_report" {
		result.VerificationSHA256 = strings.ToLower(note.Source.SHA256)
	}
	if result.VerificationSHA256 != "" {
		result.VerificationCommand = "gregale debug verify --incident-dir " + recoveryArgument(path) + " --verification-sha256 " + result.VerificationSHA256
	}
	return result
}

func listDebugIncidentFollowUps(path, app, environment string) (debugIncidentFollowUpList, error) {
	report := debugIncidentFollowUpList{
		SchemaVersion: debugIncidentFollowUpListSchema, Root: path, OpenFollowUps: []debugIncidentFollowUp{},
	}
	skipped, err := scanDebugIncidentFollowUps(path, app, environment, func(candidate string, incident debugBundleReview, notes []debugHandoffNote) {
		openRows := make(map[string]int)
		for _, note := range openDebugFollowUps(notes) {
			openRows[note.NoteID] = len(report.OpenFollowUps)
			row := debugIncidentFollowUp{
				debugIncidentFollowUpEntry: newDebugIncidentFollowUpEntry(candidate, incident, note),
			}
			if note.reopening != nil {
				row.Reopening = new(summarizeDebugFollowUpResult(candidate, *note.reopening))
			}
			report.OpenFollowUps = append(report.OpenFollowUps, row)
		}
		// Saved notes are ordered newest first, so the first result for each step is its latest.
		for _, note := range notes {
			index, open := openRows[note.ForFollowUp]
			if !open {
				continue
			}
			row := &report.OpenFollowUps[index]
			row.ProgressCount++
			if row.LatestProgress == nil {
				row.LatestProgress = new(summarizeDebugFollowUpResult(candidate, note))
			}
		}
	})
	if err != nil {
		return report, err
	}
	report.Skipped = skipped
	slices.SortFunc(report.OpenFollowUps, func(a, b debugIncidentFollowUp) int {
		return cmp.Or(a.RecordedAt.Compare(b.RecordedAt), cmp.Compare(a.IncidentDir, b.IncidentDir), cmp.Compare(a.NoteID, b.NoteID))
	})
	return report, nil
}

func runDebugIncidentCompletedFollowUpList(path, app, environment string) int {
	report, err := listDebugIncidentCompletedFollowUps(path, app, environment)
	if err != nil {
		return printErr("Could not search for completed follow-ups", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	if _, err := fmt.Fprint(osStdout, renderDebugIncidentCompletedFollowUpList(report)); err != nil {
		return printErr("Could not write the completed follow-up list", err)
	}
	return 0
}

func listDebugIncidentCompletedFollowUps(path, app, environment string) (debugIncidentCompletedFollowUpList, error) {
	report := debugIncidentCompletedFollowUpList{
		SchemaVersion: debugIncidentFollowUpListSchema, Root: path, CompletedFollowUps: []debugIncidentCompletedFollowUp{},
	}
	skipped, err := scanDebugIncidentFollowUps(path, app, environment, func(candidate string, incident debugBundleReview, notes []debugHandoffNote) {
		states := debugFollowUpStates(notes)
		for _, note := range notes {
			state := states[note.NoteID]
			if state.completed() {
				report.CompletedFollowUps = append(report.CompletedFollowUps, debugIncidentCompletedFollowUp{
					debugIncidentFollowUpEntry: newDebugIncidentFollowUpEntry(candidate, incident, note),
					Completion:                 summarizeDebugFollowUpResult(candidate, *state.completion),
				})
			}
		}
	})
	if err != nil {
		return report, err
	}
	report.Skipped = skipped
	slices.SortFunc(report.CompletedFollowUps, func(a, b debugIncidentCompletedFollowUp) int {
		return cmp.Or(b.Completion.RecordedAt.Compare(a.Completion.RecordedAt), cmp.Compare(a.IncidentDir, b.IncidentDir), cmp.Compare(a.NoteID, b.NoteID))
	})
	return report, nil
}

func renderDebugIncidentFollowUpList(report debugIncidentFollowUpList) string {
	var out strings.Builder
	if len(report.OpenFollowUps) == 0 {
		_, _ = fmt.Fprintf(&out, "No open follow-ups in %q.\n", report.Root)
	}
	indent := strings.NewReplacer("\r", " ", "\n", "\n  ")
	for i, followUp := range report.OpenFollowUps {
		if i > 0 {
			_ = out.WriteByte('\n')
		}
		_, _ = fmt.Fprintf(&out, "%s (%s) · %s\n  %s\n  ID  %s\n",
			followUp.App, cmp.Or(followUp.Scope, "exact request"), followUp.RecordedAt.Format(time.RFC3339Nano),
			indent.Replace(followUp.Text), followUp.NoteID)
		if reopening := followUp.Reopening; reopening != nil {
			_, _ = fmt.Fprintf(&out, "  Reopened  %s · %s\n", reopening.RecordedAt.Format(time.RFC3339Nano), indent.Replace(reopening.Text))
		}
		if progress := followUp.LatestProgress; progress != nil {
			_, _ = fmt.Fprintf(&out, "  Latest progress  %s · %s\n", progress.RecordedAt.Format(time.RFC3339Nano), indent.Replace(progress.Text))
			if progress.VerificationCommand != "" {
				_, _ = fmt.Fprintln(&out, "  Open verification  "+progress.VerificationCommand)
			}
		} else {
			_, _ = fmt.Fprintln(&out, "  No progress recorded")
		}
		_, _ = fmt.Fprintln(&out, "  Review follow-up  "+followUp.ReviewCommand)
	}
	for _, skip := range report.Skipped {
		_, _ = fmt.Fprintf(&out, "Skipped %q — %s\n", skip.IncidentDir, skip.Reason)
	}
	return mcpSafeTerminalText(out.String())
}

func renderDebugIncidentCompletedFollowUpList(report debugIncidentCompletedFollowUpList) string {
	var out strings.Builder
	if len(report.CompletedFollowUps) == 0 {
		_, _ = fmt.Fprintf(&out, "No completed follow-ups in %q.\n", report.Root)
	}
	indent := strings.NewReplacer("\r", " ", "\n", "\n  ")
	for i, followUp := range report.CompletedFollowUps {
		if i > 0 {
			_ = out.WriteByte('\n')
		}
		_, _ = fmt.Fprintf(&out, "%s (%s) · %s\n  %s\n  ID  %s\n  Completion  %s\n",
			followUp.App, cmp.Or(followUp.Scope, "exact request"), followUp.Completion.RecordedAt.Format(time.RFC3339Nano),
			indent.Replace(followUp.Text), followUp.NoteID, indent.Replace(followUp.Completion.Text))
		if command := followUp.Completion.VerificationCommand; command != "" {
			_, _ = fmt.Fprintln(&out, "  Open verification  "+command)
		}
		_, _ = fmt.Fprintln(&out, "  Review follow-up  "+followUp.ReviewCommand)
	}
	for _, skip := range report.Skipped {
		_, _ = fmt.Fprintf(&out, "Skipped %q — %s\n", skip.IncidentDir, skip.Reason)
	}
	return mcpSafeTerminalText(out.String())
}
