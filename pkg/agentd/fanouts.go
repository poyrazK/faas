// adr: 20261224162000
package agentd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/agentscripts"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// Runs that fan out (ADR-20261224162000). Their members are claimed and
// driven as any run is; the worker here scores them and ends the run that
// fanned out. The store holds all of its state, so any replica goes on where
// another stopped.

// FanoutStore is the fan-out surface of the store; *agentstore.Store
// implements it.
type FanoutStore interface {
	AdvanceFanouts(ctx context.Context, skip, limit int, deliver, check bool) ([]agentstore.FanoutEnd, int, error)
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
		claim.Harness = agentstore.Harness{Preset: preset.Name, Image: claim.Harness.Image, Run: preset.Run, Models: preset.Models}
		if o.ModelsOnly {
			// The judge only compares files. Its preset may need what the
			// agent's image lacks, so it runs in the shared base.
			claim.Harness.Image, claim.ImageKey = "", ""
		}
	}
	if o.Preset != "" || o.ModelsOnly || o.TestCommand != "" {
		// Another program than the version's code gets none of its access.
		claim.Egress = nil
	}
	if o.ModelsOnly || o.TestCommand != "" {
		// Neither the judge nor a test writes the result its version declares.
		claim.CapabilityPolicy, claim.ResultSchema, claim.Deliveries = nil, nil, nil
	}
	if o.TestCommand != "" {
		claim.Harness.Run, claim.Integrations = []string{"/bin/sh", "-c", testCommandScript}, nil
	}
	if claim.Script != nil {
		claim.Harness.Run = agentscripts.Command()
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

// AdvanceFanoutsOnce moves every open fan-out on by one step. One that fails
// does not hold back the others.
func (a *Agentd) AdvanceFanoutsOnce(ctx context.Context) error {
	store, ok := a.store.(FanoutStore)
	if !ok {
		return nil
	}
	var failed []error
	for skip := 0; ; skip += fanoutBatch {
		ends, seen, err := store.AdvanceFanouts(ctx, skip, fanoutBatch, a.deliverer != nil, a.cfg.OutcomeChecks)
		for _, e := range ends {
			a.log.Info("agentd: fan-out ended", "run_id", e.RunID, "state", e.State, "picked_by", e.PickedBy)
		}
		failed = append(failed, err)
		if seen < fanoutBatch { // none were seen when the list itself failed
			return errors.Join(failed...)
		}
	}
}

// addJudgeFiles gives a judge the candidates' outputs to compare. A
// *CheckoutError is final; after another error the run may try again.
func (a *Agentd) addJudgeFiles(ctx context.Context, claim agentstore.Claim, req *agentrunproto.Request) error {
	store, ok := a.store.(FanoutStore)
	if !claim.Override.ModelsOnly || !ok {
		return nil
	}
	in, err := store.JudgeInputs(ctx, claim.AccountID, claim.RunID)
	if errors.Is(err, agentstore.ErrNotFound) {
		return judgeInputsFailed(err)
	}
	if err != nil {
		return fmt.Errorf("read the candidates: %w", err)
	}
	used := 0
	for _, f := range req.Files {
		used += len(f.Content)
	}
	var candidates []agentfanout.JudgeCandidate
	for _, ordinal := range slices.Sorted(maps.Keys(in.Candidates)) {
		out := in.Candidates[ordinal]
		c := agentfanout.JudgeCandidate{Ordinal: ordinal}
		if len(out.Result) > 0 {
			c.Files = append(c.Files, agentfanout.JudgeFile{Path: "result.json", Content: out.Result})
		}
		for _, f := range out.Files {
			c.Files = append(c.Files, a.judgeFile(ctx, f))
		}
		candidates = append(candidates, c)
	}
	files, err := agentfanout.JudgeFiles(in.Task, candidates, api.AgentRunInputFilesMax-len(req.Files), api.AgentRunInputFilesMaxBytes-used)
	if err != nil {
		return err
	}
	for _, f := range files {
		req.Files = append(req.Files, agentrunproto.File{Path: f.Path, Content: f.Content})
	}
	if err := req.Validate(); err != nil {
		return judgeInputsFailed(err)
	}
	return nil
}

func judgeInputsFailed(err error) error {
	return &CheckoutError{Code: "judge_inputs_unavailable", Err: err}
}

// judgeFile is one output file, read from storage only if the judge gets it.
// One that was not stored is listed as omitted.
func (a *Agentd) judgeFile(ctx context.Context, f agentstore.OutputFile) agentfanout.JudgeFile {
	out := agentfanout.JudgeFile{Path: "files/" + f.Name, Size: f.Size}
	if f.Key == "" || a.outputs == nil {
		out.Size = max(f.Size, 1)
		return out
	}
	out.Read = func() ([]byte, error) {
		ctx, stop := context.WithTimeout(ctx, 30*time.Second)
		defer stop()
		body, err := a.outputs.Storage.Get(ctx, f.Key)
		if errors.Is(err, storage.ErrNotFound) || errors.Is(err, os.ErrNotExist) {
			return nil, judgeInputsFailed(fmt.Errorf("output %q is no longer stored", f.Name))
		}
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
	return out
}
