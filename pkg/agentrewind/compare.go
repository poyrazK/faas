package agentrewind

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
)

// Side is one of two compared runs.
type Side struct {
	RunID                string `json:"run_id"`
	AgentVersion         int    `json:"agent_version"`
	State                string `json:"state"`
	OutcomeCode          string `json:"outcome_code,omitempty"`
	OutcomeCheckStatus   string `json:"outcome_check_status,omitempty"`
	Took                 string `json:"took,omitempty"`
	ModelSpendMillicents int64  `json:"model_spend_millicents"`
	ModelCalls           int64  `json:"model_calls"`
	RefusedModelCalls    int64  `json:"refused_model_calls,omitempty"`
	ToolCalls            int    `json:"tool_calls"`
}

// Rest is what the earlier run used after the step the later one went back to:
// the part that the later run did again.
type Rest struct {
	Took                 string `json:"took"`
	ModelSpendMillicents int64  `json:"model_spend_millicents"`
	ModelCalls           int64  `json:"model_calls"`
}

// How a file differs between two runs.
const (
	FileSame       = "same"
	FileChanged    = "changed"
	FileOnlyBefore = "only_before"
	FileOnlyAfter  = "only_after"
)

// File is a file that either run has.
type File struct {
	Name   string `json:"name"`
	Change string `json:"change"`
}

// Comparison is a run beside an earlier one.
type Comparison struct {
	Before Side `json:"before"`
	After  Side `json:"after"`
	// FromStep is the step of Before that After went back to, and
	// BeforeFromStep what Before used from there, when its timeline can tell.
	FromStep       *int  `json:"from_step,omitempty"`
	BeforeFromStep *Rest `json:"before_from_step,omitempty"`
	// Result lists the values of result.json that differ.
	Result []agenttests.Change `json:"result"`
	// Files are the output files, and Paths the paths each run changed in
	// its checkout, which only an agent that opens pull requests returns.
	Files []File `json:"files"`
	Paths []File `json:"paths,omitempty"`
	// PathsError says why the changed paths could not be compared.
	PathsError string `json:"paths_error,omitempty"`
	// Continued: After continues Before, so an output file that only Before
	// has was not deleted: After left it as it was.
	Continued bool `json:"continued,omitempty"`
}

// ErrNothingToCompare: a run was given alone and continues no other.
var ErrNothingToCompare = errors.New("it tried its task once and continues no other run, so there is nothing to compare; name a second run to compare it with")

// Compare reads after and the run named before, or the one after continues
// when before is empty, and says how they differ. Both must have ended.
func Compare(ctx context.Context, client *api.Client, before, after string) (Comparison, error) {
	run, err := client.GetAgentRun(ctx, after)
	if err != nil {
		return Comparison{}, err
	}
	if before == "" {
		if before = run.ContinuedFrom; before == "" {
			return Comparison{}, ErrNothingToCompare
		}
	}
	earlier, err := client.GetAgentRun(ctx, before)
	if err != nil {
		return Comparison{}, fmt.Errorf("read run %s: %w", before, err)
	}
	for _, r := range []api.AgentRun{earlier, run} {
		if r.FinishedAt == nil {
			return Comparison{}, fmt.Errorf("run %s has not ended yet", r.ID)
		}
	}
	out := Comparison{Before: side(earlier), After: side(run), Result: []agenttests.Change{}, Files: []File{}, Continued: run.ContinuedFrom == earlier.ID}
	if out.Continued && run.ContinuedFromStep != nil {
		out.FromStep = run.ContinuedFromStep
		history, err := Read(ctx, client, earlier.ID)
		if err != nil {
			return out, fmt.Errorf("read the timeline of run %s: %w", earlier.ID, err)
		}
		out.BeforeFromStep = history.rest(*out.FromStep)
	}
	return out, out.outputs(ctx, client)
}

func side(run api.AgentRun) Side {
	out := Side{RunID: run.ID, AgentVersion: run.AgentVersion, State: run.State, OutcomeCheckStatus: run.OutcomeCheckStatus}
	if run.Outcome != nil {
		out.OutcomeCode = run.Outcome.Code
	}
	if run.StartedAt != nil && run.FinishedAt != nil {
		out.Took = took(*run.StartedAt, *run.FinishedAt)
	}
	if u := run.Usage; u != nil {
		out.ModelSpendMillicents, out.ModelCalls, out.RefusedModelCalls, out.ToolCalls = u.ModelSpendMillicents, u.ModelCalls, u.RefusedModelCalls, u.ToolCalls
	}
	return out
}

func took(from, to time.Time) string { return to.Sub(from).Round(100 * time.Millisecond).String() }

// rest sums what the run used from step on, or is nil when its timeline lacks
// the step or its time, or left events out.
func (h History) rest(step int) *Rest {
	if h.Run.FinishedAt == nil {
		return nil
	}
	if step <= 0 { // the whole run, which the run itself sums
		if h.Run.StartedAt == nil || h.Run.Usage == nil {
			return nil
		}
		return &Rest{Took: took(*h.Run.StartedAt, *h.Run.FinishedAt), ModelSpendMillicents: h.Run.Usage.ModelSpendMillicents, ModelCalls: h.Run.Usage.ModelCalls}
	}
	from, ok := h.from(step)
	if !ok || h.Dropped || !from.timed || from.step != step {
		return nil
	}
	out := &Rest{Took: took(from.began, *h.Run.FinishedAt)}
	for n, e := range h.Events {
		var d eventData
		if e.Type != api.AgentRunEventModelCall || json.Unmarshal(e.Data, &d) != nil {
			continue
		}
		// Calls may end in another order than they were numbered in.
		if d.Step >= step || d.Step <= 0 && from.before(n, e) {
			out.ModelCalls++
			out.ModelSpendMillicents += d.CostMillicents
		}
	}
	return out
}

// outputs compares what both runs returned.
func (c *Comparison) outputs(ctx context.Context, client *api.Client) error {
	var outs [2]api.AgentRunOutputs
	for i, id := range []string{c.Before.RunID, c.After.RunID} {
		var err error
		if outs[i], err = client.GetAgentRunOutputs(ctx, id); err != nil {
			return fmt.Errorf("read the outputs of run %s: %w", id, err)
		}
	}
	if changes := agenttests.Compare(outs[0].Result, outs[1].Result); changes != nil {
		c.Result = changes
	}
	var files, paths [2]map[string][]byte
	for i, out := range outs {
		files[i] = map[string][]byte{}
		for _, f := range out.Files {
			if f.Name != api.AgentRepositoryChangesFile {
				files[i][f.Name] = []byte(f.SHA256)
				continue
			}
			changed, err := changedPaths(ctx, client, []string{c.Before.RunID, c.After.RunID}[i])
			if err != nil {
				c.PathsError = err.Error() // the rest can still be compared
			}
			paths[i] = changed
		}
	}
	c.Files = diff(files[0], files[1])
	if c.PathsError == "" {
		c.Paths = diff(paths[0], paths[1])
	}
	return nil
}

func changedPaths(ctx context.Context, client *api.Client, runID string) (map[string][]byte, error) {
	raw, err := client.GetAgentRunOutputFile(ctx, runID, api.AgentRepositoryChangesFile)
	if err != nil {
		return nil, err
	}
	var changes agentrunproto.RepositoryChanges
	if err := json.Unmarshal(raw, &changes); err != nil {
		return nil, errors.New("the list of changes is unreadable")
	}
	if changes.Error != "" {
		return nil, errors.New(changes.Error)
	}
	out := make(map[string][]byte, len(changes.Files))
	for _, f := range changes.Files {
		if out[f.Path] = append([]byte(f.Mode+"\n"), f.Content...); f.Deleted {
			out[f.Path] = []byte("deleted")
		}
	}
	return out, nil
}

// diff compares two sets of files, in the order of their names.
func diff(before, after map[string][]byte) []File {
	names := maps.Clone(before)
	if names == nil {
		names = map[string][]byte{}
	}
	maps.Copy(names, after)
	out := make([]File, 0, len(names))
	for _, name := range slices.Sorted(maps.Keys(names)) {
		a, inBefore := before[name]
		b, inAfter := after[name]
		change := FileChanged
		switch {
		case !inAfter:
			change = FileOnlyBefore
		case !inBefore:
			change = FileOnlyAfter
		case bytes.Equal(a, b):
			change = FileSame
		}
		out = append(out, File{Name: name, Change: change})
	}
	return out
}
