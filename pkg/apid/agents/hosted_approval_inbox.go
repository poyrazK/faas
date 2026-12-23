// adr: 20261217133700
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const (
	listHostedApprovals = "gregale_list_approvals"
	getHostedApproval   = "gregale_get_approval"
	watchHostedApproval = "gregale_watch_approval"
	hostedApprovalPage  = 6
)

func hostedApprovalTools() []rapTool {
	id := map[string]any{"type": "string", "format": "uuid"}
	return []rapTool{
		objectTool(listHostedApprovals, "List job run and workflow resume approvals requested by this inbox thread. Page with next_offset.",
			map[string]any{"offset": map[string]any{"type": "integer", "minimum": 0, "maximum": api.AppResourceInventoryMaxOffset}}),
		objectTool(getHostedApproval, "Read one approval from this thread. Status can be pending, approved, denied, expired, or consumed.",
			map[string]any{"approval_id": id}, "approval_id"),
		objectTool(watchHostedApproval, "Subscribe this thread to the first available decision on one approval. Requires an event-enabled callback.",
			map[string]any{"approval_id": id}, "approval_id"),
	}
}

func hostedApprovalScope(g CallbackToken, app, org, key string) state.HostedApprovalScope {
	return state.HostedApprovalScope{AccountID: g.AccountID, OrgID: org, KeyID: key, AppID: app,
		EndpointID: g.EndpointID, ThreadID: g.ThreadID, IssuedAt: g.IssuedAt, ExpiresAt: g.ExpiresAt}
}

func (h *Handler) recordHostedApproval(g CallbackToken, app state.App, kind string, want *state.AgentApproval) {
	if h.ApprovalInbox != nil {
		want.HostedOrigin = &state.HostedApprovalOrigin{Kind: kind, Scope: hostedApprovalScope(g, app.ID, want.OrgID, want.KeyID)}
	}
}

func (h *Handler) hostedApprovalTool(ctx context.Context, g CallbackToken, inv rapInvocation, caller *CallbackCaller) *api.Problem {
	if caller == nil {
		return api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Agent key required", "Approvals require the originating live agent key.")
	}
	unavailable := func() *api.Problem {
		return h.answerTool(ctx, g, inv, "Approval unavailable for this inbox thread, credential or request.")
	}
	s := h.ApprovalInbox
	if s == nil || h.Access == nil || caller.Observe == nil || g.IssuerOrgID != "" || !validMCPCallIDs(inv) {
		return unavailable()
	}
	var args struct {
		ID     string `json:"approval_id"`
		Offset int    `json:"offset"`
	}
	for _, tool := range hostedApprovalTools() {
		if tool.Name != inv.Operation {
			continue
		}
		if fields, ok := changeFields(inv.Arguments, tool.InputSchema); !ok || json.Unmarshal(inv.Arguments, &args) != nil ||
			fields["approval_id"] && !eventUUID(args.ID) || args.Offset < 0 || args.Offset > api.AppResourceInventoryMaxOffset {
			return unavailable()
		}
		break
	}
	work, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	ep, problem := caller.endpoint(work, h.Inbox, g.EndpointID)
	if problem != nil || !ep.Enabled {
		return errCallbackGone
	}
	app, err := h.Access.AppByID(work, ep.AppID)
	if err != nil {
		return unavailable()
	}
	org, err := caller.personalProduction(work, app, g)
	if err != nil {
		return unavailable()
	}
	route := "GET /v1/agent-approvals/{id}"
	if inv.Operation == listHostedApprovals {
		route = "GET /v1/agent-approvals"
	}
	if !caller.Observe(work, app, route) {
		return unavailable()
	}
	scope := hostedApprovalScope(g, app.ID, org, caller.Production.KeyID)
	if inv.Operation == listHostedApprovals {
		rows, err := s.ListHostedApprovalInbox(work, scope, hostedApprovalPage+1, args.Offset)
		if err != nil {
			return h.reportEvidence(ctx, g, inv, nil, err)
		}
		items := make([]map[string]any, 0, min(len(rows), hostedApprovalPage))
		for _, row := range rows[:min(len(rows), hostedApprovalPage)] {
			items = append(items, hostedApprovalEvidence(row, row.EffectiveStatus(h.now())))
		}
		return h.reportEvidence(ctx, g, inv, pagedObservationItems(items, args.Offset, len(rows) > hostedApprovalPage), nil)
	}
	row, err := s.GetHostedApprovalInbox(work, scope, args.ID)
	if errors.Is(err, state.ErrNotFound) {
		return unavailable()
	}
	if err != nil {
		return h.reportEvidence(ctx, g, inv, nil, err)
	}
	if inv.Operation == watchHostedApproval {
		if !g.Allows(api.AgentCallbackKindEvent) {
			return h.answerTool(ctx, g, inv, "Approval watches require an event-enabled callback.")
		}
		return h.watchApproval(work, g, inv, scope, row)
	}
	return h.reportEvidence(ctx, g, inv, hostedApprovalEvidence(row, row.EffectiveStatus(h.now())), nil)
}

func hostedApprovalEvidence(r state.HostedApprovalReceipt, status string) map[string]any {
	out := map[string]any{"approval_id": r.ID, "kind": r.Kind, "status": status,
		"created_at": r.CreatedAt.UTC().Format(time.RFC3339), "expires_at": r.ExpiresAt.UTC().Format(time.RFC3339)}
	if !r.DecidedAt.IsZero() {
		out["decided_at"] = r.DecidedAt.UTC().Format(time.RFC3339)
	}
	return out
}

func (h *Handler) watchApproval(ctx context.Context, g CallbackToken, inv rapInvocation, scope state.HostedApprovalScope, row state.HostedApprovalReceipt) *api.Problem {
	body, _ := json.Marshal(map[string]string{"status": "watching", "approval_id": row.ID, "watch_call_id": inv.ID})
	post, problem := subscriptionResultPost(g, inv, string(body))
	if problem != nil {
		return problem
	}
	var priorCall string
	register := func(ctx context.Context, tx pgx.Tx) error {
		call, err := h.ApprovalInbox.RegisterHostedApprovalWatch(ctx, tx, scope, row.ID, inv.ID, h.now())
		if err != nil {
			return err
		}
		if call != inv.ID {
			priorCall = call
			return state.ErrConflict
		}
		return nil
	}
	_, problem = h.publishCallback(ctx, g, post, register)
	if priorCall != "" {
		return h.reportEvidence(ctx, g, inv, map[string]string{"status": "already_watching", "approval_id": row.ID, "watch_call_id": priorCall}, nil)
	}
	return problem
}

// DeliverHostedApprovalWatches appends one decision per watch. The store
// freezes the snapshot on its first claim so retries use the same payload.
func (h *Handler) DeliverHostedApprovalWatches(ctx context.Context) error {
	if h.ApprovalInbox == nil || h.HostedApprovalActive == nil || !h.callbacksConfigured() {
		return nil
	}
	rows, err := h.ApprovalInbox.ClaimHostedApprovalWatches(ctx, h.now(), 8)
	if err != nil {
		return err
	}
	var failures []error
	for _, row := range rows {
		if err := h.deliverHostedApprovalWatch(ctx, row); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (h *Handler) deliverHostedApprovalWatch(ctx context.Context, n state.HostedApprovalNotice) error {
	sc := n.Scope
	g := CallbackToken{AccountID: sc.AccountID, EndpointID: sc.EndpointID, ThreadID: sc.ThreadID,
		IssuedAt: sc.IssuedAt, ExpiresAt: sc.ExpiresAt, Kinds: []string{api.AgentCallbackKindEvent}}
	if !h.now().Before(g.ExpiresAt) {
		return h.ApprovalInbox.FinishHostedApprovalWatch(ctx, nil, n, h.now())
	}
	exists, err := h.threadExists(ctx, g)
	if err != nil {
		return err
	}
	if !exists {
		return h.ApprovalInbox.FinishHostedApprovalWatch(ctx, nil, n, h.now())
	}
	// A live thread can be temporarily unavailable during a pause. Keep its
	// frozen decision pending so it can be delivered after the next lease.
	enabled, err := h.checkAgentsEnabled(ctx, sc.AccountID)
	if err != nil || !enabled {
		return err
	}
	active, err := h.HostedApprovalActive(ctx, sc)
	if err != nil || !active {
		return err
	}
	if problem := h.admit(ctx, g); problem != nil {
		if problem == errCallbackGone {
			return nil
		}
		return errors.New(problem.Title)
	}

	body, _ := json.Marshal(hostedApprovalEvidence(n.Receipt, n.Receipt.Status))
	publication, cancel := context.WithDeadline(ctx, sc.ExpiresAt)
	defer cancel()
	publication = state.WithHostedApprovalInboxEvent(publication, sc, func(ctx context.Context, tx pgx.Tx) error {
		return h.ApprovalInbox.FinishHostedApprovalWatch(ctx, tx, n, h.now())
	})
	if problem := h.publishSubscriptionEvent(publication, g, "approval-"+n.Receipt.ID, n.CallID, "decision", body); problem != nil {
		return errors.New(problem.Title)
	}
	return nil
}
