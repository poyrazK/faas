// adr: 20261216063414
package agents

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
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
	if _, problem = h.publish(ctx, g, post); problem != nil {
		return problem
	}
	if err := sub.Register(ctx); err != nil {
		return api.ErrCapacity("Retry this MCP request with the same call ID to register the event.")
	}
	return nil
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
	if problem := h.publishSubscriptionEvent(ctx, grant, "mcp-"+n.ID, call, "terminal", body); problem != nil {
		return errors.New(problem.Title)
	}
	return nil
}
