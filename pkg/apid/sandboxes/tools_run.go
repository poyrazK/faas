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

	"github.com/google/uuid"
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
	// Files archives what the command left under SandboxToolFilesDir (a
	// call; examples at publish do not).
	Files bool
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
	Files      *api.PersistSandboxWorkspaceResponse
	// PlanLimited: the owner's plan limit refused the run's session.
	PlanLimited bool
}

// toolRefusal says why a session was not started. PlanLimited is the
// account's own limit, not a platform failure.
type toolRefusal struct {
	Reason      string
	PlanLimited bool
}

// stepToolRun advances run by one step and returns the delay until the
// next. Once the run ends it returns its result, with the session closed
// and run cleared. fence records run durably, keeping the caller's lease,
// before its session starts and before the command is sent.
func (h *Handler) stepToolRun(ctx context.Context, store ToolStore, acct state.Account, spec toolRunSpec,
	run *agentstore.SandboxToolRun, fence func() error) (time.Duration, *toolRunResult, error) {
	if run.SessionID == "" {
		// Record the session's id before it starts: a worker that stops at
		// any point after leaves a session the next one finds and closes.
		run.SessionID, run.Starting = uuid.NewString(), true
		if err := fence(); err != nil {
			return 0, nil, err
		}
	}
	if run.Starting {
		refused, err := h.startToolSession(ctx, store, acct, spec, run.SessionID, false)
		if err != nil {
			return 0, nil, err
		}
		if refused != nil {
			return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrStart, Error: refused.Reason,
				PlanLimited: refused.PlanLimited})
		}
		now := h.now().UTC()
		run.Starting, run.StartedAt = false, &now
		return h.toolRunDelay(run, toolStepDelay), nil, nil
	}
	ready, ended, err := h.toolSession(ctx, spec.AccountID, run.SessionID)
	switch {
	case err != nil:
		return 0, nil, err
	case ended != "" && (run.Exited || run.Ended):
		return h.endExitedToolRun(ctx, store, spec, run, fence)
	case ended != "":
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrStart, Error: ended})
	case !ready:
		return h.toolRunDelay(run, toolStepDelay), nil, nil
	}
	sb, err := h.Store.Sandbox(ctx, spec.AccountID, run.SessionID)
	if err != nil {
		return 0, nil, err
	}
	token := h.view(acct, sb, true).Token
	if token == "" && (run.Exited || run.Ended) {
		return h.endExitedToolRun(ctx, store, spec, run, fence)
	}
	if token == "" {
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrStart,
			Error: "the sandbox could not authorize the command"})
	}
	switch {
	case run.Handle == "":
		return h.dispatchToolRun(ctx, store, spec, run, token, fence)
	case run.Exited:
		return h.collectToolRunFiles(ctx, store, spec, run, token, fence)
	}
	return h.pollToolRun(ctx, store, spec, run, token)
}

// toolRunDelay paces run's next look at its session or command: often while
// it is new, since most sessions start and most commands end within a
// second or two, then every slow.
func (h *Handler) toolRunDelay(run *agentstore.SandboxToolRun, slow time.Duration) time.Duration {
	if run.StartedAt == nil {
		return slow
	}
	switch age := h.now().Sub(*run.StartedAt); {
	case age < 3*time.Second:
		return 200 * time.Millisecond
	case age < 10*time.Second:
		return 500 * time.Millisecond
	}
	return slow
}

// endExitedToolRun ends a run whose command finished before its session
// ended (a drained node, a close, expiry) or could no longer be reached:
// the output already collected is judged, never reported as a start
// failure; one whose output was still being read fails. An archive of its files that
// was requested may still have been made; otherwise the files are lost
// with the session and the result stands on its output.
func (h *Handler) endExitedToolRun(ctx context.Context, store ToolStore, spec toolRunSpec, run *agentstore.SandboxToolRun,
	fence func() error) (time.Duration, *toolRunResult, error) {
	if run.FilesAttempt != "" {
		return h.collectToolRunFiles(ctx, store, spec, run, "", fence)
	}
	if !run.Exited {
		// Its output was still being read: judge none of it.
		code := run.ExitCode
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrTool, ExitCode: &code,
			Error: "the sandbox ended before the command's whole result was read"})
	}
	return h.endToolRun(ctx, store, spec, run, judgeToolRun(spec, run, run.ExitCode, run.Signal))
}

// startToolSession starts one ephemeral session, with the id the caller
// recorded for it, from a checkpoint the version owns (disk only for the clean boot), labelled with the tool. A
// plan limit refuses it with the problem's detail.
func (h *Handler) startToolSession(ctx context.Context, store ToolStore, acct state.Account, spec toolRunSpec,
	sessionID string, diskOnly bool) (*toolRefusal, error) {
	idx := acct.Plan.PlanIndex()
	k, err := store.ToolSandboxCheckpoint(ctx, spec.AccountID, spec.VersionID, spec.CheckpointID)
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		return nil, fmt.Errorf("read the version's checkpoint: %w", err)
	}
	// A checkpoint that is gone has no source: the start below refuses it, or
	// finds the session it already started. The sessions get none of the
	// source's credentials.
	rules, err := h.startRules(ctx, spec.AccountID, k.SourceID, false)
	if err != nil {
		return nil, err
	}
	_, err = store.StartSandboxCheckpoint(ctx, agentstore.SandboxCheckpointStart{AccountID: spec.AccountID, Rules: rules,
		Ref: spec.CheckpointID, Count: 1, Kind: api.SandboxKindEphemeral, ToolVersionID: spec.VersionID, DiskOnly: diskOnly, SessionID: sessionID,
		Labels:    map[string]string{"gregale.tool": spec.ToolName, "gregale.tool_version": strconv.Itoa(spec.N)},
		ExpiresAt: spec.ExpiresAt, QueuedMax: api.AgentRunQueuedPerAccount[idx], PersistentMax: api.SandboxPersistentMax[idx]})
	var limit *agentstore.LimitError
	switch {
	case errors.As(err, &limit):
		return &toolRefusal{Reason: h.problem(acct, "sandbox.tool.run", err).Detail, PlanLimited: true}, nil
	case errors.Is(err, agentstore.ErrNotFound):
		return &toolRefusal{Reason: "the version's ready checkpoint is gone"}, nil
	}
	return nil, err
}

// heldByPlan reports whether session id never started because the account's
// other sessions fill its plan's concurrency or memory: agentd leaves it queued. It
// only classifies a failure in the metrics, so a failed read is false.
func (h *Handler) heldByPlan(ctx context.Context, store ToolStore, accountID, id string) bool {
	if id == "" {
		return false
	}
	sb, err := h.Store.Sandbox(ctx, accountID, id)
	if err != nil || sb.State != agentstore.SandboxQueued {
		return false
	}
	full, err := store.SandboxCapacityFull(ctx, accountID, sb.RAMMB)
	return err == nil && full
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
	// The guest applies max_output_bytes to each stream, and the gateway
	// refuses more than the plan's SandboxExecOutputMaxBytes.
	body := struct {
		Cmd            []string `json:"cmd"`
		Workdir        string   `json:"workdir"`
		Background     bool     `json:"background"`
		TimeoutMS      int      `json:"timeout_ms"`
		MaxOutputBytes int      `json:"max_output_bytes"`
	}{sandboxtool.CallArgv(spec.Command), "/workspace", true, spec.TimeoutSec * 1000,
		api.SandboxToolOutputMaxBytes}
	raw, err := h.JobClient.SandboxData(ctx, run.SessionID, token, http.MethodPost, "/exec", nil, body)
	var res sandboxproto.ExecResult
	if err != nil || json.Unmarshal(raw, &res) != nil || res.Handle == "" {
		h.logToolDispatch(ctx, spec, run, "start", err)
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
		h.logToolDispatch(ctx, spec, run, "input", err)
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrDispatch,
			Error: "could not send the input to the command"})
	}
	return h.toolRunDelay(run, toolPollDelay), nil, nil
}

// logToolDispatch records why the sandbox did not take a run's command or
// input; the run's own error says only that it did not.
func (h *Handler) logToolDispatch(ctx context.Context, spec toolRunSpec, run *agentstore.SandboxToolRun, step string, err error) {
	if h.Log == nil {
		return
	}
	if err == nil {
		err = errors.New("the sandbox answered no command handle")
	}
	h.Log.WarnContext(ctx, "sandbox tool command not dispatched", "step", step, "account_id", spec.AccountID,
		"version_id", spec.VersionID, "sandbox_id", run.SessionID, "err", err)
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
		return h.toolRunDelay(run, toolPollDelay), nil, nil
	}
	var out sandboxproto.ExecOutput
	if json.Unmarshal(raw, &out) != nil || out.Handle != run.Handle {
		return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrDispatch,
			Error: "the sandbox returned an unreadable command result"})
	}
	more := appendRunOutput(run, out)
	if out.Running {
		return h.toolRunDelay(run, toolPollDelay), nil, nil
	}
	if !run.Ended {
		code, _ := out.Exited()
		run.Ended, run.ExitCode, run.Signal = true, code, out.Signal
	}
	if more {
		// The command exited, but a read returns at most max_bytes of each
		// stream: read on until both are drained before judging.
		return 0, nil, nil
	}
	if spec.Files {
		run.Exited = true
		return 0, nil, nil
	}
	return h.endToolRun(ctx, store, spec, run, judgeToolRun(spec, run, run.ExitCode, run.Signal))
}

// collectToolRunFiles archives the files the command left under
// SandboxToolFilesDir, then ends the run with its judged result. The
// archive's attempt is recorded before it is requested; a reclaimed run
// finds the archive that attempt made or fails, never archives twice.
func (h *Handler) collectToolRunFiles(ctx context.Context, store ToolStore, spec toolRunSpec, run *agentstore.SandboxToolRun,
	token string, fence func() error) (time.Duration, *toolRunResult, error) {
	res := judgeToolRun(spec, run, run.ExitCode, run.Signal)
	if run.FilesAttempt == "" {
		has, err := h.toolRunHasFiles(ctx, run.SessionID, token)
		if err != nil {
			return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrFiles,
				Error: "could not look for the command's files", ExitCode: res.ExitCode})
		}
		if !has {
			return h.endToolRun(ctx, store, spec, run, res)
		}
		run.FilesAttempt = uuid.NewString()
		if err := fence(); err != nil {
			return 0, nil, err
		}
		archive, err := h.persistJobWorkspace(ctx, run.SessionID, token, api.SandboxToolFilesDir, run.FilesAttempt)
		if err == nil && archive.SnapshotID != "" {
			res.Files = &archive
			return h.endToolRun(ctx, store, spec, run, res)
		}
	}
	// The request failed, timed out or ran under an earlier lease: the
	// compute node may still have committed the archive.
	lookupCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer stop()
	snap, err := h.readySnapshot(lookupCtx, spec.AccountID, sandboxproto.JobArchiveSnapshotID(run.SessionID, run.FilesAttempt))
	if err == nil && snap.SandboxID == run.SessionID {
		res.Files = &api.PersistSandboxWorkspaceResponse{SnapshotID: snap.ID, Bytes: snap.Bytes, SHA256: snap.SHA256,
			ExpiresAt: snap.ExpiresAt, EntriesUnknown: true}
		return h.endToolRun(ctx, store, spec, run, res)
	}
	if err != nil && !errors.Is(err, agentstore.ErrNotFound) {
		return 0, nil, err
	}
	return h.endToolRun(ctx, store, spec, run, toolRunResult{Code: api.SandboxToolCallErrFiles,
		Error: "could not save the command's files under " + api.SandboxToolFilesDir, ExitCode: res.ExitCode})
}

// toolRunHasFiles reports whether the command left any entry under
// SandboxToolFilesDir.
func (h *Handler) toolRunHasFiles(ctx context.Context, sessionID, token string) (bool, error) {
	body := struct {
		Cmd       []string `json:"cmd"`
		TimeoutMS int      `json:"timeout_ms"`
	}{[]string{"/bin/sh", "-c", `[ -d "$1" ] && [ -n "$(ls -A "$1")" ]`, "sh", api.SandboxToolFilesDir}, 10_000}
	raw, err := h.JobClient.SandboxData(ctx, sessionID, token, http.MethodPost, "/exec", nil, body)
	if err != nil {
		return false, err
	}
	var res sandboxproto.ExecResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return false, fmt.Errorf("decode files check: %w", err)
	}
	return res.ExitCode == 0 && res.Signal == 0 && !res.TimedOut, nil
}

// appendRunOutput keeps the result's stdout up to the result bound (and
// marks overflow past it) and the last SandboxToolExampleLogMaxBytes of
// stderr. Only skipped stdout is an overflow: stderr is a log tail, and
// SkippedOutput covers both streams. It reports whether a stream filled
// its read, so more output may wait.
func appendRunOutput(run *agentstore.SandboxToolRun, out sandboxproto.ExecOutput) bool {
	room := api.SandboxToolOutputMaxBytes - len(run.Stdout)
	stdoutSkipped := out.StdoutOffset-int64(len(out.Stdout)) > run.StdoutOffset
	if len(out.Stdout) > room || stdoutSkipped {
		run.Overflow = true
	}
	more := len(out.Stdout) >= api.SandboxMCPStreamMaxBytes || len(out.Stderr) >= api.SandboxMCPStreamMaxBytes
	run.Stdout = append(run.Stdout, out.Stdout[:min(len(out.Stdout), max(room, 0))]...)
	run.Stderr = append(run.Stderr, out.Stderr...)
	if n := len(run.Stderr) - api.SandboxToolExampleLogMaxBytes; n > 0 {
		run.Stderr = run.Stderr[n:]
	}
	run.StdoutOffset, run.StderrOffset = out.StdoutOffset, out.StderrOffset
	return more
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
