package agentrewind

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

// Why a step is suggested.
const (
	// ReasonLoop: the run began to repeat the same tool calls there.
	ReasonLoop = "loop"
	// ReasonToolFailed: a tool the run called there failed, and did not work
	// again before the run ended.
	ReasonToolFailed = "tool_failed"
	// ReasonCallRefused: Gregale refused the run's last model calls, so the
	// run was cut off there and took no wrong turn that the timeline shows.
	ReasonCallRefused = "model_call_refused"
	// ReasonLastStep: nothing in the timeline stands out.
	ReasonLastStep = "last_step"
)

// The gateway's reasons for refusing calls that a new run does not meet again:
// it has a budget and a loop count of its own.
var refusalsOfOneRun = []string{"agent_run_budget", "agent_run_budget_held", "agent_run_loop"}

// Suggestion is the step to go back to in a run that went wrong. It is read
// from the timeline's metadata alone, so it is a place to start looking.
type Suggestion struct {
	Step   int    `json:"step"`
	Reason string `json:"reason"`
	Tool   string `json:"tool,omitempty"`
	// Detail says it in a sentence. Tool names in it come from the run.
	Detail string `json:"detail"`
	// Refusal is why Gregale refused the run's last model calls. A new run
	// meets the same limit until it is raised or resets.
	Refusal string `json:"refusal,omitempty"`
}

// toolUse is a tool call and the step whose answer asked for it.
type toolUse struct {
	step   int
	name   string
	failed bool
}

// loop is the last loop the timeline marked.
type loop struct {
	tool            string
	repeats, length int
	start           int
	cycle           []string
	stopped, over   bool
}

// Suggest picks a step of a run that did not succeed, or failed its checks. It
// returns nil for any other run, and for one without steps.
func (h History) Suggest() *Suggestion {
	if h.Run.FinishedAt == nil || h.Run.Checkpoints == nil || len(h.Run.Checkpoints.Steps) == 0 ||
		h.Run.State == "succeeded" && h.Run.OutcomeCheckStatus != "failed" {
		return nil
	}
	uses, lp, refusal := h.read()
	last := slices.Max(h.Run.Checkpoints.Steps)
	out := Suggestion{Step: last, Reason: ReasonLastStep, Detail: "No step stands out in the run's timeline, so this is its last one."}
	target := last
	failed, found := unresolved(uses)
	switch {
	case lp != nil && !lp.over:
		target, out.Reason, out.Tool = lp.start, ReasonLoop, lp.tool
		out.Detail = fmt.Sprintf("From here the run called %s %d times in a row with the same result.", lp.tool, lp.repeats)
		if lp.length > 1 {
			out.Detail = fmt.Sprintf("From here the run made the same %d tool calls, the last one to %s, %d times in a row.", lp.length, lp.tool, lp.repeats)
		}
	case refusal != "" && !slices.Contains(refusalsOfOneRun, refusal):
		out.Reason = ReasonCallRefused
		out.Detail = fmt.Sprintf("Gregale refused the run's last model calls (%s). Raise that limit or wait until it resets, or the new run stops there too.", refusal)
	case found:
		target, out.Reason, out.Tool = failed.step, ReasonToolFailed, failed.name
		out.Detail = fmt.Sprintf("%s failed after this step and did not work again before the run ended.", failed.name)
	}
	out.Refusal = refusal
	step, ok := h.kept(target)
	if !ok {
		return nil
	}
	if out.Step = step; step != target {
		out.Detail += fmt.Sprintf(" That was step %d, and step %d is the last one kept before it.", target, step)
	}
	return &out
}

// kept is the last step at or before target that the run can go back to.
func (h History) kept(target int) (step int, ok bool) {
	for _, s := range h.Run.Checkpoints.Steps {
		if s <= target && (!ok || s > step) {
			step, ok = s, true
		}
	}
	return step, ok
}

// read walks the timeline once. refusal is the reason of the last model call
// when the gateway refused it.
func (h History) read() (uses []toolUse, lp *loop, refusal string) {
	step := 0                    // of the last main model call
	asked := map[string]int{}    // the step whose answer asked for a call, by the call's ID
	names := map[string]string{} // and the tool's name
	var calls []toolUse          // every call the model asked for, in order
	for _, e := range h.Events {
		var d eventData
		if json.Unmarshal(e.Data, &d) != nil {
			continue
		}
		switch e.Type {
		case api.AgentRunEventModelCall:
			refusal = ""
			for _, r := range d.ToolResults {
				if at, ok := asked[r.ID]; ok {
					uses = append(uses, toolUse{step: at, name: names[r.ID], failed: r.Error})
				}
			}
			step = max(step, d.Step)
			for _, c := range d.ToolCalls {
				if c.ID != "" {
					asked[c.ID], names[c.ID] = step, c.Name
				}
				calls = append(calls, toolUse{step: step, name: c.Name})
				if lp != nil && !slices.Contains(lp.cycle, c.Name) {
					lp.over = lp.over || !lp.stopped // the run went on to something else
				}
			}
		case api.AgentRunEventModelCallRefused:
			refusal = d.Reason
		case api.AgentRunEventToolFinished:
			uses = append(uses, toolUse{step: step, name: d.Tool, failed: d.Status != "ok"})
		case api.AgentRunEventToolRefused:
			uses = append(uses, toolUse{step: step, name: d.Tool, failed: true})
		case api.AgentRunEventLoopDetected:
			lp = loopAt(calls, d)
		}
	}
	return uses, lp, refusal
}

// loopAt finds where the loop that d marks began among the calls so far.
func loopAt(calls []toolUse, d eventData) *loop {
	length := max(d.Calls, 1)
	out := &loop{tool: d.Tool, repeats: d.Repeats, length: length, stopped: d.Stopped, cycle: []string{d.Tool}}
	if len(calls) == 0 {
		return out
	}
	out.start = calls[max(len(calls)-length*d.Repeats, 0)].step
	for _, c := range calls[max(len(calls)-length, 0):] {
		out.cycle = append(out.cycle, c.name)
	}
	return out
}

// unresolved finds the tool that failed last and never worked again, and the
// first of its failures since it last worked.
func unresolved(uses []toolUse) (first toolUse, found bool) {
	worked := map[string]bool{}
	for _, u := range slices.Backward(uses) {
		switch {
		case found && u.name == first.name:
			if !u.failed {
				return first, true
			}
			first = u
		case found:
		case !u.failed:
			worked[u.name] = true
		case !worked[u.name]:
			first, found = u, true
		}
	}
	return first, found
}
