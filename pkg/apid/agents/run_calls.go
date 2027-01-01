package agents

// Tool calls of agent runs (ADR-20261027090016 amendment 4). A run in its
// microVM reaches a catalog tool through the capability gateway (outboundd),
// which verifies the run, applies its version's policy and counts the call.
// A tool whose sessions apid owns is then admitted here: the gateway posts
// the call, apid admits the session as the RAP toolset does and links it to
// the run and the call, and answers at once. The session's end is the
// call's result, which the gateway reads; nothing is published into a
// thread.
//
// The route is host-to-host. The caller proves itself by the run's lease:
// the run must be running under the lease token the request carries, which
// only the host daemons of that run hold. Any other caller is refused like
// an unknown route. apid checks the policy again, so a tool the version
// does not name is denied here too.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// RunCallStore checks the run behind a gateway tool call; *agentstore.Store
// implements it.
type RunCallStore interface {
	RunCapabilityPolicy(ctx context.Context, run agentstore.RunCaller) (*api.AgentCapabilityPolicy, bool, error)
	// RunSandboxSessionTool is the tool that opened a run's session;
	// ErrNotFound for a session the run did not open.
	RunSandboxSessionTool(ctx context.Context, accountID, runID, sandboxID string) (string, error)
	// RunTainted reports whether the run has read content an outsider may
	// have written (amendment 5).
	RunTainted(ctx context.Context, accountID, runID string) (bool, error)
	// RunToolCallApproved reports whether the seller approved approvalID
	// for the run's call of tool with arguments hashing to one of sums.
	RunToolCallApproved(ctx context.Context, accountID, runID, approvalID, tool string, sums []string) (bool, error)
}

// RunBrowseAdmitter admits a gregale_browse task for an agent run's call;
// the sandboxes handler's AdmitRunBrowse is one.
type RunBrowseAdmitter func(ctx context.Context, acct state.Account, url string, maxChars int,
	call agentstore.RunToolCall) (agentstore.Sandbox, bool, *api.Problem)

// runCallTools are the catalog tools the route admits for a run. Each is of
// class call: a run cannot hold a gateway call open for a wait or a spawn.
var runCallTools = []string{agenttools.NameBrowse, agenttools.NameBrowser, agenttools.NameSandbox, agenttools.NameDesktop}

// RunCall handles POST /v1/agent-tools/run-calls.
func (h *Handler) RunCall(w http.ResponseWriter, r *http.Request) {
	if h.RunCalls == nil || h.RunAccount == nil {
		api.WriteProblem(w, api.ErrCapacity("agent run tools are unavailable on this control-plane host"))
		return
	}
	var req api.AgentRunToolCallRequest
	if httpkit.DecodeJSONSized(r, &req, toolInvocationMaxBytes) != nil {
		api.WriteProblem(w, api.ErrValidation("the body must be a JSON agent run tool call"))
		return
	}
	run := agentstore.RunCaller{AccountID: req.Run.AccountID, RunID: req.Run.RunID, LeaseToken: req.Run.LeaseToken,
		TenantID: req.Run.TenantID, AgentID: req.Run.AgentID, AgentVersion: req.Run.AgentVersion}
	policy, ok, err := h.RunCalls.RunCapabilityPolicy(r.Context(), run)
	if err != nil {
		api.WriteProblem(w, h.problem(state.Account{ID: run.AccountID}, "agent_run.tool_call", err))
		return
	}
	acct, enabled := state.Account{}, false
	if ok {
		acct, enabled = h.RunAccount(r.Context(), run.AccountID)
	}
	if !ok || !enabled {
		http.NotFound(w, r)
		return
	}
	call, problem := h.admitRunCall(r.Context(), acct, policy, run, req)
	if problem != nil {
		writeCallbackProblem(w, r, problem)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, call)
}

// admitRunCall checks a verified run's call against the catalog and the
// run's policy, and admits it.
func (h *Handler) admitRunCall(ctx context.Context, acct state.Account, policy *api.AgentCapabilityPolicy, run agentstore.RunCaller,
	req api.AgentRunToolCallRequest) (api.AgentRunToolCall, *api.Problem) {
	tool, ok := runCallTool(req.Tool)
	switch {
	case !ok:
		return api.AgentRunToolCall{}, api.ErrValidation(fmt.Sprintf("tool %q is not one an agent run can call here", req.Tool))
	case !policy.Lists(tool.Name):
		return api.AgentRunToolCall{}, api.NewProblem(http.StatusForbidden, api.CodeAgentToolDenied, "Tool denied",
			fmt.Sprintf("the run's agent version does not allow %s", tool.Name))
	case req.CallID == "" || len(req.CallID) > api.AgentRunToolCallIDMaxBytes:
		return api.AgentRunToolCall{}, api.ErrValidation(fmt.Sprintf("call_id must be 1-%d bytes (AgentRunToolCallIDMaxBytes)",
			api.AgentRunToolCallIDMaxBytes))
	}
	if problem := h.requireRunCallApproval(ctx, acct, policy, run, tool.Name, req); problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	call := agentstore.RunToolCall{Run: run, CallID: req.CallID, Tool: tool.Name}
	// Each tool of runCallTools has its case here.
	switch tool.Name {
	case agenttools.NameBrowser:
		return h.admitRunBrowser(ctx, acct, req.Arguments, call)
	case agenttools.NameSandbox:
		return h.admitRunSandbox(ctx, acct, req.Arguments, call)
	case agenttools.NameDesktop:
		return h.admitRunDesktop(ctx, acct, req.Arguments, call)
	}
	return h.admitRunBrowse(ctx, acct, req.Arguments, call)
}

// requireRunCallApproval refuses a call to a tool the version sets to
// approve, or an acting call of a tainted run (amendment 5), unless the
// seller approved this call: the gateway holds such a call for the decision,
// and apid checks the decision again, so a caller holding the run's lease
// cannot skip it. Under taint_mode deny no approval lets it through.
// Closing a session the run opened needs no approval: it can only end what
// the run started.
func (h *Handler) requireRunCallApproval(ctx context.Context, acct state.Account, policy *api.AgentCapabilityPolicy,
	run agentstore.RunCaller, tool string, req api.AgentRunToolCallRequest) *api.Problem {
	if runCallCloses(req.Arguments) {
		return nil
	}
	tainted, err := h.RunCalls.RunTainted(ctx, run.AccountID, run.RunID)
	if err != nil {
		return h.problem(acct, "agent_run.tool_call_taint", err)
	}
	decision := agenttools.DecideCall(policy, tool, req.Arguments, tainted)
	byTaint := decision.Reason == api.AgentRunApprovalReasonTaint
	switch {
	case decision.Mode == api.AgentCapabilityAllow:
		return nil
	case decision.Mode == api.AgentCapabilityDeny && !byTaint:
		return api.NewProblem(http.StatusForbidden, api.CodeAgentToolDenied, "Tool denied",
			fmt.Sprintf("a rule of the run's agent version refuses this %s call: %s", tool, decision.Detail))
	case decision.Mode == api.AgentCapabilityDeny:
		return api.NewProblem(http.StatusForbidden, api.CodeAgentToolDenied, "Tool denied",
			fmt.Sprintf("the run has read outside content, and its agent version's taint_mode refuses this %s call", tool))
	}
	ok, err := h.RunCalls.RunToolCallApproved(ctx, run.AccountID, run.RunID, req.ApprovalID, tool, runCallArgumentSums(req.Arguments))
	if err != nil {
		return h.problem(acct, "agent_run.tool_call_approval", err)
	}
	if !ok && byTaint {
		return api.NewProblem(http.StatusForbidden, api.CodeAgentToolDenied, "Approval required",
			fmt.Sprintf("the run has read outside content, so this %s call needs the seller's approval; make the call again to ask for it", tool))
	}
	if !ok {
		return api.NewProblem(http.StatusForbidden, api.CodeAgentToolDenied, "Approval required",
			fmt.Sprintf("the run's agent version needs the seller's approval for this %s call, and it has none", tool))
	}
	return nil
}

// runCallCloses says the arguments are a session tool's close.
func runCallCloses(raw json.RawMessage) bool {
	var a struct {
		Action string `json:"action"`
	}
	return json.Unmarshal(raw, &a) == nil && a.Action == "close"
}

// runCallArgumentSums are the hex SHA-256 sums an approval of these
// arguments may carry: the gateway hashes the arguments the agent sent, and
// sends "{}" in place of none.
func runCallArgumentSums(raw json.RawMessage) []string {
	sum := sha256.Sum256(raw)
	sums := []string{hex.EncodeToString(sum[:])}
	if string(raw) == "{}" {
		empty := sha256.Sum256(nil)
		sums = append(sums, hex.EncodeToString(empty[:]))
	}
	return sums
}

// runToolOff refuses a tool that is switched off on this control plane. It
// is not a 503: the gateway retries those and then tells the agent to try
// again later, and this state does not pass on its own.
func runToolOff(detail string) *api.Problem {
	return api.NewProblem(http.StatusNotImplemented, api.CodeNotImplemented, "Tool not enabled", detail)
}

// runCallTool is the catalog's declaration of a tool the route admits.
func runCallTool(name string) (agenttools.Tool, bool) {
	for _, tool := range agenttools.Catalog(agenttools.Options{}) {
		if tool.Name == name && tool.Class == agenttools.ClassCall {
			for _, admitted := range runCallTools {
				if admitted == name {
					return tool, true
				}
			}
		}
	}
	return agenttools.Tool{}, false
}

// admitRunBrowse admits a run's gregale_browse call, with the arguments the
// RAP toolset takes.
func (h *Handler) admitRunBrowse(ctx context.Context, acct state.Account, raw json.RawMessage,
	call agentstore.RunToolCall) (api.AgentRunToolCall, *api.Problem) {
	if h.RunBrowse == nil {
		return api.AgentRunToolCall{}, runToolOff("browser sandboxes are not on for this control plane yet")
	}
	var args browseArguments
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&args) != nil || args.URL == "" {
		return api.AgentRunToolCall{}, api.ErrValidation(toolBrowse + ": arguments must be an object with a url, and optionally max_chars")
	}
	sb, existing, problem := h.RunBrowse(ctx, acct, args.URL, args.MaxChars, call)
	if problem != nil {
		return api.AgentRunToolCall{}, problem
	}
	if !existing && h.Audit != nil {
		h.Audit(ctx, "agent_browse.started", acct.ID, map[string]any{"sandbox_id": sb.ID, "tool": toolBrowse, "run_id": call.Run.RunID})
	}
	return api.AgentRunToolCall{SandboxID: sb.ID, Existing: existing}, nil
}
