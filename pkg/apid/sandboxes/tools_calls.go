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
	"strings"
	"sync"
	"time"
	"unicode/utf8"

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

// toolCallAnswerReserve is what a waiting request keeps of its time budget,
// so it answers with the unfinished call instead of being cut without one.
const toolCallAnswerReserve = time.Second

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
	wait, prob := toolCallWait(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	name, key := r.PathValue("name"), strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	if len(key) > 255 || !utf8.ValidString(key) {
		api.WriteProblem(w, api.ErrValidation("Idempotency-Key must be at most 255 bytes of UTF-8"))
		return
	}
	if done := h.repeatedToolCall(w, r, store, acct, name, key, wait); done {
		return
	}
	create, prob := h.toolCallCreate(r.Context(), store, acct, name, body.Version)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := toolInputProblem(create.version, body); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := h.toolCallGate(r.Context(), acct, create.payer, name); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	create.Input, create.IdempotencyKey = body.Input, key
	c, created, err := store.CreateSandboxToolCall(r.Context(), create.SandboxToolCallCreate)
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, toolNotReady(name, "the version stopped being ready; call again"))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.toolProblem(create.payer, "sandbox.tool.call", name, err))
		return
	}
	if !created && !h.toolCallIsFor(r.Context(), c, acct, name) {
		api.WriteProblem(w, api.ErrIdempotencyKeyReused())
		return
	}
	if created {
		h.wakeToolCallWorker()
		h.auditToolCall(r.Context(), acct, create, name)
	}
	h.writeToolCall(w, r, store, c, wait, created)
}

// repeatedToolCall answers a repeated Idempotency-Key with the call it made,
// as it is now, before the version is resolved again: a retry after the
// version stopped being ready or the grant ended still finds its call. A key
// the caller used on another tool is refused. It reports whether it
// answered.
func (h *Handler) repeatedToolCall(w http.ResponseWriter, r *http.Request, store ToolStore, acct state.Account, name, key string,
	wait time.Duration) bool {
	if key == "" {
		return false
	}
	c, err := store.SandboxToolCallByKey(r.Context(), acct.ID, key)
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return false
	case err != nil:
		api.WriteProblem(w, h.toolProblem(acct, "sandbox.tool.call", name, err))
	case !h.toolCallIsFor(r.Context(), c, acct, name):
		api.WriteProblem(w, api.ErrIdempotencyKeyReused())
	default:
		h.writeToolCall(w, r, store, c, wait, false)
	}
	return true
}

// toolCallIsFor reports whether c is a call acct made of name: its own tool
// TOOL, or OWNER.TOOL where OWNER is the account c's tool belongs to.
func (h *Handler) toolCallIsFor(ctx context.Context, c agentstore.SandboxToolCall, acct state.Account, name string) bool {
	return c.CallerAccountID == acct.ID && h.toolCallNamed(ctx, acct, c, name)
}

// toolCallGate refuses a new call the way a new session is refused: when
// the calling agent key is at its monthly budget (ADR-20261209153953 §4),
// and when the account that pays for the call's session is at its spend cap
// (ADR-20261214155209 amendment 4). A call runs a session on the payer's
// meter, so without the gate a capped account kept spending through its
// tools. A grantee is told the tool cannot run, not the owner's figures.
func (h *Handler) toolCallGate(ctx context.Context, caller, payer state.Account, name string) *api.Problem {
	if prob := h.budgetGate(ctx, caller); prob != nil {
		return prob
	}
	if h.SpendCapReached == nil {
		return nil
	}
	prob := h.SpendCapReached(ctx, payer)
	if prob != nil && payer.ID != caller.ID {
		return toolNotReady(name, "its owner's account cannot run calls now; ask the owner, or try again next month")
	}
	return prob
}

// toolCall is a call about to be recorded: the version it runs and the
// account that pays for it, the tool's owner.
type toolCall struct {
	agentstore.SandboxToolCallCreate
	version agentstore.SandboxToolVersion
	payer   state.Account
}

// toolCallCreate resolves name (TOOL, or OWNER.TOOL for a granted tool)
// to the call acct may record, under the payer's plan caps.
func (h *Handler) toolCallCreate(ctx context.Context, store ToolStore, acct state.Account, name string, n int) (toolCall, *api.Problem) {
	out := toolCall{payer: acct}
	if handle, _ := api.SplitSandboxToolName(name); handle == "" {
		v, prob := h.callableVersion(ctx, store, acct, name, n)
		if prob != nil {
			return toolCall{}, prob
		}
		out.version = v
	} else {
		owner, grant, v, prob := h.grantedCall(ctx, store, acct, name, n)
		if prob != nil {
			return toolCall{}, prob
		}
		if prob := h.granteeOverdueProblem(ctx, store, acct, grant, name); prob != nil {
			return toolCall{}, prob
		}
		out.version, out.payer, out.GrantID, out.GrantCallsPerDay = v, owner, grant.ID, grant.CallsPerDay
		// The price is agreed now: a later price change leaves this call's.
		out.PriceMillicents = grant.Price(v.PriceMillicents)
	}
	idx := out.payer.Plan.PlanIndex()
	if api.SandboxToolCallsActiveMax[idx] == 0 {
		return toolCall{}, api.ErrAgentLimit(out.payer.Plan, "SandboxToolCallsActiveMax", 0, 1)
	}
	out.AccountID, out.CallerAccountID, out.VersionID = out.payer.ID, acct.ID, out.version.ID
	out.ActiveMax, out.GrantActiveMax = api.SandboxToolCallsActiveMax[idx], api.SandboxToolGrantCallsActiveMax[idx]
	return out, nil
}

// auditToolCall records a call in the owner's audit log and, for a
// granted tool, the caller's.
func (h *Handler) auditToolCall(ctx context.Context, acct state.Account, c toolCall, name string) {
	_, tool := api.SplitSandboxToolName(name)
	h.auditTool(ctx, "sandbox.tool.called", c.payer.ID, tool, c.version.N, "")
	if c.GrantID != "" && h.Audit != nil {
		h.Audit(ctx, "sandbox.tool.called.granted", acct.ID, map[string]any{"tool": name, "version": c.version.N,
			"grant_id": c.GrantID, "owner_account_id": c.payer.ID})
	}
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
	if err == nil && !h.toolCallNamed(r.Context(), acct, c, r.PathValue("name")) {
		err = agentstore.ErrNotFound
	}
	if err != nil {
		api.WriteProblem(w, toolCallProblem(h, acct, r.PathValue("id"), err))
		return
	}
	h.writeToolCall(w, r, store, c, wait, false)
}

// toolCallNamed reports whether name is how acct calls c's tool: TOOL for
// its own, OWNER.TOOL for one granted to it.
func (h *Handler) toolCallNamed(ctx context.Context, acct state.Account, c agentstore.SandboxToolCall, name string) bool {
	handle, tool := api.SplitSandboxToolName(name)
	if tool != c.ToolName {
		return false
	}
	if handle == "" {
		return c.AccountID == acct.ID
	}
	if h.ToolAccounts == nil || c.AccountID == acct.ID {
		return false
	}
	owner, err := h.toolOwner(ctx, handle)
	return err == nil && owner.ID == c.AccountID
}

// writeToolCall answers with c once it is done or wait has passed: 202
// for a call just made that still runs, 200 otherwise.
func (h *Handler) writeToolCall(w http.ResponseWriter, r *http.Request, store ToolStore, c agentstore.SandboxToolCall,
	wait time.Duration, created bool) {
	deadline := time.Now().Add(wait)
	if end, ok := r.Context().Deadline(); ok && end.Add(-toolCallAnswerReserve).Before(deadline) {
		deadline = end.Add(-toolCallAnswerReserve)
	}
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
		StderrTail: c.StderrTail, CreatedAt: c.CreatedAt, StartedAt: c.StartedAt, FinishedAt: c.FinishedAt,
		PriceMillicents: c.PriceMillicents, Charged: toolCallCharged(c)}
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
	var wg sync.WaitGroup
	for i := range toolCallWorkers {
		wg.Go(func() { h.runToolCallWorker(ctx, store, i == 0) })
	}
	wg.Wait()
}

// runToolCallWorker steps leased calls until ctx ends; the one that prunes
// also drops old calls every hour and settles finished grantee calls.
func (h *Handler) runToolCallWorker(ctx context.Context, store ToolStore, prunes bool) {
	ticker := time.NewTicker(toolPollDelay)
	defer ticker.Stop()
	var nextPrune, nextSettle, due time.Time
	for ctx.Err() == nil {
		if prunes && !h.now().Before(nextPrune) {
			pruneCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			if err := store.PruneSandboxToolCalls(pruneCtx); err == nil {
				nextPrune = h.now().Add(time.Hour)
			}
			stop()
		}
		if prunes && !h.now().Before(nextSettle) {
			nextSettle = h.now().Add(toolSettleInterval)
			h.settleToolCalls(ctx, store)
		}
		delay, err := h.processToolCall(ctx, store)
		if err == nil && delay > 0 {
			due = time.Now().Add(delay)
		}
		if err != nil && !errors.Is(err, agentstore.ErrNotFound) && !errors.Is(err, agentstore.ErrSandboxToolCallLeaseLost) &&
			ctx.Err() == nil {
			h.ToolMetrics.workerFailed(toolWorkerCall)
			if h.Log != nil {
				h.Log.WarnContext(ctx, "process sandbox tool call", "err", err)
			}
		}
		// A processed step goes straight on to the next due one. Nothing due
		// waits for a tick, a new call, or the next step of the call this
		// worker last moved; a failure (the database down) waits a tick, so it
		// never spins.
		if err != nil && !waitToolWork(ctx, ticker.C, h.toolCallWakes(), errors.Is(err, agentstore.ErrNotFound), &due) {
			return
		}
	}
}

// waitToolWork waits until a worker should look for work again, and reports
// false once ctx ends. Only an idle worker, which found nothing due, may
// wake before the tick: on wake (nil for none) or once due.
func waitToolWork(ctx context.Context, tick <-chan time.Time, wake <-chan struct{}, idle bool, due *time.Time) bool {
	var next <-chan time.Time
	switch {
	case !idle:
		wake = nil
	case !due.IsZero():
		timer := time.NewTimer(time.Until(*due))
		defer timer.Stop()
		next = timer.C
	}
	select {
	case <-ctx.Done():
		return false
	case <-tick:
	case <-wake:
	case <-next:
		*due = time.Time{}
	}
	return true
}

// toolCallWakes carries one wake-up per call this process just queued; a
// call another process queued is found on the next tick.
func (h *Handler) toolCallWakes() chan struct{} {
	h.toolCallWakeOnce.Do(func() { h.toolCallWake = make(chan struct{}, toolCallWorkers) })
	return h.toolCallWake
}

func (h *Handler) wakeToolCallWorker() {
	select {
	case h.toolCallWakes() <- struct{}{}:
	default: // every worker already has a wake-up waiting
	}
}

// toolSettleInterval paces settling finished grantee calls: until then a
// call holds its most possible use against the tool's spend cap.
const toolSettleInterval = 15 * time.Second

func (h *Handler) settleToolCalls(ctx context.Context, store ToolStore) {
	ss, ok := store.(ToolSpendStore)
	if !ok {
		return
	}
	settleCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	defer stop()
	if err := ss.SettleSandboxToolCalls(settleCtx); err != nil && ctx.Err() == nil {
		h.ToolMetrics.workerFailed(toolWorkerCall)
		if h.Log != nil {
			h.Log.WarnContext(ctx, "settle sandbox tool calls", "err", err)
		}
	}
}

// ProcessToolCall runs one leased step of one call; ErrNotFound when no
// step is due.
func (h *Handler) ProcessToolCall(ctx context.Context, store ToolStore) error {
	_, err := h.processToolCall(ctx, store)
	return err
}

// processToolCall is ProcessToolCall that also returns how long until the
// call's next step.
func (h *Handler) processToolCall(ctx context.Context, store ToolStore) (time.Duration, error) {
	claimCtx, stop := context.WithTimeout(ctx, 3*time.Second)
	c, err := store.ClaimSandboxToolCall(claimCtx)
	stop()
	if err != nil {
		return 0, err
	}
	before := c.State
	stepCtx, cancel := context.WithTimeout(ctx, toolStepTimeout)
	var renewed chan error
	if c.Run.Exited && c.Run.FilesAttempt == "" {
		// Archiving the call's files may outlast one step's lease: keep the
		// lease while it runs, and stop if it is lost.
		cancel()
		stepCtx, cancel = context.WithTimeout(ctx, toolCallFilesTimeout)
		renewed = make(chan error, 1)
		go func() { renewed <- h.keepToolCallLease(stepCtx, cancel, store, c.ID, c.Lease) }()
	}
	delay, err := h.stepToolCall(stepCtx, store, &c)
	cancel()
	if renewed != nil {
		err = errors.Join(err, <-renewed)
	}
	if err != nil {
		return 0, err
	}
	saveCtx, stopSave := context.WithTimeout(ctx, 3*time.Second)
	defer stopSave()
	if err := store.SaveSandboxToolCall(saveCtx, c, delay, true); err != nil {
		return 0, err
	}
	h.ToolMetrics.called(c, before, h.now())
	return delay, nil
}

// keepToolCallLease renews the worker's lease on a call until ctx ends,
// cancelling the step when it cannot.
func (h *Handler) keepToolCallLease(ctx context.Context, cancel context.CancelFunc, store ToolStore, id, token string) error {
	ticker := time.NewTicker(agentstore.SandboxToolCallLease / 3)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			renewCtx, stop := context.WithTimeout(ctx, 3*time.Second)
			err := store.RenewSandboxToolCallLease(renewCtx, id, token)
			stop()
			if err != nil && ctx.Err() == nil {
				cancel()
				return err
			}
		}
	}
}

// stepToolCall advances c by one run step and records its result once the
// run ends.
func (h *Handler) stepToolCall(ctx context.Context, store ToolStore, c *agentstore.SandboxToolCall) (time.Duration, error) {
	spec := toolRunSpec{AccountID: c.AccountID, VersionID: c.VersionID, ToolName: c.ToolName, N: c.N,
		CheckpointID: c.ReadyCheckpointID, Command: c.Command, TimeoutSec: c.TimeoutSec, OutputSchema: c.OutputSchema,
		Input: c.Input, ExpiresAt: c.CreatedAt.Add(toolCallBudget(c.TimeoutSec)).Add(toolCallCollectSlack).Add(time.Minute), Files: true}
	switch {
	case c.Deleted && c.Run.Handle == "":
		// A command already sent finishes; one not yet sent never starts.
		return h.failToolCall(ctx, store, spec, c, api.SandboxToolCallErrDeleted, "the tool was deleted")
	}
	if code, msg := toolCallOverdue(c, h.now()); code != "" {
		c.PlanLimited = h.heldByPlan(ctx, store, c.AccountID, c.Run.SessionID)
		return h.failToolCall(ctx, store, spec, c, code, msg)
	}
	// The account is read after the checks above, so a call whose account
	// is gone still ends on time instead of failing this step forever.
	acct, err := h.JobAccount(ctx, c.AccountID)
	if err != nil {
		return 0, err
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
	c.ExitCode, c.StderrTail, c.PlanLimited = res.ExitCode, res.StderrTail, res.PlanLimited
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

// toolCallFilesTimeout bounds the step that archives a call's files; the
// worker keeps the call's lease meanwhile.
var toolCallFilesTimeout = time.Duration(api.SandboxToolCallFilesSec) * time.Second

// toolCallCollectSlack is how long after its budget a call whose command
// already exited may still take to read its output, archive its files and
// be judged. The call's session lives that long past the budget too.
var toolCallCollectSlack = toolCallFilesTimeout + 2*time.Minute

// toolCallPollSlack is how long past its budget a command not yet seen to
// exit may still be found exited: the session's own timeout ends it at the
// budget, and a busy worker polls it a little later. It stays inside the
// session's minute past the budget.
const toolCallPollSlack = 30 * time.Second

// toolCallWorkers is how many call steps run at once, so one slow step
// does not hold up the polls of the others.
const toolCallWorkers = 4

// toolCallOverdue says whether c ran out of time. A command not sent within
// the start allowance never starts, so one that is sent has its whole
// timeout_sec inside the budget; one that exited is judged on its output
// even when collecting its files runs past the budget.
func toolCallOverdue(c *agentstore.SandboxToolCall, now time.Time) (string, string) {
	elapsed, budget := now.Sub(c.CreatedAt), toolCallBudget(c.TimeoutSec)
	start := time.Duration(api.SandboxToolCallStartSec) * time.Second
	switch {
	case c.Run.Handle == "" && !c.Run.Dispatching && elapsed > start:
		return api.SandboxToolCallErrTimeout, fmt.Sprintf("the call's session did not start within %s", start)
	case !c.Run.Exited && !c.Run.Ended && elapsed > budget+toolCallPollSlack:
		return api.SandboxToolCallErrTimeout, fmt.Sprintf("the call did not finish within %s", budget)
	case elapsed > budget+toolCallCollectSlack:
		return api.SandboxToolCallErrTimeout, fmt.Sprintf("the call's files were not collected within %s", budget+toolCallCollectSlack)
	}
	return "", ""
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
