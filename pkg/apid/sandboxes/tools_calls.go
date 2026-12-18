package sandboxes

// adr: 20261218142233 §6 — a call of a ready version. The input is checked
// against the version's input schema before anything is recorded; the call
// worker then runs it once in a session from the version's ready
// checkpoint. An Idempotency-Key makes a repeated request answer with the
// call the first made, so a lost reply is not run twice.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
	"github.com/onebox-faas/faas/pkg/sandboxtool"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// toolCallRequestMaxBytes bounds a call request: the input and its
// envelope.
var toolCallRequestMaxBytes = int64(api.SandboxToolInputMaxBytes + 4<<10)

// toolCallWaitPoll paces a request's wait for its call.
var toolCallWaitPoll = 250 * time.Millisecond

// CallTool handles POST /v1/sandbox-tools/{name}/calls: a queued call of
// the tool's newest ready version (or the version named), answered at once
// or, with ?wait=N, once it is done or N seconds have passed.
func (h *Handler) CallTool(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.tools(w, acct)
	if !ok {
		return
	}
	var body api.CallSandboxToolRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, toolCallRequestMaxBytes) {
		return
	}
	idx := acct.Plan.PlanIndex()
	if api.SandboxToolCallsActiveMax[idx] == 0 {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxToolCallsActiveMax", 0, 1))
		return
	}
	wait, prob := toolCallWait(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	name := r.PathValue("name")
	v, prob := h.callableVersion(r.Context(), store, acct, name, body.Version)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := toolInputProblem(v, body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	c, created, err := store.CreateSandboxToolCall(r.Context(), agentstore.SandboxToolCallCreate{AccountID: acct.ID,
		VersionID: v.ID, Input: body.Input, IdempotencyKey: r.Header.Get("Idempotency-Key"), ActiveMax: api.SandboxToolCallsActiveMax[idx]})
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, toolNotReady(name, "the version stopped being ready; call again"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.call", name, err))
		return
	}
	if created {
		h.auditTool(r.Context(), "sandbox.tool.called", acct.ID, name, v.N, "")
	}
	h.writeToolCall(w, r, store, c, wait, created)
}

// GetToolCall handles GET /v1/sandbox-tools/{name}/calls/{id}, waiting up
// to ?wait=N seconds for the call to finish.
func (h *Handler) GetToolCall(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.tools(w, acct)
	if !ok {
		return
	}
	wait, prob := toolCallWait(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	c, err := store.SandboxToolCall(r.Context(), acct.ID, r.PathValue("id"))
	if err == nil && c.ToolName != r.PathValue("name") {
		err = agentstore.ErrNotFound
	}
	if err != nil {
		api.WriteProblem(w, toolCallProblem(h, acct, r.PathValue("id"), err))
		return
	}
	h.writeToolCall(w, r, store, c, wait, false)
}

// writeToolCall answers with c once it is done or wait has passed: 202
// for a call just made that still runs, 200 otherwise.
func (h *Handler) writeToolCall(w http.ResponseWriter, r *http.Request, store ToolStore, c agentstore.SandboxToolCall,
	wait time.Duration, created bool) {
	deadline := time.Now().Add(wait)
	for !toolCallDone(c) && time.Now().Before(deadline) {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(toolCallWaitPoll):
		}
		next, err := store.SandboxToolCall(r.Context(), c.AccountID, c.ID)
		if err != nil {
			break
		}
		c = next
	}
	status := http.StatusOK
	if created && !toolCallDone(c) {
		status = http.StatusAccepted
	}
	view := toolCallView(c)
	if view.Files != nil {
		view.Files.URL = h.toolCallFilesLink(r.Context(), c.AccountID, view.Files)
	}
	httpkit.WriteJSON(w, status, view)
}

func toolCallDone(c agentstore.SandboxToolCall) bool {
	return c.State == api.SandboxToolCallSucceeded || c.State == api.SandboxToolCallFailed
}

func toolCallWait(r *http.Request) (time.Duration, *api.Problem) {
	raw := r.URL.Query().Get("wait")
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > api.SandboxToolCallWaitMaxSec {
		return 0, api.ErrValidation(fmt.Sprintf("wait must be 0 to %d seconds", api.SandboxToolCallWaitMaxSec))
	}
	return time.Duration(n) * time.Second, nil
}

// callableVersion is the version a call of name runs: version n, or the
// newest ready one.
func (h *Handler) callableVersion(ctx context.Context, store ToolStore, acct state.Account, name string,
	n int) (agentstore.SandboxToolVersion, *api.Problem) {
	if n < 0 {
		return agentstore.SandboxToolVersion{}, api.ErrValidation("version must be a number from 1")
	}
	tool, _, err := h.toolVersions(ctx, store, acct.ID, name, 0)
	if err == nil && n == 0 {
		if tool.LatestN == 0 {
			return agentstore.SandboxToolVersion{}, toolNotReady(name, "it has no ready version yet")
		}
		n = tool.LatestN
	}
	var versions []agentstore.SandboxToolVersion
	if err == nil {
		_, versions, err = h.toolVersions(ctx, store, acct.ID, name, n)
	}
	if err != nil {
		return agentstore.SandboxToolVersion{}, h.toolProblem(acct, "sandbox.tool.call", name, err)
	}
	if v := versions[0]; v.State != api.SandboxToolReady {
		return agentstore.SandboxToolVersion{}, toolNotReady(name, fmt.Sprintf("version %d is %s", v.N, v.State))
	}
	return versions[0], nil
}

func toolNotReady(name, why string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeSandboxToolNotReady, "Sandbox tool not ready",
		fmt.Sprintf("tool %q cannot be called: %s", name, why))
}

// toolInputProblem checks a call's input against v's input schema.
func toolInputProblem(v agentstore.SandboxToolVersion, body api.CallSandboxToolRequest) *api.Problem {
	invalid := func(detail string) *api.Problem {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxToolInputInvalid, "Invalid sandbox tool input", detail)
	}
	if len(body.Input) == 0 {
		return invalid("input is required: a JSON object the input schema accepts")
	}
	if len(body.Input) > api.SandboxToolInputMaxBytes {
		return invalid(fmt.Sprintf("input is %d bytes; the limit is %d", len(body.Input), api.SandboxToolInputMaxBytes))
	}
	sch, err := sandboxtool.CompileSchema("input_schema", v.InputSchema, true)
	if err != nil {
		return invalid(err.Error())
	}
	if err := sandboxtool.ValidateInstance(sch, body.Input); err != nil {
		return invalid("input: " + err.Error())
	}
	return nil
}

func toolCallProblem(h *Handler, acct state.Account, id string, err error) *api.Problem {
	if errors.Is(err, agentstore.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxToolNotFound, "Sandbox tool call not found",
			fmt.Sprintf("the tool has no call %q (calls are kept %d days)", id, api.SandboxToolCallRetentionDays))
	}
	return h.problem(acct, "sandbox.tool.call.read", err)
}

func toolCallView(c agentstore.SandboxToolCall) api.SandboxToolCall {
	out := api.SandboxToolCall{ID: c.ID, Tool: c.ToolName, Version: c.N, State: c.State, Output: c.Output, ExitCode: c.ExitCode,
		StderrTail: c.StderrTail, CreatedAt: c.CreatedAt, StartedAt: c.StartedAt, FinishedAt: c.FinishedAt}
	if c.ErrorCode != "" {
		out.Error = &api.SandboxToolError{Code: c.ErrorCode, Message: c.ErrorMessage}
	}
	var files api.PersistSandboxWorkspaceResponse
	if len(c.Files) > 0 && json.Unmarshal(c.Files, &files) == nil && files.SnapshotID != "" {
		out.Files = &api.SandboxToolCallFiles{SnapshotID: files.SnapshotID, Bytes: files.Bytes, SHA256: files.SHA256,
			Entries: files.Entries, ExpiresAt: files.ExpiresAt}
	}
	if c.StartedAt != nil && c.FinishedAt != nil {
		out.DurationMS = c.FinishedAt.Sub(*c.StartedAt).Milliseconds()
	}
	return out
}

// toolCallFilesLink signs a download of a call's file archive for this
// read, as an archive link does; empty once the archive is gone.
func (h *Handler) toolCallFilesLink(ctx context.Context, accountID string, files *api.SandboxToolCallFiles) string {
	if h.Tokens == nil || h.Files == nil {
		return ""
	}
	snap, err := h.readySnapshot(ctx, accountID, files.SnapshotID)
	if err != nil {
		return ""
	}
	expires := h.now().Add(time.Duration(api.SandboxFileLinkDefaultSec) * time.Second)
	if snap.ExpiresAt.Before(expires) {
		expires = snap.ExpiresAt
	}
	ticket, err := h.Tokens.SignSnapshot(sandboxtoken.SnapshotClaims{SnapshotID: snap.ID, AccountID: accountID, ExpiresAt: expires})
	if err != nil {
		return ""
	}
	return "/v1/sandbox-snapshots/" + snap.ID + "/archive?" + url.Values{api.SandboxFileLinkTokenParam: {ticket}}.Encode()
}

// RunToolCalls runs the sandbox tool call worker until ctx ends.
func (h *Handler) RunToolCalls(ctx context.Context) {
	store, ok := h.Store.(ToolStore)
	if !ok || !h.toolsOn() || h.JobClient == nil || h.JobAccount == nil {
		return
	}
	ticker := time.NewTicker(toolPollDelay)
	defer ticker.Stop()
	var nextPrune time.Time
	for ctx.Err() == nil {
		if !h.now().Before(nextPrune) {
			pruneCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			if err := store.PruneSandboxToolCalls(pruneCtx); err == nil {
				nextPrune = h.now().Add(time.Hour)
			}
			stop()
		}
		err := h.ProcessToolCall(ctx, store)
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, agentstore.ErrSandboxToolCallLeaseLost) &&
			ctx.Err() == nil && h.Log != nil {
			h.Log.WarnContext(ctx, "process sandbox tool call", "err", err)
		}
		if errors.Is(err, agentstore.ErrNotFound) {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}
}

// ProcessToolCall runs one leased step of one call; ErrNotFound when no
// step is due.
func (h *Handler) ProcessToolCall(ctx context.Context, store ToolStore) error {
	claimCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	c, err := store.ClaimSandboxToolCall(claimCtx)
	stop()
	if err != nil {
		return err
	}
	stepCtx, cancel := context.WithTimeout(ctx, toolStepTimeout)
	delay, err := h.stepToolCall(stepCtx, store, &c)
	cancel()
	if err != nil {
		return err
	}
	saveCtx, stopSave := context.WithTimeout(ctx, 3*time.Second)
	defer stopSave()
	return store.SaveSandboxToolCall(saveCtx, c, delay, true)
}

// stepToolCall advances c by one run step and records its result once the
// run ends.
func (h *Handler) stepToolCall(ctx context.Context, store ToolStore, c *agentstore.SandboxToolCall) (time.Duration, error) {
	acct, err := h.JobAccount(ctx, c.AccountID)
	if err != nil {
		return 0, err
	}
	spec := toolRunSpec{AccountID: c.AccountID, VersionID: c.VersionID, ToolName: c.ToolName, N: c.N,
		CheckpointID: c.ReadyCheckpointID, Command: c.Command, TimeoutSec: c.TimeoutSec, OutputSchema: c.OutputSchema,
		Input: c.Input, ExpiresAt: c.CreatedAt.Add(toolCallBudget(c.TimeoutSec)).Add(time.Minute), Files: true}
	switch {
	case c.Deleted && c.Run.Handle == "":
		// A command already sent finishes; one not yet sent never starts.
		return h.failToolCall(ctx, store, spec, c, api.SandboxToolCallErrDeleted, "the tool was deleted")
	case h.now().Sub(c.CreatedAt) > toolCallBudget(c.TimeoutSec):
		return h.failToolCall(ctx, store, spec, c, api.SandboxToolCallErrTimeout,
			fmt.Sprintf("the call did not finish within %s", toolCallBudget(c.TimeoutSec)))
	}
	delay, res, err := h.stepToolRun(ctx, store, acct, spec, &c.Run, func() error {
		return store.SaveSandboxToolCall(ctx, *c, 0, false)
	})
	if err != nil {
		return 0, err
	}
	if res == nil {
		if c.Run.SessionID != "" {
			c.State = api.SandboxToolCallRunning
		}
		return delay, nil
	}
	c.ExitCode, c.StderrTail = res.ExitCode, res.StderrTail
	if res.Files != nil {
		raw, err := json.Marshal(res.Files)
		if err != nil {
			return 0, fmt.Errorf("encode call files: %w", err)
		}
		c.Files = raw
	}
	if res.Passed {
		c.State, c.Output = api.SandboxToolCallSucceeded, res.Output
		return 0, nil
	}
	c.State, c.ErrorCode, c.ErrorMessage = api.SandboxToolCallFailed, res.Code, res.Error
	return 0, nil
}

// toolCallBudget is how long a call may take: its session's start and its
// command's timeout.
func toolCallBudget(timeoutSec int) time.Duration {
	return time.Duration(api.SandboxToolCallStartSec+timeoutSec) * time.Second
}

func (h *Handler) failToolCall(ctx context.Context, store ToolStore, spec toolRunSpec, c *agentstore.SandboxToolCall,
	code, msg string) (time.Duration, error) {
	_, res, err := h.endToolRun(ctx, store, spec, &c.Run, toolRunResult{Code: code, Error: msg})
	if err != nil {
		return 0, err
	}
	c.State, c.ErrorCode, c.ErrorMessage, c.StderrTail = api.SandboxToolCallFailed, res.Code, res.Error, res.StderrTail
	return 0, nil
}
