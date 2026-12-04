package main

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

const debugFollowUpReviewSchema = "gregale.debug.follow-up-review/v1"

type debugFollowUpReview struct {
	SchemaVersion string                      `json:"schema_version"`
	IncidentDir   string                      `json:"incident_dir,omitempty"`
	Archive       string                      `json:"archive,omitempty"`
	App           string                      `json:"app"`
	Scope         string                      `json:"scope,omitempty"`
	Status        string                      `json:"status"`
	Until         *time.Time                  `json:"until,omitempty"`
	FollowUp      debugHandoffNote            `json:"follow_up"`
	Results       []debugFollowUpReviewResult `json:"results"`
	Actions       []debugFollowUpAction       `json:"actions,omitempty"`
}

type debugFollowUpReviewResult struct {
	debugHandoffNote
	CompleteAction *debugFollowUpAction `json:"complete_action,omitempty"`
}

type debugFollowUpAction struct {
	Kind  string   `json:"kind"`
	Label string   `json:"label"`
	Args  []string `json:"args"`
}

func (action debugFollowUpAction) command() string {
	args := make([]string, len(action.Args))
	for i, arg := range action.Args {
		args[i] = recoveryArgument(arg)
	}
	return "gregale " + strings.Join(args, " ")
}

func writeDebugFollowUpReview(report debugHandoffReport, selector, path, noteID string, until *time.Time) int {
	notes := debugFollowUpNotesBefore(report.Notes, until)
	isFollowUpResult := func(note debugHandoffNote) bool {
		return note.followUpTarget() == noteID || note.reopenedFollowUpID == noteID
	}
	index := slices.IndexFunc(report.Notes, func(note debugHandoffNote) bool {
		return note.Kind == "next_step" && note.NoteID == noteID
	})
	// An in-window result can reference a next step from a faster clock.
	if index < 0 || (until != nil && !report.Notes[index].RecordedAt.Before(*until) && !slices.ContainsFunc(notes, isFollowUpResult)) {
		if until != nil {
			return printErr("Could not open the follow-up", fmt.Errorf("no next-step note with ID %s before %s in this incident", noteID, until.Format(time.RFC3339Nano)))
		}
		return printErr("Could not open the follow-up", fmt.Errorf("no next-step note with ID %s in this incident", noteID))
	}
	review := debugFollowUpReview{
		SchemaVersion: debugFollowUpReviewSchema, App: report.Incident.App, Scope: report.Incident.Scope,
		Status: "open", Until: until, FollowUp: report.Notes[index], Results: []debugFollowUpReviewResult{},
	}
	switch selector {
	case "--incident-dir":
		review.IncidentDir = path
	case "--archive":
		review.Archive = path
	}
	review.FollowUp.setCommands(selector, path)
	state := debugFollowUpStates(notes)[noteID]
	if state.completed() {
		review.Status = "completed"
	}
	for _, note := range notes {
		if isFollowUpResult(note) {
			note.setCommands(selector, path)
			review.Results = append(review.Results, debugFollowUpReviewResult{debugHandoffNote: note})
		}
	}
	if review.IncidentDir != "" && until == nil {
		baseArgs := []string{"debug", "incidents", "note", "--incident-dir", review.IncidentDir}
		if state.completed() {
			review.Actions = []debugFollowUpAction{{
				Kind: "reopen_follow_up", Label: "Reopen follow-up",
				Args: append(baseArgs, "--reopens", state.completion.NoteID),
			}}
		} else {
			args := append(slices.Clone(baseArgs), "--kind", "test_result")
			review.Actions = []debugFollowUpAction{
				{Kind: "record_progress", Label: "Record progress", Args: append(slices.Clone(args), "--for-follow-up", noteID)},
				{Kind: "complete_follow_up", Label: "Complete follow-up", Args: append(slices.Clone(args), "--completes", noteID)},
			}
			for i := range review.Results {
				result := &review.Results[i]
				if result.ForFollowUp == noteID {
					result.CompleteAction = &debugFollowUpAction{
						Kind: "complete_from_result", Label: "Complete using this result",
						Args: append(slices.Clone(baseArgs), "--completes", noteID, "--from-result", result.NoteID),
					}
				}
			}
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(review))
	}
	if _, err := fmt.Fprint(osStdout, renderDebugFollowUpReview(review)); err != nil {
		return printErr("Could not write the follow-up review", err)
	}
	return 0
}

func renderDebugFollowUpReview(review debugFollowUpReview) string {
	var out strings.Builder
	_, _ = fmt.Fprintf(&out, "# Follow-up for %s (%s)\n\n", debugHandoffText(review.App), debugHandoffText(cmp.Or(review.Scope, "exact request")))
	_, _ = fmt.Fprintf(&out, "- **Status** %s\n- **ID** `%s`\n- **Recorded at** %s\n",
		review.Status, review.FollowUp.NoteID, review.FollowUp.RecordedAt.Format(time.RFC3339))
	if review.Until != nil {
		_, _ = fmt.Fprintln(&out, "- **Historical review** before "+review.Until.Format(time.RFC3339Nano))
	}
	_, _ = fmt.Fprintf(&out, "\n## Next step\n\n- %s\n", debugHandoffText(review.FollowUp.Text))
	renderDebugHandoffNoteLinks(&out, review.FollowUp)
	if len(review.Results) > 0 {
		_, _ = fmt.Fprint(&out, "\n## Follow-up history\n\n")
		for _, note := range review.Results {
			label := "Progress"
			if note.Completes != "" {
				label = "Completion"
			} else if note.Reopens != "" {
				label = "Reopened"
			}
			_, _ = fmt.Fprintf(&out, "- **%s** · %s · %s\n", label, note.RecordedAt.Format(time.RFC3339), debugHandoffText(note.Text))
			if note.FromResult != "" {
				_, _ = fmt.Fprintf(&out, "  Used saved result `%s`\n", note.FromResult)
			}
			if note.Reopens != "" {
				_, _ = fmt.Fprintf(&out, "  Reopened completion `%s`\n", note.Reopens)
			}
			renderDebugHandoffNoteLinks(&out, note.debugHandoffNote)
			if action := note.CompleteAction; action != nil {
				_, _ = fmt.Fprintf(&out, "  **%s** %s\n", action.Label, debugHandoffEvidenceCommand(action.command()))
			}
		}
	}
	if len(review.Actions) > 0 {
		textFlag := ` --text="$RESULT"`
		if review.Status == "completed" {
			textFlag = ` --text="$REASON"`
			_, _ = fmt.Fprint(&out, "\n## Actions\n\nSet `REASON` to why the follow-up should reopen.\n\n")
		} else {
			_, _ = fmt.Fprint(&out, "\n## Record a result\n\nSet `RESULT` to your test result, then choose a command.\n\n")
		}
		for _, action := range review.Actions {
			command := action.command() + textFlag
			_, _ = fmt.Fprintf(&out, "- **%s** %s\n", action.Label, debugHandoffEvidenceCommand(command))
		}
	}
	return out.String()
}
