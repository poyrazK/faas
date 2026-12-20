// adr: 20261215203446
package toolregistry

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/agentmcp/mcpdb"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executioncontract"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/toolgrant"
	"github.com/onebox-faas/faas/pkg/toolinvocation"
	"github.com/onebox-faas/faas/pkg/toolpublication"
)

// Everything shown to the owner and everything sent to the provider comes
// from the same account-sealed document. Never accept replacement arguments
// on the decision route.
type proposal struct {
	Thread                                          agentmcp.Thread
	ID, Connection, Binding, CallDigest, ToolDigest string
	App, Issuer, Resource, Name                     string
	EventCall                                       string
	Scopes                                          []string
	Arguments                                       json.RawMessage
	ExpiresAt                                       time.Time
}
type actionReceipt struct {
	ID           string          `json:"action_id"`
	Status       string          `json:"status"`
	Review       string          `json:"review_path,omitempty"`
	Digest       string          `json:"request_sha256"`
	ExpiresAt    time.Time       `json:"expires_at"`
	Result       json.RawMessage `json:"result,omitempty"`
	ResultDigest string          `json:"result_sha256,omitempty"`
	Omitted      bool            `json:"result_omitted,omitempty"`
	Redacted     bool            `json:"redacted,omitempty"`
}

func actionNamespace(account, id, kind string) string {
	return "agent-mcp-v1:" + account + ":" + id + ":" + kind
}

func (h *HostedMCP) seal(account, id, kind string, raw []byte) ([]byte, error) {
	recipients, err := h.e.opts.ConnectionRecipients()
	if err != nil {
		return nil, err
	}
	return secretbox.SealBytesTo(recipients, actionNamespace(account, id, kind), raw, api.MCPProbeMaxRequestBytes-1024)
}

func (h *HostedMCP) open(ctx context.Context, row mcpdb.AgentMcpAction, kind string, data []byte, dst any) error {
	ns, raw, err := secretbox.OpenBytesMulti(h.e.opts.ConnectionIdentities(ctx), data)
	defer clear(raw)
	if err != nil || ns != actionNamespace(row.AccountID.String(), row.ID.String(), kind) || kind == "request" && toolpublication.Digest(raw) != row.RequestSha256 || json.Unmarshal(raw, dst) != nil {
		return state.ErrNotFound
	}
	return nil
}

func (h *HostedMCP) decode(ctx context.Context, row mcpdb.AgentMcpAction) (proposal, error) {
	var p proposal
	if h.open(ctx, row, "request", row.SealedRequest, &p) != nil || p.ID != row.ID.String() || p.Thread.Account != row.AccountID.String() || p.Connection != row.ConnectionID.String() || !toolgrant.ValidID(p.Thread.Endpoint) || !p.ExpiresAt.Equal(row.ExpiresAt) {
		return proposal{}, state.ErrNotFound
	}
	return p, nil
}

func (h *HostedMCP) propose(ctx context.Context, t agentmcp.Thread, r agentmcp.Request, ref mcpdb.BindingParams, c api.ToolOAuthConnectionRecord) (any, error) {
	if r.ID == "" || len(r.Arguments) == 0 || r.Arguments[0] != '{' {
		return nil, state.ErrInvalidArgument
	}
	// Bind the call ID to what the action does. Delivery preferences such as
	// Notify can differ on a safe retry after a callback renewal.
	arguments, err := toolinvocation.CanonicalArguments(r.Arguments)
	if err != nil {
		return nil, state.ErrInvalidArgument
	}
	raw, err := json.Marshal(struct {
		Connection, Name string
		Arguments        json.RawMessage
	}{r.Connection, r.Name, arguments})
	if err != nil {
		return nil, state.ErrInvalidArgument
	}
	fingerprint := toolpublication.Digest(raw)
	scope, _ := json.Marshal([]string{t.Account, t.Endpoint, t.ThreadID, r.ID})
	key := mcpdb.ReplayParams{AccountID: ref.AccountID, RequestKey: toolpublication.Digest(scope)}
	row, err := h.q.Replay(ctx, h.pool, key)
	if err == nil {
		return h.proposalReceipt(ctx, row, t, fingerprint, r.Notify)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	tool, _, err := h.inspect(ctx, t, ref, c, r.Name, nil)
	if err != nil {
		return nil, err
	}
	if executioncontract.CheckRequest(api.CreateExecutionRequest{Input: r.Arguments, InputSchema: tool.InputSchema}) != nil {
		return nil, state.ErrInvalidArgument
	}
	now := time.Now().UTC()
	expires := now.Add(api.AgentMCPActionApprovalWindow)
	if t.ExpiresAt.Before(expires) {
		expires = t.ExpiresAt
	}
	// Inspection can outlast a nearly expired callback token. Refuse rather
	// than store a proposal no owner could decide in time.
	if expires.Sub(now) < api.AgentMCPActionMinApprovalWindow {
		return nil, state.ErrNotFound
	}
	p := proposal{Thread: t, ID: uuid.NewString(), Connection: c.ID, Binding: c.BindingSHA256, CallDigest: fingerprint, ToolDigest: tool.Digest,
		App: c.Intent.App, Issuer: c.Intent.Issuer, Resource: c.Intent.Resource, Name: r.Name, Scopes: c.Intent.Scopes, Arguments: r.Arguments, ExpiresAt: expires.UTC().Truncate(time.Microsecond)}
	if r.Notify {
		p.EventCall = r.ID
	}
	row, err = h.saveProposal(ctx, key, p)
	if err != nil {
		return nil, err
	}
	return h.proposalReceipt(ctx, row, t, fingerprint, r.Notify)
}

func (h *HostedMCP) saveProposal(ctx context.Context, key mcpdb.ReplayParams, p proposal) (mcpdb.AgentMcpAction, error) {
	var row mcpdb.AgentMcpAction
	raw, err := json.Marshal(p)
	if err != nil {
		return row, err
	}
	sealed, err := h.seal(p.Thread.Account, p.ID, "request", raw)
	if err != nil {
		return row, err
	}
	tx, err := h.pool.Begin(ctx)
	if err != nil {
		return row, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err = h.q.LockCapacity(ctx, tx, p.Thread.Account); err != nil {
		return row, err
	}
	row, err = h.q.Replay(ctx, tx, key)
	if !errors.Is(err, pgx.ErrNoRows) {
		return row, err
	}
	if err = h.q.Cleanup(ctx, tx, mcpdb.CleanupParams{AccountID: key.AccountID, RetentionSeconds: api.AgentMCPActionRetentionSeconds}); err != nil {
		return row, err
	}
	usage, err := h.q.Usage(ctx, tx, key.AccountID)
	if err != nil {
		return row, err
	}
	const docs = "https://gregale.dev/docs/agent-mcp-actions#review-and-verify"
	if usage.Pending >= api.AgentInputsPendingPerAccount {
		return row, api.NewProblem(429, "agent_mcp_pending_limit", "Too many pending MCP actions", "Wait for an owner decision or expiry before requesting more actions.").WithLimit(api.AgentInputsPendingPerAccount, int64(usage.Pending)).WithDocs(docs)
	}
	if usage.Daily >= api.AgentInputsPerAccountPerDay {
		return row, api.NewProblem(429, "agent_mcp_daily_limit", "Daily MCP action limit reached", "MCP requests are limited over a rolling 24 hours per account.").WithLimit(api.AgentInputsPerAccountPerDay, int64(usage.Daily)).WithDocs(docs)
	}
	row, err = h.q.Propose(ctx, tx, mcpdb.ProposeParams{AccountID: key.AccountID, ID: uuid.MustParse(p.ID), ConnectionID: uuid.MustParse(p.Connection), RequestKey: key.RequestKey, RequestSha256: toolpublication.Digest(raw), SealedRequest: sealed, ExpiresAt: p.ExpiresAt})
	if err != nil {
		return row, err
	}
	if err = tx.Commit(ctx); err == nil {
		h.audit(ctx, row, "requested")
	}
	return row, err
}

func (h *HostedMCP) proposalForThread(ctx context.Context, row mcpdb.AgentMcpAction, t agentmcp.Thread, hash string) (proposal, error) {
	p, err := h.decode(ctx, row)
	if err != nil || p.Thread.Endpoint != t.Endpoint || p.Thread.ThreadID != t.ThreadID || p.Thread.Account != t.Account {
		return proposal{}, state.ErrNotFound
	}
	if hash != "" && p.CallDigest != hash {
		return proposal{}, state.ErrConflict
	}
	// A renewed callback can read a receipt only while the original thread
	// remains live. It cannot extend the proposal's approval window.
	p.Thread.ExpiresAt = t.ExpiresAt
	if !h.live(ctx, p.Thread) {
		return proposal{}, state.ErrNotFound
	}
	return p, nil
}

func (h *HostedMCP) replay(ctx context.Context, row mcpdb.AgentMcpAction, t agentmcp.Thread) (actionReceipt, error) {
	p, err := h.proposalForThread(ctx, row, t, "")
	if err != nil {
		return actionReceipt{}, err
	}
	out := actionReceipt{ID: p.ID, Status: actionStatus(row), Digest: row.RequestSha256, ExpiresAt: p.ExpiresAt}
	if out.Status == "pending" {
		out.Review = agentmcp.ReviewPath + "/" + p.ID
	}
	if len(row.SealedResult) > 0 {
		var result api.ToolInvocationOutcome
		if err = h.open(ctx, row, "result", row.SealedResult, &result); err != nil {
			return actionReceipt{}, err
		}
		out.Result = result.Result
		out.ResultDigest = result.ResultSHA256
		out.Redacted = result.Redacted
		out.Omitted = result.ResultOmitted
	}
	return out, nil
}

const hostedMCPDispatchSeconds = int32(api.AgentMCPActionDispatchTimeout / time.Second)

func actionStatus(row mcpdb.AgentMcpAction) string {
	if row.Status == "pending" && !time.Now().Before(row.ExpiresAt) {
		return "expired"
	}
	return row.Status
}

// Only a committed expiry can be presented as an unknown outcome. If a
// concurrent finish wins, read its result in a fresh database statement.
func (h *HostedMCP) readAction(ctx context.Context, account, id uuid.UUID) (mcpdb.AgentMcpAction, error) {
	row, err := h.q.ExpireActionDispatch(ctx, h.pool, mcpdb.ExpireActionDispatchParams{
		AccountID: account, ID: id, DispatchSeconds: hostedMCPDispatchSeconds,
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		return row, err
	}
	return h.q.Action(ctx, h.pool, mcpdb.ActionParams{AccountID: account, ID: id})
}

func (h *HostedMCP) receipt(ctx context.Context, t agentmcp.Thread, id string) (any, error) {
	if !toolgrant.ValidID(id) {
		return nil, state.ErrNotFound
	}
	row, err := h.readAction(ctx, uuid.MustParse(t.Account), uuid.MustParse(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, state.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return h.replay(ctx, row, t)
}

func (h *HostedMCP) audit(ctx context.Context, row mcpdb.AgentMcpAction, event string) {
	if h.e.opts.Audit != nil {
		h.e.opts.Audit(ctx, "agent_mcp."+event, row.AccountID.String(), map[string]any{"action_id": row.ID.String(), "connection_id": row.ConnectionID.String(), "request_sha256": row.RequestSha256})
	}
}

// Anchor PostgreSQL's remaining budget to the local monotonic clock before
// asking for it. A slow lookup may shorten dispatch but cannot extend it.
func (h *HostedMCP) dispatchContext(ctx context.Context, account, id uuid.UUID, limitToProposal bool) (context.Context, context.CancelFunc, error) {
	start := time.Now()
	remaining, err := h.q.DispatchRemainingNanos(ctx, h.pool, mcpdb.DispatchRemainingNanosParams{
		AccountID: account, ID: id, DispatchSeconds: hostedMCPDispatchSeconds, LimitToProposal: limitToProposal,
	})
	if err != nil {
		return nil, nil, err
	}
	if remaining <= 0 || time.Since(start) >= time.Duration(remaining) {
		return nil, nil, state.ErrConflict
	}
	work, cancel := context.WithDeadline(ctx, start.Add(time.Duration(remaining)))
	return work, cancel, nil
}

// The conditional UPDATE commits before any provider interaction. A crash
// may leave an unknown result. No replica can claim the same action twice.
func (h *HostedMCP) decide(ctx context.Context, account, id, digest, decision string) error {
	if !toolgrant.ValidID(account) || !toolgrant.ValidID(id) {
		return state.ErrNotFound
	}
	status := "denied"
	switch decision {
	case "approve":
		status = "dispatching"
	case "deny":
	default:
		return state.ErrInvalidArgument
	}
	row, err := h.q.Decide(ctx, h.pool, mcpdb.DecideParams{AccountID: uuid.MustParse(account), ID: uuid.MustParse(id), RequestSha256: digest, Decision: status})
	if err != nil {
		return err
	}
	if decision == "deny" {
		h.audit(ctx, row, decision)
		return nil
	}
	// The claim is committed: the owner closing the page must not cancel a
	// call that may already have reached the provider and leave it unknown.
	// The dispatch window still bounds the work.
	ctx = context.WithoutCancel(ctx)
	deadline, cancelDeadline, err := h.dispatchContext(ctx, row.AccountID, row.ID, false)
	if err != nil {
		// Nothing reached the provider. Settle as failed so the agent may
		// retry, rather than leaving the claim to expire as unknown.
		persist, done := context.WithTimeout(context.WithoutCancel(ctx), api.ToolOAuthPersistTimeout)
		defer done()
		return errors.Join(err, h.settle(persist, row, api.ToolInvocationOutcome{Status: "failed"}, false))
	}
	defer cancelDeadline()
	h.audit(deadline, row, decision)
	work, cancel := context.WithTimeout(deadline, 2*api.ToolOAuthRefreshTimeout)
	defer cancel()
	result := h.dispatch(work, row)
	persist, done := context.WithTimeout(context.WithoutCancel(ctx), api.ToolOAuthPersistTimeout)
	defer done()
	return h.finish(persist, row, result)
}

func (h *HostedMCP) dispatch(ctx context.Context, row mcpdb.AgentMcpAction) api.ToolInvocationOutcome {
	failed := api.ToolInvocationOutcome{Status: "failed"}
	if ctx.Err() != nil {
		return failed
	}
	p, err := h.decode(ctx, row)
	if err != nil || !h.live(ctx, p.Thread) {
		return failed
	}
	ref := mcpdb.BindingParams{AccountID: row.AccountID, EndpointID: uuid.MustParse(p.Thread.Endpoint), ConnectionID: row.ConnectionID}
	b, err := h.q.Binding(ctx, h.pool, ref)
	if err != nil || b.BindingSha256 != p.Binding || !slices.Contains(b.Tools, p.Name) {
		return failed
	}
	c, err := h.connection(ctx, ref, p.Binding)
	if err != nil {
		return failed
	}
	_, result, err := h.inspect(ctx, p.Thread, ref, c, p.Name, &p)
	if err != nil {
		return failed
	}
	return result
}

func (h *HostedMCP) finish(ctx context.Context, row mcpdb.AgentMcpAction, out api.ToolInvocationOutcome) error {
	return h.settle(ctx, row, out, true)
}

// settle records the outcome of this replica's dispatch claim. A call that
// was sent must finish inside the dispatch window; one that was never sent
// may settle as failed later, unless the row already became unknown.
func (h *HostedMCP) settle(ctx context.Context, row mcpdb.AgentMcpAction, out api.ToolInvocationOutcome, sent bool) error {
	// Save the digest even when the escaped result will not fit a RAP message.
	escaped, _ := json.Marshal(string(out.Result))
	if len(escaped) > api.AgentInputDefinitionMaxBytes {
		out.Result = nil
		out.ResultOmitted = true
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return err
	}
	sealed, err := h.seal(row.AccountID.String(), row.ID.String(), "result", raw)
	if err != nil {
		return err
	}
	var n int64
	if sent {
		n, err = h.q.Finish(ctx, h.pool, mcpdb.FinishParams{
			AccountID: row.AccountID, ID: row.ID, Status: out.Status, SealedResult: sealed, DispatchSeconds: hostedMCPDispatchSeconds,
		})
	} else {
		n, err = h.q.AbandonDispatch(ctx, h.pool, mcpdb.AbandonDispatchParams{AccountID: row.AccountID, ID: row.ID, SealedResult: sealed})
	}
	if err != nil {
		return err
	}
	if n != 1 {
		if !sent {
			return nil // Already settled (unknown or finished elsewhere).
		}
		return state.ErrConflict
	}
	h.audit(ctx, row, out.Status)
	return nil
}
