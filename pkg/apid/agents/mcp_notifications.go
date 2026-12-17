// adr: 20261216063414
package agents

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h *Handler) publishMCPSubscription(ctx context.Context, g CallbackToken, inv rapInvocation, sub agentmcp.Subscription) *api.Problem {
	body, err := json.Marshal(sub.Receipt)
	if err != nil || !g.Allows(api.AgentCallbackKindEvent) || sub.Register == nil {
		return api.ErrCapacity("MCP subscription unavailable")
	}
	post, problem := subscriptionResultPost(g, inv, string(body))
	if problem != nil {
		return problem
	}
	_, problem = h.publishCallback(ctx, g, post, sub.Register)
	return problem
}

func (h *Handler) DeliverMCPNotifications(ctx context.Context) error {
	if h.DeliverMCP == nil || !h.callbacksConfigured() {
		return nil
	}
	return h.DeliverMCP(ctx, h.sendMCPNotice)
}

func (h *Handler) sendMCPNotice(ctx context.Context, t agentmcp.Thread, call string, n agentmcp.Notice) error {
	if !h.LiveMCPThread(ctx, t) {
		return errors.New("MCP thread unavailable")
	}
	grant := CallbackToken{AccountID: t.Account, EndpointID: t.Endpoint, ThreadID: t.ThreadID, IssuedAt: t.IssuedAt, ExpiresAt: t.ExpiresAt, Kinds: []string{api.AgentCallbackKindEvent}}
	if problem := h.admit(ctx, grant); problem != nil {
		return errors.New(problem.Title)
	}
	body, err := json.Marshal(n)
	if err != nil {
		return err
	}
	publication, cancel := context.WithDeadline(ctx, grant.ExpiresAt)
	defer cancel()
	publication = state.WithAgentInboxEventDeadline(publication, grant.ExpiresAt)
	if problem := h.publishSubscriptionEvent(publication, grant, "mcp-"+n.ID, call, "terminal", body); problem != nil {
		return errors.New(problem.Title)
	}
	return nil
}
