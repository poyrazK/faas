// adr: 20261224162000
package agentd

import (
	"context"
	"fmt"
	"io"
	"maps"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Runs that fan out (ADR-20261224162000). Their members are claimed and
// driven as any run is; the worker here scores them and ends the run that
// fanned out. The store holds all of its state, so any replica goes on where
// another stopped.

// FanoutStore is the fan-out surface of the store; *agentstore.Store
// implements it.
type FanoutStore interface {
	AdvanceFanouts(ctx context.Context, skip, limit int, deliver bool) ([]agentstore.FanoutEnd, int, error)
	JudgeInputs(ctx context.Context, accountID, runID string) (agentstore.JudgeInputs, error)
}

const (
	// fanoutBatch is how many open fan-outs one read takes.
	fanoutBatch = 100
	// testCommandEnv carries a test command, so its text is never taken for
	// a prompt placeholder.
	testCommandEnv = "GREGALE_TEST_COMMAND"
	// testCommandScript runs it where the candidate worked: in the checkout,
	// or in /work without one.
	testCommandScript = `cd /input/repo 2>/dev/null || cd /work; exec /bin/sh -c "$` + testCommandEnv + `"`
)

// overridden applies what a member of a fan-out does differently from its
// version.
func overridden(claim agentstore.Claim) agentstore.Claim {
	o := claim.Override
	if preset, ok := agentpresets.Lookup(o.Preset); ok {
		claim.Harness = agentstore.Harness{Preset: preset.Name, Run: preset.Run, Models: preset.Models}
	}
	if o.ModelsOnly || o.TestCommand != "" {
		claim.CapabilityPolicy = nil
	}
	if o.TestCommand != "" {
		claim.Harness.Run, claim.Integrations = []string{"/bin/sh", "-c", testCommandScript}, nil
	}
	return claim
}

// advanceFanouts runs until ctx ends.
func (a *Agentd) advanceFanouts(ctx context.Context) {
	for sleep(ctx, a.cfg.PollInterval) {
		if err := a.AdvanceFanoutsOnce(ctx); err != nil && ctx.Err() == nil {
			a.log.Warn("agentd: fan-outs", "err", err)
		}
	}
}

// AdvanceFanoutsOnce moves every open fan-out on by one step.
func (a *Agentd) AdvanceFanoutsOnce(ctx context.Context) error {
	store, ok := a.store.(FanoutStore)
	if !ok {
		return nil
	}
	for skip := 0; ; skip += fanoutBatch {
		ends, seen, err := store.AdvanceFanouts(ctx, skip, fanoutBatch, a.deliverer != nil)
		for _, e := range ends {
			a.log.Info("agentd: fan-out ended", "run_id", e.RunID, "state", e.State, "picked_by", e.PickedBy)
		}
		if err != nil || seen < fanoutBatch {
			return err
		}
	}
}

// addJudgeFiles gives a judge the candidates' outputs to compare.
func (a *Agentd) addJudgeFiles(ctx context.Context, claim agentstore.Claim, req *agentrunproto.Request) error {
	store, ok := a.store.(FanoutStore)
	if !claim.Override.ModelsOnly || !ok {
		return nil
	}
	in, err := store.JudgeInputs(ctx, claim.AccountID, claim.RunID)
	if err != nil {
		return fmt.Errorf("read the candidates: %w", err)
	}
	used := 0
	for _, f := range req.Files {
		used += len(f.Content)
	}
	maxBytes := api.AgentRunInputFilesMaxBytes - used
	var candidates []agentfanout.JudgeCandidate
	for _, ordinal := range slices.Sorted(maps.Keys(in.Candidates)) {
		out := in.Candidates[ordinal]
		c := agentfanout.JudgeCandidate{Ordinal: ordinal}
		if len(out.Result) > 0 {
			c.Files = append(c.Files, agentfanout.JudgeFile{Path: "result.json", Content: out.Result})
		}
		for _, f := range out.Files {
			content, err := a.judgeFile(ctx, f, maxBytes)
			if err != nil {
				return err
			}
			c.Files = append(c.Files, agentfanout.JudgeFile{Path: "files/" + f.Name, Content: content})
		}
		candidates = append(candidates, c)
	}
	for _, f := range agentfanout.JudgeFiles(in.Task, candidates, api.AgentRunInputFilesMax-len(req.Files), maxBytes) {
		req.Files = append(req.Files, agentrunproto.File{Path: f.Path, Content: f.Content})
	}
	return req.Validate()
}

// judgeFile reads one output file. One that is too large to give the judge
// comes back as NULs of its size, which JudgeFiles lists as left out.
func (a *Agentd) judgeFile(ctx context.Context, f agentstore.OutputFile, maxBytes int) ([]byte, error) {
	if f.Size > maxBytes || f.Key == "" || a.outputs == nil {
		return make([]byte, max(f.Size, maxBytes+1)), nil
	}
	ctx, stop := context.WithTimeout(ctx, 30*time.Second)
	defer stop()
	body, err := a.outputs.Storage.Get(ctx, f.Key)
	if err != nil {
		return nil, fmt.Errorf("read output %q: %w", f.Name, err)
	}
	defer func() { _ = body.Close() }()
	content, err := io.ReadAll(io.LimitReader(body, int64(f.Size)))
	if err != nil {
		return nil, fmt.Errorf("read output %q: %w", f.Name, err)
	}
	return content, nil
}
