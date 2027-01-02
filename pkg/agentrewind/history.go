// adr: 20261224211500

// Package agentrewind reads the steps a run can be taken back to, suggests one
// for a run that went wrong, and compares a run with the one it continued. The
// CLI and the MCP server share it.
package agentrewind

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Step is one step a run can be taken back to.
type Step struct {
	Step int `json:"step"`
	// At is when the step's model call ended, and Tools what the run called
	// after it and before its next model call.
	At    *time.Time `json:"at,omitempty"`
	Model string     `json:"model,omitempty"`
	Tools []string   `json:"tools"`
	// Refused is why Gregale refused the step's model call, if it did.
	Refused string `json:"refused,omitempty"`
}

// History is a run with the timeline of its last attempt.
type History struct {
	Run    api.AgentRun
	Events []api.AgentRunEvent
	// Dropped: the timeline left events out.
	Dropped bool
}

// eventData is what the steps need of the timeline's event metadata.
type eventData struct {
	Attempt        int    `json:"attempt"`
	Tool           string `json:"tool"`
	Status         string `json:"status"`
	Reason         string `json:"reason"`
	Model          string `json:"model"`
	CostMillicents int64  `json:"cost_millicents"`
	Step           int    `json:"step"`
	StepMS         int64  `json:"step_ms"`
	Repeats        int    `json:"repeats"`
	Calls          int    `json:"calls"`
	Stopped        bool   `json:"stopped"`
	Thread         string `json:"thread"`
	// Loop: the call's conversation ended in one when it asked.
	Loop *struct {
		Repeats int `json:"repeats"`
		Calls   int `json:"calls"`
	} `json:"loop"`
	ToolCalls []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"tool_calls"`
	ToolResults []struct {
		ID    string `json:"id"`
		Error bool   `json:"error"`
	} `json:"tool_results"`
}

// Read reads a run and its whole timeline.
func Read(ctx context.Context, client *api.Client, id string) (History, error) {
	run, err := client.GetAgentRun(ctx, id)
	if err != nil {
		return History{}, err
	}
	out := History{Run: run}
	for after := int64(0); ; {
		page, err := client.ListAgentRunEvents(ctx, id, after)
		if err != nil {
			return out, err
		}
		out.Events, out.Dropped = append(out.Events, page.Items...), page.Dropped > 0
		if len(page.Items) == 0 || page.NextAfter <= after {
			out.Events = lastAttempt(out.Events)
			return out, nil
		}
		after = page.NextAfter
	}
}

// lastAttempt leaves out what a lost attempt did: the run started again, and
// its steps are those of its last attempt (ADR-20261224110000).
func lastAttempt(events []api.AgentRunEvent) []api.AgentRunEvent {
	for i, e := range slices.Backward(events) {
		var d eventData
		if e.Type == api.AgentRunEventState && json.Unmarshal(e.Data, &d) == nil && d.Attempt > 1 {
			return events[i+1:]
		}
	}
	return events
}

// Steps joins the run's checkpoints with what its timeline says of them.
func (h History) Steps() []Step {
	if h.Run.Checkpoints == nil {
		return []Step{}
	}
	out := make([]Step, 0, len(h.Run.Checkpoints.Steps))
	for _, step := range h.Run.Checkpoints.Steps {
		out = append(out, Step{Step: step, Tools: []string{}})
	}
	calls := h.modelCalls()
	for i := range out {
		for _, c := range calls {
			if c.step == out[i].Step {
				out[i].At, out[i].Model, out[i].Refused = &c.ended, c.model, c.refused
			}
		}
	}
	for n, e := range h.Events {
		var d eventData
		if e.Type != api.AgentRunEventToolFinished || json.Unmarshal(e.Data, &d) != nil {
			continue
		}
		// The tool belongs to the last step whose model call it came after.
		for i := range slices.Backward(out) {
			if slices.ContainsFunc(calls, func(c modelCall) bool { return c.step == out[i].Step && c.before(n, e) }) {
				out[i].Tools = append(out[i].Tools, d.Tool)
				break
			}
		}
	}
	return out
}

// modelCall is a numbered model call of the timeline, which notes it when it
// ends and says how long before that its checkpoint began. timed is false when
// it does not.
type modelCall struct {
	step, index    int
	model, refused string
	began, ended   time.Time
	timed          bool
}

// before reports whether e, the timeline's nth event, came after the call's
// checkpoint began. A subagent's tools may finish while the call is open.
func (c modelCall) before(n int, e api.AgentRunEvent) bool {
	return n > c.index || !e.At.Before(c.began)
}

func (h History) modelCalls() []modelCall {
	var out []modelCall
	for i, e := range h.Events {
		if e.Type != api.AgentRunEventModelCall && e.Type != api.AgentRunEventModelCallRefused {
			continue
		}
		var d eventData
		if json.Unmarshal(e.Data, &d) != nil || d.Step <= 0 {
			continue
		}
		out = append(out, modelCall{step: d.Step, index: i, model: d.Model, refused: d.Reason, ended: e.At,
			began: e.At.Add(-time.Duration(d.StepMS) * time.Millisecond), timed: d.StepMS > 0})
	}
	return out
}

// from finds the call of step, or the first one after it that the timeline
// has. ok is false when there is none.
func (h History) from(step int) (call modelCall, ok bool) {
	if step <= 0 {
		return modelCall{index: -1, timed: true}, true // step 0 is the run's start
	}
	later := slices.DeleteFunc(h.modelCalls(), func(c modelCall) bool { return c.step < step })
	if len(later) == 0 {
		return modelCall{}, false
	}
	return slices.MinFunc(later, func(a, b modelCall) int { return a.step - b.step }), true
}

// ToolsAfter are the tool calls that finished after step's checkpoint began.
// known is false when some may be missing: the timeline does not have the
// step's call and time, or left events out.
func (h History) ToolsAfter(step int) (calls []api.AgentRunEvent, known bool) {
	from, ok := h.from(step)
	if !ok {
		return nil, false
	}
	for n, e := range h.Events {
		if e.Type == api.AgentRunEventToolFinished && from.before(n, e) {
			calls = append(calls, e)
		}
	}
	return calls, !h.Dropped && from.timed && from.step == max(step, 0)
}
