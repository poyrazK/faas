package main

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

type debugIncidentFollowUpActivityList struct {
	SchemaVersion string `json:"schema_version"`
	Root          string `json:"root"`
	debugFollowUpActivityWindow
	Activity []debugIncidentFollowUpActivity `json:"activity"`
	Skipped  []debugIncidentListSkip         `json:"skipped,omitempty"`
}

type debugFollowUpActivityWindow struct {
	Since *time.Time `json:"since,omitempty"`
	Until *time.Time `json:"until,omitempty"`
}

type debugIncidentFollowUpActivity struct {
	debugFollowUpListResult
	IncidentDir    string `json:"incident_dir,omitempty"`
	Archive        string `json:"archive,omitempty"`
	App            string `json:"app"`
	Scope          string `json:"scope,omitempty"`
	Kind           string `json:"kind"`
	FollowUpNoteID string `json:"follow_up_note_id"`
	FollowUpText   string `json:"follow_up_text"`
	ReviewCommand  string `json:"review_command"`
	transitionAt   time.Time
}

var debugFollowUpActivityLabels = map[string]string{
	"opened": "Opened", "progress": "Progress", "completed": "Completed", "reopened": "Reopened",
}

func parseDebugFollowUpActivityWindow(sinceInput, untilInput *string, now time.Time) (debugFollowUpActivityWindow, error) {
	var window debugFollowUpActivityWindow
	anchor := now
	if untilInput != nil {
		until, err := parseDebugFollowUpUntil(*untilInput)
		if err != nil {
			return window, err
		}
		anchor = until
		window.Until = &until
	}
	if sinceInput != nil {
		since, err := parseDebugFollowUpActivitySince(*sinceInput, anchor)
		if err != nil {
			return window, err
		}
		if window.Until != nil && window.Until.Before(since) {
			return window, errors.New("--until must be at or after --since")
		}
		window.Since = &since
	}
	return window, nil
}

func parseDebugFollowUpUntil(raw string) (time.Time, error) {
	until, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return time.Time{}, errors.New("--until requires an RFC3339 timestamp")
	}
	return until.UTC(), nil
}

func parseDebugFollowUpActivitySince(raw string, anchor time.Time) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	if cutoff, err := time.Parse(time.RFC3339Nano, raw); err == nil {
		return cutoff.UTC(), nil
	}
	lookback, err := parsePositiveLogsDuration(raw)
	if err != nil {
		return time.Time{}, errors.New("--since requires a positive duration (for example 24h) or an RFC3339 timestamp")
	}
	return anchor.UTC().Add(-lookback), nil
}

func (window debugFollowUpActivityWindow) title(label string) string {
	if window.Since == nil && window.Until == nil {
		return ""
	}
	if window.Since != nil {
		label += " since " + window.Since.Format(time.RFC3339Nano)
	}
	if window.Until != nil {
		label += " before " + window.Until.Format(time.RFC3339Nano)
	}
	return label
}

func runDebugIncidentFollowUpActivity(path, app, environment string, window debugFollowUpActivityWindow) int {
	report, err := listDebugIncidentFollowUpActivity(path, app, environment, window)
	if err != nil {
		return printErr("Could not search follow-up activity", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	if _, err := fmt.Fprint(osStdout, renderDebugIncidentFollowUpActivity(report)); err != nil {
		return printErr("Could not write the follow-up activity", err)
	}
	return 0
}

func listDebugIncidentFollowUpActivity(path, app, environment string, window debugFollowUpActivityWindow) (debugIncidentFollowUpActivityList, error) {
	report := debugIncidentFollowUpActivityList{
		SchemaVersion: debugIncidentFollowUpListSchema, Root: path,
		debugFollowUpActivityWindow: window, Activity: []debugIncidentFollowUpActivity{},
	}
	skipped, err := scanDebugIncidentFollowUpActivity(path, app, environment, window, func(_ []debugHandoffNote, events []debugIncidentFollowUpActivity) {
		report.Activity = append(report.Activity, events...)
	})
	if err != nil {
		return report, err
	}
	report.Skipped = skipped
	slices.SortFunc(report.Activity, compareDebugFollowUpActivity)
	return report, nil
}

func compareDebugFollowUpActivity(a, b debugIncidentFollowUpActivity) int {
	return cmp.Or(b.RecordedAt.Compare(a.RecordedAt),
		cmp.Compare(cmp.Or(a.IncidentDir, a.Archive), cmp.Or(b.IncidentDir, b.Archive)), cmp.Compare(a.NoteID, b.NoteID))
}

func scanDebugIncidentFollowUpActivity(path, app, environment string, window debugFollowUpActivityWindow, visit func([]debugHandoffNote, []debugIncidentFollowUpActivity)) ([]debugIncidentListSkip, error) {
	return scanDebugIncidentFollowUps(path, app, environment, func(candidate string, incident debugBundleReview, notes []debugHandoffNote) {
		// Keep the history before the end for status, even when it predates --since.
		notes = debugFollowUpNotesBefore(notes, window.Until)
		visit(notes, debugFollowUpActivityEvents(candidate, incident, notes, window))
	})
}

func debugFollowUpReviewCommand(selector, path, noteID string, until *time.Time) string {
	command := "gregale debug handoff " + selector + " " + recoveryArgument(path) + " --follow-up " + noteID
	if until != nil {
		command += " --until " + recoveryArgument(until.Format(time.RFC3339Nano))
	}
	return command
}

func debugFollowUpActivityEvents(path string, incident debugBundleReview, notes []debugHandoffNote, window debugFollowUpActivityWindow) []debugIncidentFollowUpActivity {
	var events []debugIncidentFollowUpActivity
	for _, note := range notes {
		if window.Since != nil && note.RecordedAt.Before(*window.Since) {
			break
		}
		stepID, stepText := note.followUpTarget(), note.followUpStep
		var kind string
		switch {
		case note.Kind == "next_step":
			kind, stepID, stepText = "opened", note.NoteID, note.Text
		case note.ForFollowUp != "":
			kind = "progress"
		case note.Completes != "":
			kind = "completed"
		case note.Reopens != "":
			kind, stepID = "reopened", note.reopenedFollowUpID
		default:
			continue
		}
		events = append(events, debugIncidentFollowUpActivity{
			debugFollowUpListResult: summarizeDebugFollowUpResult(path, note),
			IncidentDir:             path, App: incident.App, Scope: incident.Scope, Kind: kind,
			FollowUpNoteID: stepID, FollowUpText: stepText,
			ReviewCommand: debugFollowUpReviewCommand("--incident-dir", path, stepID, window.Until),
			transitionAt:  note.transitionTime(),
		})
	}
	return events
}
func renderDebugIncidentFollowUpActivity(report debugIncidentFollowUpActivityList) string {
	var out strings.Builder
	if heading := report.title("Follow-up activity"); heading != "" {
		_, _ = fmt.Fprintln(&out, heading)
	}
	if len(report.Activity) == 0 {
		_, _ = fmt.Fprintf(&out, "No matching follow-up activity in %q.\n", report.Root)
	}
	indent := strings.NewReplacer("\r", " ", "\n", "\n  ")
	for i, event := range report.Activity {
		if i > 0 {
			_ = out.WriteByte('\n')
		}
		_, _ = fmt.Fprintf(&out, "%s · %s (%s) · %s\n  %s\n",
			event.RecordedAt.Format(time.RFC3339Nano), event.App, cmp.Or(event.Scope, "exact request"), debugFollowUpActivityLabels[event.Kind], indent.Replace(event.FollowUpText))
		if event.Kind != "opened" {
			_, _ = fmt.Fprintln(&out, "  "+indent.Replace(event.Text))
		}
		if event.VerificationCommand != "" {
			_, _ = fmt.Fprintln(&out, "  Open verification  "+event.VerificationCommand)
		}
		_, _ = fmt.Fprintln(&out, "  Review follow-up  "+event.ReviewCommand)
	}
	for _, skip := range report.Skipped {
		_, _ = fmt.Fprintf(&out, "Skipped %q — %s\n", skip.IncidentDir, skip.Reason)
	}
	return mcpSafeTerminalText(out.String())
}
