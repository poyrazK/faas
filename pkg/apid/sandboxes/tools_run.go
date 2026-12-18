package sandboxes

// adr: 20261218142233 §4.4, §6 — one run of a tool version's command: a
// session from a checkpoint the version owns, the command started in the
// background with the input written to its stdin, its output polled until
// it ends, the result judged, the session closed. Publish runs each example
// this way and every call is one run.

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

// toolRunSpec is what one run executes.
type toolRunSpec struct {
	AccountID    string
	VersionID    string
	ToolName     string
	N            int
	CheckpointID string
	Command      []string
	TimeoutSec   int
	OutputSchema json.RawMessage
	Input        json.RawMessage
	// ExpiresAt bounds the run's session.
	ExpiresAt time.Time
}

// toolRunResult is a finished run. Code is the failure:
// SandboxToolCallErrTool when the command ran and failed or returned a bad
// result, otherwise the platform's (start, dispatch).
type toolRunResult struct {
	Passed     bool
	ExitCode   *int
	Output     json.RawMessage
	Code       string
	Error      string
	StderrTail string
	DurationMS int64
}

// stepToolRun advances run by one step and returns the delay until the
// next. Once the run ends it returns its result, with the session closed
// and run cleared. fence records run durably, keeping the caller's lease,
// before the command is sent.
func (h *Handler) stepToolRun(ctx context.Context, store ToolStore, acct state.Account, spec toolRunSpec,
	run *agentstore.SandboxToolRun, fence func() error) (time.Duration, *toolRunResult, error) {
	if run.SessionID == "" {
		id, refused, err := h.startToolSession(ctx, store, acct, spec, false)
		if err != nil {
			return 0, nil, err
		}
		if refused != "" {
			return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrStart, Error: refused})
		}
		now := h.now().UTC()
		run.SessionID, run.StartedAt = id, &now
		return toolStepDelay, nil, nil
	}
	ready, ended, err := h.toolSession(ctx, spec.AccountID, run.SessionID)
	switch {
	case err != nil:
		return 0, nil, err
	case ended != "":
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrStart, Error: ended})
	case !ready:
		return toolStepDelay, nil, nil
	}
	sb, err := h.Store.Sandbox(ctx, spec.AccountID, run.SessionID)
	if err != nil {
		return 0, nil, err
	}
	token := h.view(acct, sb, true).Token
	if token == "" {
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrStart,
			Error: "the sandbox could not authorize the command"})
	}
	if run.Handle == "" {
		return h.dispatchToolRun(ctx, store, spec, run, token, fence)
	}
	return h.pollToolRun(ctx, store, spec, run, token)
}

// startToolSession starts one ephemeral session from a checkpoint the
// version owns (disk only for the clean boot), labelled with the tool. A
// plan limit refuses it with the problem's detail.
func (h *Handler) startToolSession(ctx context.Context, store ToolStore, acct state.Account, spec toolRunSpec,
	diskOnly bool) (string, string, error) {
	idx := acct.Plan.PlanIndex()
	sessions, err := store.StartSandboxCheckpoint(ctx, agentstore.SandboxCheckpointStart{AccountID: spec.AccountID,
		Ref: spec.CheckpointID, Count: 1, Kind: api.SandboxKindEphemeral, ToolVersionID: spec.VersionID, DiskOnly: diskOnly,
		Labels:    map[string]string{"gregale.tool": spec.ToolName, "gregale.tool_version": strconv.Itoa(spec.N)},
		ExpiresAt: spec.ExpiresAt, QueuedMax: api.AgentRunQueuedPerAccount[idx], PersistentMax: api.SandboxPersistentMax[idx]})
	var limit *agentstore.LimitError
	switch {
	case errors.As(err, &limit):
		return "", h.problem(acct, "sandbox.tool.run", err).Detail, nil
	case errors.Is(err, agentstore.ErrNotFound):
		return "", "the version's ready checkpoint is gone", nil
	case err != nil:
		return "", "", err
	case len(sessions) != 1:
		return "", "", errors.New("sandbox tool: checkpoint start returned no session")
	}
	return sessions[0].ID, "", nil
}

// toolSession reads a run's session: ready when it runs (ready or frozen),
// ended with why when it ended before.
func (h *Handler) toolSession(ctx context.Context, accountID, id string) (bool, string, error) {
	sb, err := h.Store.Sandbox(ctx, accountID, id)
	if errors.Is(err, agentstore.ErrNotFound) {
		return false, "the session is gone", nil
	}
	if err != nil {
		return false, "", err
	}
	if agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
		if sb.OutcomeCode != "" {
			return false, fmt.Sprintf("the session ended (%s): %s", sb.OutcomeCode, sb.OutcomeMessage), nil
		}
		return false, "the session ended before it was ready", nil
	}
	return sb.State == agentstore.SandboxReady || sb.State == agentstore.SandboxFrozen, "", nil
}

func (h *Handler) closeToolSession(ctx context.Context, store ToolStore, accountID, id string) error {
	if id == "" {
		return nil
	}
	_, err := store.CloseSandbox(ctx, accountID, id)
	if errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, agentstore.ErrFinished) || errors.Is(err, agentstore.ErrSandboxNotLive) {
		return nil
	}
	return err
}

// dispatchToolRun starts the command in the background, then writes the
// input to its stdin and ends it.
func (h *Handler) dispatchToolRun(ctx context.Context, store ToolStore, spec toolRunSpec, run *agentstore.SandboxToolRun,
	token string, fence func() error) (time.Duration, *toolRunResult, error) {
	if run.Dispatching {
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrDispatch,
			Error: "the worker stopped while starting the command"})
	}
	run.Dispatching = true
	if err := fence(); err != nil {
		return 0, nil, err
	}
	body := struct {
		Cmd            []string `json:"cmd"`
		Workdir        string   `json:"workdir"`
		Background     bool     `json:"background"`
		TimeoutMS      int      `json:"timeout_ms"`
		MaxOutputBytes int      `json:"max_output_bytes"`
	}{sandboxtool.CallArgv(spec.Command), "/workspace", true, spec.TimeoutSec * 1000,
		api.SandboxToolOutputMaxBytes + api.SandboxToolExampleLogMaxBytes + 1}
	raw, err := h.JobClient.SandboxData(ctx, run.SessionID, token, http.MethodPost, "/exec", nil, body)
	var res sandboxproto.ExecResult
	if err != nil || json.Unmarshal(raw, &res) != nil || res.Handle == "" {
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrDispatch,
			Error: "could not start the command in the sandbox"})
	}
	run.Handle, run.Dispatching = res.Handle, false
	input := struct {
		Data []byte `json:"data"`
		EOF  bool   `json:"eof"`
	}{spec.Input, true}
	if _, err := h.JobClient.SandboxData(ctx, run.SessionID, token, http.MethodPost,
		"/exec/"+url.PathEscape(res.Handle)+"/input", nil, input); err != nil {
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrDispatch,
			Error: "could not send the input to the command"})
	}
	return toolPollDelay, nil, nil
}

// pollToolRun reads the command's new output and judges it once it ends.
func (h *Handler) pollToolRun(ctx context.Context, store ToolStore, spec toolRunSpec, run *agentstore.SandboxToolRun,
	token string) (time.Duration, *toolRunResult, error) {
	q := url.Values{"stdout_offset": {strconv.FormatInt(run.StdoutOffset, 10)},
		"stderr_offset": {strconv.FormatInt(run.StderrOffset, 10)}, "max_bytes": {strconv.Itoa(api.SandboxMCPStreamMaxBytes)}}
	raw, err := h.JobClient.SandboxData(ctx, run.SessionID, token, http.MethodGet, "/exec/"+url.PathEscape(run.Handle), q, nil)
	if err != nil {
		var remote *api.APIError
		if errors.As(err, &remote) && remote.Problem.Status < http.StatusInternalServerError && remote.Problem.Status != http.StatusTooManyRequests {
			return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrDispatch,
				Error: "could not read the command's result"})
		}
		return toolPollDelay, nil, nil
	}
	var out sandboxproto.ExecOutput
	if json.Unmarshal(raw, &out) != nil || out.Handle != run.Handle {
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrDispatch,
			Error: "the sandbox returned an unreadable command result"})
	}
	appendRunOutput(run, out)
	if out.Running {
		return toolPollDelay, nil, nil
	}
	code, _ := out.Exited()
	return h.endToolRun(ctx, store, spec, run, judgeToolRun(spec, run, code, out.Signal))
}

// appendRunOutput keeps the result's stdout up to the result bound (and
// marks overflow past it) and the last SandboxToolExampleLogMaxBytes of
// stderr.
func appendRunOutput(run *agentstore.SandboxToolRun, out sandboxproto.ExecOutput) {
	room := api.SandboxToolOutputMaxBytes - len(run.Stdout)
	if len(out.Stdout) > room || out.SkippedOutput {
		run.Overflow = true
	}
	run.Stdout = append(run.Stdout, out.Stdout[:min(len(out.Stdout), max(room, 0))]...)
	run.Stderr = append(run.Stderr, out.Stderr...)
	if n := len(run.Stderr) - api.SandboxToolExampleLogMaxBytes; n > 0 {
		run.Stderr = run.Stderr[n:]
	}
	run.StdoutOffset, run.StderrOffset = out.StdoutOffset, out.StderrOffset
}

// judgeToolRun turns a finished command into the run's result: it passes
// on exit 0 with one JSON object, matching the output schema.
func judgeToolRun(spec toolRunSpec, run *agentstore.SandboxToolRun, code, signal int) toolRunResult {
	res := toolRunResult{ExitCode: &code, Code: api.SandboxToolCallErrTool}
	switch {
	case signal != 0:
		res.Error = fmt.Sprintf("the command was killed by signal %d (it may have run past timeout_sec %d)", signal, spec.TimeoutSec)
	case code != 0:
		res.Error = fmt.Sprintf("the command exited %d", code)
	case run.Overflow:
		res.Error = fmt.Sprintf("the result is larger than %d bytes", api.SandboxToolOutputMaxBytes)
	default:
		var sch *jsonschema.Schema
		if sandboxtool.HasSchema(spec.OutputSchema) {
			var err error
			if sch, err = sandboxtool.CompileSchema("output_schema", spec.OutputSchema, true); err != nil {
				res.Error = err.Error()
				break
			}
		}
		result, err := sandboxtool.Result(sch, run.Stdout)
		if err != nil {
			res.Error = err.Error()
			break
		}
		res.Passed, res.Output, res.Code = true, result, ""
	}
	return res
}

// endToolRun closes the run's session and returns res with its stderr
// tail and duration; run is cleared.
func (h *Handler) endToolRun(ctx context.Context, store ToolStore, spec toolRunSpec, run *agentstore.SandboxToolRun,
	res toolRunResult) (time.Duration, *toolRunResult, error) {
	if err := h.closeToolSession(ctx, store, spec.AccountID, run.SessionID); err != nil {
		return 0, nil, err
	}
	res.StderrTail = sandboxtool.Tail(run.Stderr, api.SandboxToolExampleLogMaxBytes)
	if run.StartedAt != nil {
		res.DurationMS = h.now().Sub(*run.StartedAt).Milliseconds()
	}
	*run = agentstore.SandboxToolRun{}
	return 0, &res, nil
}
