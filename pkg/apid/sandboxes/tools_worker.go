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
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtool"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	// toolStepDelay paces a version waiting on a capture or a boot.
	toolStepDelay = 2 * time.Second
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
	for ctx.Err() == nil {
		err := h.ProcessToolVersion(ctx, store)
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, agentstore.ErrSandboxToolVersionLeaseLost) &&
			ctx.Err() == nil && h.Log != nil {
			h.Log.WarnContext(ctx, "process sandbox tool version", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// ProcessToolVersion runs one leased step of one version; ErrNotFound when
// no step is due.
func (h *Handler) ProcessToolVersion(ctx context.Context, store ToolStore) error {
	claimCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	v, err := store.ClaimSandboxToolVersion(claimCtx)
	stop()
	if err != nil {
		return err
	}
	stepCtx, cancel := context.WithTimeout(ctx, toolStepTimeout)
	delay, err := h.stepTool(stepCtx, store, &v)
	cancel()
	if err != nil {
		return err
	}
	saveCtx, stopSave := context.WithTimeout(ctx, 3*time.Second)
	defer stopSave()
	return store.SaveSandboxToolVersion(saveCtx, v, delay, true)
}

// stepTool advances v by one step and returns how long until its next.
func (h *Handler) stepTool(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	if v.Step != api.SandboxToolStepCleanup && v.Step != api.SandboxToolStepDone {
		switch {
		case v.Deleted:
			failTool(v, api.SandboxToolErrDeleted, "the tool was deleted while this version was publishing")
			return 0, nil
		case h.now().Sub(v.CreatedAt) > time.Duration(api.SandboxToolPublishSec)*time.Second:
			failTool(v, api.SandboxToolErrTimeout, fmt.Sprintf("the version was not ready within %d seconds", api.SandboxToolPublishSec))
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

// toolCheckpoint reads a checkpoint v owns; a failed one fails v with code.
func toolCheckpoint(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion, id, code string) (agentstore.SandboxCheckpoint, bool, error) {
	k, err := store.ToolSandboxCheckpoint(ctx, v.AccountID, v.ID, id)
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
	return k, k.State == agentstore.SandboxCheckpointReady, nil
}

func checkpointFailure(k agentstore.SandboxCheckpoint) string {
	if k.OutcomeCode == "session_env_set" {
		return "the session has session env set, which a version never keeps: clear it (PUT …/env {}) and use credential brokering or secret groups instead"
	}
	return fmt.Sprintf("the checkpoint failed (%s): %s", k.OutcomeCode, k.OutcomeMessage)
}

// toolSourceCheckpoint waits for the source checkpoint, then boots its disk
// only (§5) into the clean session.
func (h *Handler) toolSourceCheckpoint(ctx context.Context, store ToolStore, acct state.Account, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	k, ready, err := toolCheckpoint(ctx, store, v, v.Progress.SourceCheckpointID, api.SandboxToolErrSourceCheckpoint)
	if err != nil {
		return 0, err
	}
	if !ready {
		return toolStepDelay, nil
	}
	id, refused, err := h.startToolSession(ctx, store, acct, v, k, true)
	switch {
	case err != nil:
		return 0, err
	case refused != "":
		failTool(v, api.SandboxToolErrCleanBoot, refused)
		return 0, nil
	}
	v.Progress.CleanSessionID = id
	v.Step = api.SandboxToolStepCleanBoot
	return toolStepDelay, nil
}

// startToolSession starts one ephemeral session from a checkpoint v owns,
// labelled with the tool, expiring with the publish window. A plan limit
// refuses it with the problem's detail.
func (h *Handler) startToolSession(ctx context.Context, store ToolStore, acct state.Account, v *agentstore.SandboxToolVersion,
	k agentstore.SandboxCheckpoint, diskOnly bool) (string, string, error) {
	idx := acct.Plan.PlanIndex()
	sessions, err := store.StartSandboxCheckpoint(ctx, agentstore.SandboxCheckpointStart{AccountID: v.AccountID, Ref: k.ID, Count: 1,
		Kind: api.SandboxKindEphemeral, ToolVersionID: v.ID, DiskOnly: diskOnly,
		Labels:    map[string]string{"gregale.tool": v.ToolName, "gregale.tool_version": strconv.Itoa(v.N)},
		ExpiresAt: v.CreatedAt.Add(time.Duration(api.SandboxToolPublishSec) * time.Second).Add(time.Minute),
		QueuedMax: api.AgentRunQueuedPerAccount[idx], PersistentMax: api.SandboxPersistentMax[idx]})
	var limit *agentstore.LimitError
	switch {
	case errors.As(err, &limit):
		return "", h.problem(acct, "sandbox.tool.publish", err).Detail, nil
	case err != nil:
		return "", "", err
	case len(sessions) != 1:
		return "", "", errors.New("sandbox tool: checkpoint start returned no session")
	}
	return sessions[0].ID, "", nil
}

// toolSession reads a pipeline session; ok when it runs (ready or frozen).
// One that ended fails v with code.
func (h *Handler) toolSession(ctx context.Context, v *agentstore.SandboxToolVersion, id, code string) (agentstore.Sandbox, bool, error) {
	sb, err := h.Store.Sandbox(ctx, v.AccountID, id)
	if errors.Is(err, agentstore.ErrNotFound) {
		failTool(v, code, "the session is gone")
		return sb, false, nil
	}
	if err != nil {
		return sb, false, err
	}
	if agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		msg := "the session ended before it was ready"
		if sb.OutcomeCode != "" {
			msg = fmt.Sprintf("the session ended (%s): %s", sb.OutcomeCode, sb.OutcomeMessage)
		}
		failTool(v, code, msg)
		return sb, false, nil
	}
	return sb, sb.State == agentstore.SandboxReady || sb.State == agentstore.SandboxFrozen, nil
}

// toolCleanBoot waits for the clean session, then checkpoints it idle as
// the ready checkpoint. The source checkpoint is no longer needed.
func (h *Handler) toolCleanBoot(ctx context.Context, store ToolStore, _ state.Account, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	_, ok, err := h.toolSession(ctx, v, v.Progress.CleanSessionID, api.SandboxToolErrCleanBoot)
	if err != nil || !ok {
		return toolStepDelay, err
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
	return toolStepDelay, nil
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

func (h *Handler) closeToolSession(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion, id string) error {
	if id == "" {
		return nil
	}
	_, err := store.CloseSandbox(ctx, v.AccountID, id)
	if errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, agentstore.ErrFinished) || errors.Is(err, agentstore.ErrSandboxNotLive) {
		return nil
	}
	return err
}

// toolReadyCheckpoint waits for the ready checkpoint, then closes the clean
// session and moves to the examples.
func (h *Handler) toolReadyCheckpoint(ctx context.Context, store ToolStore, _ state.Account, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	_, ready, err := toolCheckpoint(ctx, store, v, v.Progress.ReadyCheckpointID, api.SandboxToolErrReadyCheckpoint)
	if err != nil || !ready {
		return toolStepDelay, err
	}
	if err := h.closeToolSession(ctx, store, v, v.Progress.CleanSessionID); err != nil {
		return 0, err
	}
	v.Progress.CleanSessionID = ""
	v.Step = api.SandboxToolStepExamples
	return 0, nil
}

// toolExample advances the current example: start its session, dispatch
// the command with the input, poll it, judge the result.
func (h *Handler) toolExample(ctx context.Context, store ToolStore, acct state.Account, v *agentstore.SandboxToolVersion) (time.Duration, error) {
	p := &v.Progress
	if p.Example >= len(v.Examples) {
		p.FinalState = api.SandboxToolReady
		v.Step = api.SandboxToolStepCleanup
		return 0, nil
	}
	if p.ExampleSessionID == "" {
		k, err := store.ToolSandboxCheckpoint(ctx, v.AccountID, v.ID, p.ReadyCheckpointID)
		if err != nil {
			return 0, err
		}
		id, refused, err := h.startToolSession(ctx, store, acct, v, k, false)
		if err != nil {
			return 0, err
		}
		if refused != "" {
			return h.finishExample(ctx, store, v, exampleResult(v, nil, refused))
		}
		now := h.now().UTC()
		p.ExampleSessionID, p.ExampleStartedAt = id, &now
		return toolStepDelay, nil
	}
	sb, ok, err := h.toolSession(ctx, v, p.ExampleSessionID, api.SandboxToolErrExample)
	if err != nil || !ok {
		if v.Step == api.SandboxToolStepCleanup {
			v.Progress.Results = append(v.Progress.Results, exampleResult(v, nil, v.ErrorMessage))
		}
		return toolStepDelay, err
	}
	token := h.view(acct, sb, true).Token
	if token == "" {
		return h.finishExample(ctx, store, v, exampleResult(v, nil, "the sandbox could not authorize the command"))
	}
	if p.ExampleHandle == "" {
		return h.dispatchExample(ctx, store, v, token)
	}
	return h.pollExample(ctx, store, v, token)
}

// dispatchExample starts the command in the background, then writes the
// input to its stdin and ends it.
func (h *Handler) dispatchExample(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion, token string) (time.Duration, error) {
	p := &v.Progress
	if p.ExampleDispatching {
		return h.finishExample(ctx, store, v, exampleResult(v, nil, "the worker stopped while starting the command"))
	}
	p.ExampleDispatching = true
	if err := store.SaveSandboxToolVersion(ctx, *v, 0, false); err != nil {
		return 0, err
	}
	body := struct {
		Cmd            []string `json:"cmd"`
		Workdir        string   `json:"workdir"`
		Background     bool     `json:"background"`
		TimeoutMS      int      `json:"timeout_ms"`
		MaxOutputBytes int      `json:"max_output_bytes"`
	}{sandboxtool.CallArgv(v.Command), "/workspace", true, v.TimeoutSec * 1000, api.SandboxToolOutputMaxBytes + api.SandboxToolExampleLogMaxBytes + 1}
	raw, err := h.JobClient.SandboxData(ctx, p.ExampleSessionID, token, http.MethodPost, "/exec", nil, body)
	var res sandboxproto.ExecResult
	if err != nil || json.Unmarshal(raw, &res) != nil || res.Handle == "" {
		return h.finishExample(ctx, store, v, exampleResult(v, nil, "could not start the command in the sandbox"))
	}
	p.ExampleHandle, p.ExampleDispatching = res.Handle, false
	input := struct {
		Data []byte `json:"data"`
		EOF  bool   `json:"eof"`
	}{v.Examples[p.Example].Input, true}
	if _, err := h.JobClient.SandboxData(ctx, p.ExampleSessionID, token, http.MethodPost,
		"/exec/"+url.PathEscape(res.Handle)+"/input", nil, input); err != nil {
		return h.finishExample(ctx, store, v, exampleResult(v, nil, "could not send the input to the command"))
	}
	return toolPollDelay, nil
}

// pollExample reads the command's new output and judges it once it ends.
func (h *Handler) pollExample(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion, token string) (time.Duration, error) {
	p := &v.Progress
	q := url.Values{"stdout_offset": {strconv.FormatInt(p.ExampleStdoutOffset, 10)},
		"stderr_offset": {strconv.FormatInt(p.ExampleStderrOffset, 10)}, "max_bytes": {strconv.Itoa(api.SandboxMCPStreamMaxBytes)}}
	raw, err := h.JobClient.SandboxData(ctx, p.ExampleSessionID, token, http.MethodGet, "/exec/"+url.PathEscape(p.ExampleHandle), q, nil)
	if err != nil {
		var remote *api.APIError
		if errors.As(err, &remote) && remote.Problem.Status < http.StatusInternalServerError && remote.Problem.Status != http.StatusTooManyRequests {
			return h.finishExample(ctx, store, v, exampleResult(v, nil, "could not read the command's result"))
		}
		return toolPollDelay, nil
	}
	var out sandboxproto.ExecOutput
	if json.Unmarshal(raw, &out) != nil || out.Handle != p.ExampleHandle {
		return h.finishExample(ctx, store, v, exampleResult(v, nil, "the sandbox returned an unreadable command result"))
	}
	appendExampleOutput(p, out)
	if out.Running {
		return toolPollDelay, nil
	}
	code, _ := out.Exited()
	return h.finishExample(ctx, store, v, judgeExample(v, code, out.Signal))
}

// appendExampleOutput keeps the result's stdout up to the result bound (and
// marks overflow past it) and the last SandboxToolExampleLogMaxBytes of
// stderr.
func appendExampleOutput(p *agentstore.SandboxToolProgress, out sandboxproto.ExecOutput) {
	room := api.SandboxToolOutputMaxBytes - len(p.ExampleStdout)
	if len(out.Stdout) > room || out.SkippedOutput {
		p.ExampleOverflow = true
	}
	p.ExampleStdout = append(p.ExampleStdout, out.Stdout[:min(len(out.Stdout), max(room, 0))]...)
	p.ExampleStderr = append(p.ExampleStderr, out.Stderr...)
	if n := len(p.ExampleStderr) - api.SandboxToolExampleLogMaxBytes; n > 0 {
		p.ExampleStderr = p.ExampleStderr[n:]
	}
	p.ExampleStdoutOffset, p.ExampleStderrOffset = out.StdoutOffset, out.StderrOffset
}

// judgeExample turns a finished command into the example's result: it
// passes on exit 0 with one JSON object, matching the output schema.
func judgeExample(v *agentstore.SandboxToolVersion, code, signal int) api.SandboxToolExampleResult {
	p := &v.Progress
	res := exampleResult(v, &code, "")
	switch {
	case signal != 0:
		res.Error = fmt.Sprintf("the command was killed by signal %d (it may have run past timeout_sec %d)", signal, v.TimeoutSec)
	case code != 0:
		res.Error = fmt.Sprintf("the command exited %d", code)
	case p.ExampleOverflow:
		res.Error = fmt.Sprintf("the result is larger than %d bytes", api.SandboxToolOutputMaxBytes)
	default:
		var sch *jsonschema.Schema
		if sandboxtool.HasSchema(v.OutputSchema) {
			var err error
			if sch, err = sandboxtool.CompileSchema("output_schema", v.OutputSchema, true); err != nil {
				res.Error = err.Error()
				break
			}
		}
		result, err := sandboxtool.Result(sch, p.ExampleStdout)
		if err != nil {
			res.Error = err.Error()
			break
		}
		res.Passed, res.Output = true, result
	}
	return res
}

func exampleResult(v *agentstore.SandboxToolVersion, code *int, msg string) api.SandboxToolExampleResult {
	p := v.Progress
	res := api.SandboxToolExampleResult{ExitCode: code, Error: msg,
		StderrTail: sandboxtool.Tail(p.ExampleStderr, api.SandboxToolExampleLogMaxBytes)}
	if p.Example < len(v.Examples) {
		res.Name = v.Examples[p.Example].Name
	}
	if p.ExampleStartedAt != nil {
		res.DurationMS = time.Since(*p.ExampleStartedAt).Milliseconds()
	}
	return res
}

// finishExample records res, closes the example's session and moves on:
// to the next example, or to cleanup when res failed or none is left.
func (h *Handler) finishExample(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion, res api.SandboxToolExampleResult) (time.Duration, error) {
	p := &v.Progress
	if err := h.closeToolSession(ctx, store, v, p.ExampleSessionID); err != nil {
		return 0, err
	}
	p.Results = append(p.Results, res)
	p.Example++
	p.ExampleSessionID, p.ExampleHandle, p.ExampleStartedAt, p.ExampleDispatching = "", "", nil, false
	p.ExampleStdout, p.ExampleStderr, p.ExampleStdoutOffset, p.ExampleStderrOffset, p.ExampleOverflow = nil, nil, 0, 0, false
	if !res.Passed {
		failTool(v, api.SandboxToolErrExample, fmt.Sprintf("example %q failed: %s", res.Name, res.Error))
	}
	return 0, nil
}

// toolCleanup closes every session the pipeline left and deletes the
// checkpoints of a version that is not ready, or whose tool was deleted,
// then ends the version in its final state. A ready version of a deleted
// tool keeps state ready, for the record; its row is deleted.
func (h *Handler) toolCleanup(ctx context.Context, store ToolStore, v *agentstore.SandboxToolVersion) error {
	p := &v.Progress
	for _, id := range []string{p.CleanSessionID, p.ExampleSessionID} {
		if err := h.closeToolSession(ctx, store, v, id); err != nil {
			return err
		}
	}
	p.CleanSessionID, p.ExampleSessionID = "", ""
	final := p.FinalState
	switch {
	case v.State == api.SandboxToolReady:
		final = api.SandboxToolReady
	case final == "" || v.Deleted:
		final = api.SandboxToolFailed
		if v.ErrorCode == "" {
			v.ErrorCode, v.ErrorMessage = api.SandboxToolErrDeleted, "the tool was deleted while this version was publishing"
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
