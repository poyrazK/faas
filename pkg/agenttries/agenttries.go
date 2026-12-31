// adr: 20261224162000

// Package agenttries reads the tries of a run that fanned out side by side,
// for the CLI and the MCP server.
package agenttries

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

// Try is one try of a run that fans out, with what it left.
type Try struct {
	Try int `json:"try"`
	api.AgentRunFanoutCandidate
	Winner     bool                  `json:"winner,omitempty"`
	Took       string                `json:"took,omitempty"`
	ModelCalls int64                 `json:"model_calls"`
	Result     json.RawMessage       `json:"result,omitempty"`
	Files      []api.AgentOutputFile `json:"files"`
	// Changes are the paths it changed in the checkout, which only an agent
	// that opens pull requests returns.
	Changes      []Change `json:"changes,omitempty"`
	ChangesError string   `json:"changes_error,omitempty"`
	Kept         bool     `json:"files_kept"`
}

// Change is a path a try changed.
type Change struct {
	Path    string `json:"path"`
	Deleted bool   `json:"deleted,omitempty"`
}

// Check says why run has no tries to compare or choose from.
func Check(run api.AgentRun) error {
	switch {
	case run.FanoutMember != nil:
		return fmt.Errorf("it is one part of run %s; use that ID", run.FanoutMember.RunID)
	case run.Fanout == nil:
		return errors.New("it tried its task once, so there is nothing to compare")
	}
	return nil
}

// Read reads what each try of run left.
func Read(ctx context.Context, client *api.Client, run api.AgentRun) ([]Try, error) {
	tries := make([]Try, 0, len(run.Fanout.Candidates))
	for i, c := range run.Fanout.Candidates {
		try, err := read(ctx, client, i+1, c)
		if err != nil {
			return nil, fmt.Errorf("read try %d: %w", i+1, err)
		}
		try.Winner = c.RunID == run.Fanout.WinnerRunID
		tries = append(tries, try)
	}
	return tries, nil
}

func read(ctx context.Context, client *api.Client, n int, c api.AgentRunFanoutCandidate) (Try, error) {
	try := Try{Try: n, AgentRunFanoutCandidate: c, Files: []api.AgentOutputFile{}}
	run, err := client.GetAgentRun(ctx, c.RunID)
	if err != nil {
		return try, err
	}
	try.Kept = run.Workspace != nil && run.Workspace.Status == api.AgentRunWorkspaceKept
	if run.Usage != nil {
		try.ModelCalls = run.Usage.ModelCalls
	}
	if run.FinishedAt == nil {
		return try, nil // it has no outputs yet
	}
	if run.StartedAt != nil {
		try.Took = run.FinishedAt.Sub(*run.StartedAt).Round(100 * time.Millisecond).String()
	}
	out, err := client.GetAgentRunOutputs(ctx, c.RunID)
	if err != nil {
		return try, err
	}
	try.Result = out.Result
	for _, f := range out.Files {
		if f.Name != api.AgentRepositoryChangesFile {
			try.Files = append(try.Files, f)
			continue
		}
		if try.Changes, err = changes(ctx, client, c.RunID); err != nil {
			try.ChangesError = err.Error() // the rest can still be compared
		}
	}
	return try, nil
}

func changes(ctx context.Context, client *api.Client, runID string) ([]Change, error) {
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
	out := make([]Change, 0, len(changes.Files))
	for _, f := range changes.Files {
		out = append(out, Change{Path: f.Path, Deleted: f.Deleted})
	}
	return out, nil
}

// Find finds a try by its number, from 1, or its run ID.
func Find(candidates []api.AgentRunFanoutCandidate, try string) (int, error) {
	for i, c := range candidates {
		if try == c.RunID || try == strconv.Itoa(i+1) {
			return i + 1, nil
		}
	}
	return 0, fmt.Errorf("the run has tries 1 to %d; give a number or a try's run ID", len(candidates))
}
