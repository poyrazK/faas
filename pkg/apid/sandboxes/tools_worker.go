package sandboxes

// adr: 20261218142233 §4 — the publish pipeline. One leased step at a
// time, each recorded before the next: wait for the source checkpoint,
// boot its disk only into a clean session, checkpoint that idle session as
// the ready checkpoint, run every example from the ready checkpoint as a
// call starts, then clean up. Any failure fails the version; cleanup closes
// every session the pipeline started and deletes the checkpoints a version
// that is not ready owns.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	// toolStepDelay paces a version waiting long on a capture or a boot.
	toolStepDelay = 2 * time.Second
	// toolStepFastDelay paces it in its first toolStepFastFor: captures and
	// boots take about a second.
	toolStepFastDelay = 300 * time.Millisecond
	toolStepFastFor   = time.Minute
	// toolPollDelay paces a running example's output polls.
	toolPollDelay = time.Second
	// toolStepTimeout bounds one step under the version's lease.
	toolStepTimeout = agentstore.SandboxToolVersionLease - 15*time.Second
)

// RunTools runs the sandbox tool publish worker until ctx ends.
func (h *Handler) RunTools(ctx context.Context) {
	store, ok := h.Store.(ToolStore)
	if !ok || !h.toolsOn() || h.JobClient == nil || h.JobAccount == nil {
		return
	}
	ticker := time.NewTicker(toolPollDelay)
	defer ticker.Stop()
	var due time.Time
	for ctx.Err() == nil {
		delay, err := h.processToolVersion(ctx, store)
		if err == nil && delay > 0 {
			due = time.Now().Add(delay)
		}
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, agentstore.ErrSandboxToolVersionLeaseLost) &&
			ctx.Err() == nil {
			h.ToolMetrics.workerFailed(toolWorkerPublish)
			if h.Log != nil {
				h.Log.WarnContext(ctx, "process sandbox tool version", "err", err)
			}
		}
		// As the call worker: a processed step goes straight on, nothing due
		// waits for a tick or the next step, a failure waits a tick.
		if err != nil && !waitToolWork(ctx, ticker.C, nil, errors.Is(err, agentstore.ErrNotFound), &due) {
			return
		}
	}
}

// ProcessToolVersion runs one leased step of one version; ErrNotFound when
// no step is due.
func (h *Handler) ProcessToolVersion(ctx context.Context, store ToolStore) error {
	_, err := h.processToolVersion(ctx, store)
	return err
}

// processToolVersion is ProcessToolVersion, answering when the version's
// next step is due.
func (h *Handler) processToolVersion(ctx context.Context, store ToolStore) (time.Duration, error) {
	claimCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	v, err := store.ClaimSandboxToolVersion(claimCtx)
	stop()
	if err != nil {
		return 0, err
	}
	before := v.State
	stepCtx, cancel := context.WithTimeout(ctx, toolStepTimeout)
	delay, err := h.stepTool(stepCtx, store, &v)
	cancel()
	if err != nil {
		return 0, err
	}
	saveCtx, stopSave := context.WithTimeout(ctx, 3*time.Second)
	defer stopSave()
	if err := store.SaveSandboxToolVersion(saveCtx, v, delay, true); err != nil {
		return 0, err
	}
	h.ToolMetrics.published(v, before, h.now())
	return delay, nil
}

// toolStepWait paces v's next look at a capture, a boot or an upload.
func (h *Handler) toolStepWait(v *agentstore.SandboxToolVersion) time.Duration {
	if h.now().Sub(v.CreatedAt) < toolStepFastFor {
		return toolStepFastDelay
	}
	return toolStepDelay
}

// stepTool advances v by one step and returns how long until its next.
func (h *Handler) stepTool(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	if v.Step != api.SandboxToolStepCleanup && v.Step != api.SandboxToolStepDone {
		switch {
		case v.Deleted:
			failTool(v, api.SandboxToolErrDeleted, "the tool or this version was deleted while it was publishing")
			return 0, nil
		case h.now().Sub(v.CreatedAt) > time.Duration(api.SandboxToolPublishSec)*time.Second:
			held := h.heldByPlan(ctx, store, v.AccountID, v.Progress.CleanSessionID) ||
				h.heldByPlan(ctx, store, v.AccountID, v.Progress.Run.SessionID)
			failTool(v, api.SandboxToolErrTimeout, fmt.Sprintf("the version was not ready within %d seconds", api.SandboxToolPublishSec))
			if held {
				v.Progress.FailureOutcome = toolOutcomePlanLimit
			}
			return 0, nil
		}
	}
	acct, err := h.JobAccount(ctx, v.AccountID)
	if err != nil {
		return 0, err
	}
	switch v.Step {
	case api.SandboxToolStepSourceCheckpoint:
		return h.toolSourceCheckpoint(ctx, store, acct, v)
	case api.SandboxToolStepCleanBoot:
		return h.toolCleanBoot(ctx, store, acct, v)
	case api.SandboxToolStepReadyCheckpoint:
		return h.toolReadyCheckpoint(ctx, store, acct, v)
	case api.SandboxToolStepExamples:
		return h.toolExample(ctx, store, acct, v)
	case api.SandboxToolStepCleanup:
		return 0, h.toolCleanup(ctx, store, v)
	}
	return 0, fmt.Errorf("unexpected sandbox tool step %q", v.Step)
}

// failTool ends v's pipeline: cleanup runs next and the version fails.
func failTool(v *agentstore.SandboxToolVersion, code, message string) {
	v.ErrorCode, v.ErrorMessage = code, message
	v.Progress.FinalState = api.SandboxToolFailed
	v.Step = api.SandboxToolStepCleanup
}

// toolCheckpoint reads a checkpoint v owns; a failed one fails v with code
// and ok is false.
func toolCheckpoint(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion, id, code string) (k agentstore.SandboxCheckpoint, ok bool, err error) {
	k, err = store.ToolSandboxCheckpoint(ctx, v.AccountID, v.ID, id)
	if errors.Is(err, agentstore.ErrNotFound) {
		failTool(v, code, "the checkpoint was deleted")
		return k, false, nil
	}
	if err != nil {
		return k, false, err
	}
	if k.State == agentstore.SandboxCheckpointFailed {
		failTool(v, code, checkpointFailure(k))
		return k, false, nil
	}
	return k, true, nil
}

func checkpointFailure(k agentstore.SandboxCheckpoint) string {
	if k.OutcomeCode == "session_env_set" {
		return "the session has session env set, which a version never keeps: clear it (PUT …/env {}) and use credential brokering or secret groups instead"
	}
	return fmt.Sprintf("the checkpoint failed (%s): %s", k.OutcomeCode, k.OutcomeMessage)
}

// toolSourceCheckpoint waits for the source checkpoint's capture, then boots
// its disk only (§5) into the clean session: on the capture's node while the
// capture uploads.
func (h *Handler) toolSourceCheckpoint(ctx context.Context, store ToolStore, acct state.Account, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	k, ok, err := toolCheckpoint(ctx, store, v, v.Progress.SourceCheckpointID, api.SandboxToolErrSourceCheckpoint)
	if err != nil || !ok {
		return 0, err
	}
	if !k.Startable {
		return h.toolStepWait(v), nil
	}
	if v.Progress.CleanSessionID == "" {
		// Record the clean session's id before it starts, keeping the
		// lease: whoever reclaims this step finds it, and cleanup closes it.
		v.Progress.CleanSessionID = uuid.NewString()
		if err := store.SaveSandboxToolVersion(ctx, *v, 0, false); err != nil {
			return 0, err
		}
	}
	refused, err := h.startToolSession(ctx, store, acct, versionRunSpec(v, k.ID), v.Progress.CleanSessionID, true)
	switch {
	case err != nil:
		return 0, err
	case refused != nil:
		failTool(v, api.SandboxToolErrCleanBoot, refused.Reason)
		if refused.PlanLimited {
			v.Progress.FailureOutcome = toolOutcomePlanLimit
		}
		return 0, nil
	}
	v.Step = api.SandboxToolStepCleanBoot
	return h.toolStepWait(v), nil
}

// toolCleanBoot waits for the clean session, refuses one whose disk holds a
// credential, then checkpoints it idle as the ready checkpoint. The source checkpoint is no longer needed.
func (h *Handler) toolCleanBoot(ctx context.Context, store ToolStore, acct state.Account, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	ready, ended, err := h.toolSession(ctx, v.AccountID, v.Progress.CleanSessionID)
	switch {
	case err != nil:
		return 0, err
	case ended != "":
		failTool(v, api.SandboxToolErrCleanBoot, ended)
		return 0, nil
	case !ready:
		// A clean session its first node refused waits for the source
		// checkpoint's upload; one that will never come ends the wait.
		if _, ok, err := toolCheckpoint(ctx, store, v, v.Progress.SourceCheckpointID, api.SandboxToolErrSourceCheckpoint); err != nil || !ok {
			return 0, err
		}
		return h.toolStepWait(v), nil
	}
	// Only an agentd that checks disk-only starts records the boot; one
	// from an older release may have restored the source's memory, which
	// must never reach a version (ADR-20261218142233 §5).
	booted, err := store.SandboxDiskOnlyBooted(ctx, v.AccountID, v.Progress.CleanSessionID)
	if err != nil {
		return 0, err
	}
	if !booted {
		failTool(v, api.SandboxToolErrCleanBoot, "the node could not confirm it booted the checkpoint's disk without its memory")
		return 0, nil
	}
	if checked, delay, err := h.toolSecretCheck(ctx, acct, v); err != nil || !checked {
		return delay, err
	}
	name := agentstore.SandboxToolCheckpointName(v.ID, "r")
	k, err := store.CreateSandboxCheckpoint(ctx, agentstore.SandboxCheckpointCreate{AccountID: v.AccountID,
		SessionID: v.Progress.CleanSessionID, Name: name, ToolVersionID: v.ID,
		Labels: map[string]string{"gregale.tool": v.ToolName, "gregale.tool_version": strconv.Itoa(v.N)}})
	if errors.Is(err, agentstore.ErrCheckpointExists) {
		// An earlier lease made it and lost its save.
		k, err = store.ToolSandboxCheckpoint(ctx, v.AccountID, v.ID, name)
	}
	if errors.Is(err, agentstore.ErrSandboxNotCheckpointable) {
		failTool(v, api.SandboxToolErrReadyCheckpoint, "the clean session could not be checkpointed")
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	v.Progress.ReadyCheckpointID = k.ID
	if err := deleteToolCheckpoint(ctx, store, v, v.Progress.SourceCheckpointID); err != nil {
		return 0, err
	}
	v.Progress.SourceCheckpointID = ""
	v.Step = api.SandboxToolStepReadyCheckpoint
	return h.toolStepWait(v), nil
}

func deleteToolCheckpoint(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion, id string) error {
	if id == "" {
		return nil
	}
	err := store.DeleteToolSandboxCheckpoint(ctx, v.AccountID, v.ID, id)
	if errors.Is(err, agentstore.ErrNotFound) {
		return nil
	}
	return err
}

// toolReadyCheckpoint waits for the ready checkpoint's capture, then closes
// the clean session and moves to the examples, which run while the capture
// uploads.
func (h *Handler) toolReadyCheckpoint(ctx context.Context, store ToolStore, _ state.Account, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	k, ok, err := toolCheckpoint(ctx, store, v, v.Progress.ReadyCheckpointID, api.SandboxToolErrReadyCheckpoint)
	if err != nil || !ok {
		return 0, err
	}
	if !k.Startable {
		return h.toolStepWait(v), nil
	}
	if err := h.closeToolSession(ctx, store, v.AccountID, v.Progress.CleanSessionID); err != nil {
		return 0, err
	}
	v.Progress.CleanSessionID = ""
	v.Step = api.SandboxToolStepExamples
	return 0, nil
}

// versionRunSpec is what a run of v from checkpoint k executes: its
// command and output schema, until the publish window ends.
func versionRunSpec(v *agentstore.SandboxToolVersion, checkpointID string) toolRunSpec {
	return toolRunSpec{AccountID: v.AccountID, VersionID: v.ID, ToolName: v.ToolName, N: v.N, CheckpointID: checkpointID,
		Command: v.Command, TimeoutSec: v.TimeoutSec, OutputSchema: v.OutputSchema,
		ExpiresAt: v.CreatedAt.Add(time.Duration(api.SandboxToolPublishSec) * time.Second).Add(time.Minute)}
}

// toolExample runs the current example as a call runs (§4.4) and records
// its result: the next example follows a pass, cleanup a failure or the
// last one, once the ready checkpoint is uploaded.
func (h *Handler) toolExample(ctx context.Context, store ToolStore, acct state.Account, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	p := &v.Progress
	if p.Example >= len(v.Examples) {
		// Calls may start on any node, so a ready version's checkpoint is in
		// the shared store.
		k, ok, err := toolCheckpoint(ctx, store, v, p.ReadyCheckpointID, api.SandboxToolErrReadyCheckpoint)
		if err != nil || !ok {
			return 0, err
		}
		if k.State != agentstore.SandboxCheckpointReady {
			return h.toolStepWait(v), nil
		}
		p.FinalState = api.SandboxToolReady
		v.Step = api.SandboxToolStepCleanup
		return 0, nil
	}
	ex := v.Examples[p.Example]
	spec := versionRunSpec(v, p.ReadyCheckpointID)
	spec.Input = ex.Input
	delay, res, err := h.stepToolRun(ctx, store, acct, spec, &p.Run, func() error {
		return store.SaveSandboxToolVersion(ctx, *v, 0, false)
	})
	if err != nil || res == nil {
		return delay, err
	}
	p.Results = append(p.Results, api.SandboxToolExampleResult{Name: ex.Name, Passed: res.Passed, ExitCode: res.ExitCode,
		Output: res.Output, Error: res.Error, StderrTail: res.StderrTail, DurationMS: res.DurationMS})
	p.Example++
	if !res.Passed {
		failTool(v, api.SandboxToolErrExample, fmt.Sprintf("example %q failed: %s", ex.Name, res.Error))
		switch {
		case res.PlanLimited:
			p.FailureOutcome = toolOutcomePlanLimit
		case res.Code != api.SandboxToolCallErrTool:
			// The platform failed the run, not the publisher's command.
			p.FailureOutcome = res.Code
		}
	}
	return 0, nil
}

// toolCleanup closes every session the pipeline left and deletes the
// checkpoints of a version that is not ready, or whose tool was deleted,
// then ends the version in its final state. A ready version of a deleted
// tool keeps state ready, for the record; its row is deleted.
func (h *Handler) toolCleanup(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion) error {
	p := &v.Progress
	for _, id := range []string{p.CleanSessionID, p.Run.SessionID} {
		if err := h.closeToolSession(ctx, store, v.AccountID, id); err != nil {
			return err
		}
	}
	p.CleanSessionID, p.Run = "", agentstore.SandboxToolRun{}
	final := p.FinalState
	switch {
	case v.State == api.SandboxToolReady:
		final = api.SandboxToolReady
	case final == "" || v.Deleted:
		final = api.SandboxToolFailed
		if v.ErrorCode == "" {
			v.ErrorCode, v.ErrorMessage = api.SandboxToolErrDeleted, "the tool or this version was deleted while it was publishing"
		}
	}
	keepReady := final == api.SandboxToolReady && !v.Deleted
	if err := deleteToolCheckpoint(ctx, store, v, p.SourceCheckpointID); err != nil {
		return err
	}
	p.SourceCheckpointID = ""
	if !keepReady {
		if err := deleteToolCheckpoint(ctx, store, v, p.ReadyCheckpointID); err != nil {
			return err
		}
		p.ReadyCheckpointID = ""
	}
	v.State, v.Step = final, api.SandboxToolStepDone
	return nil
}
