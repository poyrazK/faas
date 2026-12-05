package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

type debugIncidentFollowUpActivitySummary struct {
	SchemaVersion string `json:"schema_version"`
	Root          string `json:"root"`
	debugFollowUpActivityWindow
	FollowUps []debugFollowUpActivitySummaryRow `json:"follow_ups"`
	Skipped   []debugIncidentListSkip           `json:"skipped,omitempty"`
}

type debugFollowUpActivitySummaryRow struct {
	Status               string                        `json:"status"`
	EventCount           int                           `json:"event_count"`
	LatestEvent          debugIncidentFollowUpActivity `json:"latest_event"`
	VerificationSHA256   string                        `json:"verification_sha256,omitempty"`
	VerificationCommand  string                        `json:"verification_command,omitempty"`
	recordedLatestNoteID string
}

func runDebugIncidentFollowUpActivitySummary(path, app, environment string, window debugFollowUpActivityWindow) int {
	report, err := listDebugIncidentFollowUpActivitySummary(path, app, environment, window)
	if err != nil {
		return printErr("Could not summarize follow-up activity", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	if _, err := fmt.Fprint(osStdout, renderDebugIncidentFollowUpActivitySummary(report)); err != nil {
		return printErr("Could not write the follow-up summary", err)
	}
	return 0
}

func listDebugIncidentFollowUpActivitySummary(path, app, environment string, window debugFollowUpActivityWindow) (debugIncidentFollowUpActivitySummary, error) {
	report := debugIncidentFollowUpActivitySummary{
		SchemaVersion: debugIncidentFollowUpListSchema, Root: path,
		debugFollowUpActivityWindow: window, FollowUps: []debugFollowUpActivitySummaryRow{},
	}
	skipped, err := scanDebugIncidentFollowUpActivity(path, app, environment, window, func(notes []debugHandoffNote, events []debugIncidentFollowUpActivity) {
		report.appendIncident(notes, events)
	})
	if err != nil {
		return report, err
	}
	report.Skipped = skipped
	report.sortRows()
	return report, nil
}

func (report *debugIncidentFollowUpActivitySummary) appendIncident(notes []debugHandoffNote, events []debugIncidentFollowUpActivity) {
	if len(events) == 0 {
		return
	}
	states := debugFollowUpStates(notes)
	indexByStep := make(map[string]int)
	verificationOrder := make(map[string]time.Time)
	// Activity is selected and ordered by recording time. A follow-up can
	// still have a causally later result from a slower clock.
	for _, event := range events {
		index, found := indexByStep[event.FollowUpNoteID]
		if !found {
			status := "open"
			if states[event.FollowUpNoteID].completed() {
				status = "completed"
			}
			index = len(report.FollowUps)
			indexByStep[event.FollowUpNoteID] = index
			report.FollowUps = append(report.FollowUps, debugFollowUpActivitySummaryRow{
				Status: status, LatestEvent: event, recordedLatestNoteID: event.NoteID,
			})
		}
		row := &report.FollowUps[index]
		// Every update references the opening, including progress notes
		// recorded on a peer whose clock was behind the opener's.
		if event.Kind != "opened" &&
			(row.LatestEvent.Kind == "opened" || event.transitionAt.After(row.LatestEvent.transitionAt)) {
			row.LatestEvent = event
		}
		row.EventCount++
		if event.VerificationCommand != "" &&
			(row.VerificationCommand == "" || event.transitionAt.After(verificationOrder[event.FollowUpNoteID])) {
			row.VerificationSHA256 = event.VerificationSHA256
			row.VerificationCommand = event.VerificationCommand
			verificationOrder[event.FollowUpNoteID] = event.transitionAt
		}
	}
}

func (report *debugIncidentFollowUpActivitySummary) sortRows() {
	slices.SortFunc(report.FollowUps, func(a, b debugFollowUpActivitySummaryRow) int {
		return compareDebugFollowUpActivity(a.LatestEvent, b.LatestEvent)
	})
}

func renderDebugIncidentFollowUpActivitySummary(report debugIncidentFollowUpActivitySummary) string {
	var out strings.Builder
	if heading := report.title("Follow-up summary"); heading != "" {
		_, _ = fmt.Fprintln(&out, heading)
	}
	if len(report.FollowUps) == 0 {
		_, _ = fmt.Fprintf(&out, "No matching follow-up activity in %q.\n", report.Root)
	}
	indent := strings.NewReplacer("\r", " ", "\n", "\n  ")
	for i, row := range report.FollowUps {
		if i > 0 {
			_ = out.WriteByte('\n')
		}
		event := row.LatestEvent
		_, _ = fmt.Fprintf(&out, "%s (%s) · %s · %d change%s\n  %s\n",
			event.App, cmp.Or(event.Scope, "exact request"), row.Status, row.EventCount, pluralOne(row.EventCount), indent.Replace(event.FollowUpText))
		_, _ = fmt.Fprintf(&out, "  Latest update  %s · %s", event.RecordedAt.Format(time.RFC3339Nano), debugFollowUpActivityLabels[event.Kind])
		if event.Kind != "opened" {
			_, _ = fmt.Fprint(&out, " · "+indent.Replace(event.Text))
		}
		_ = out.WriteByte('\n')
		if row.VerificationCommand != "" {
			_, _ = fmt.Fprintln(&out, "  Open verification  "+row.VerificationCommand)
		}
		_, _ = fmt.Fprintln(&out, "  Review follow-up  "+event.ReviewCommand)
	}
	for _, skip := range report.Skipped {
		_, _ = fmt.Fprintf(&out, "Skipped %q — %s\n", skip.IncidentDir, skip.Reason)
	}
	return mcpSafeTerminalText(out.String())
}
