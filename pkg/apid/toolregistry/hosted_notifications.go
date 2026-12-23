// adr: 20261216063414
package toolregistry

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/agentmcp/mcpdb"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Publish the same initial receipt on RAP replay, even after a decision.
// Only successful inbox delivery arms the notification. Re-registration
// cannot reset a lease or a completed delivery.
func (h *HostedMCP) proposalReceipt(ctx context.Context, row mcpdb.AgentMcpAction, t agentmcp.Thread, hash string, notify bool) (any, error) {
	p, err := h.proposalForThread(ctx, row, t, hash)
	if err != nil {
		return nil, err
	}
	initial := actionReceipt{ID: p.ID, Status: "pending", Review: agentmcp.ReviewPath + "/" + p.ID, Digest: row.RequestSha256, ExpiresAt: p.ExpiresAt}
	if !notify {
		return initial, nil
	}
	return agentmcp.Subscription{Receipt: initial, Register: func(ctx context.Context, tx pgx.Tx) error {
		return h.q.RegisterNotification(ctx, tx, mcpdb.RegisterNotificationParams{AccountID: row.AccountID, ID: row.ID})
	}}, nil
}

// The lease covers only delivery of a status. It never authorizes a tool
// execution. A lost acknowledgement retries with the same inbox message ID.
func (h *HostedMCP) DeliverNotifications(ctx context.Context, send agentmcp.Send) error {
	rows, err := h.q.ClaimNotifications(ctx, h.pool, mcpdb.ClaimNotificationsParams{
		DispatchSeconds: hostedMCPDispatchSeconds, MaxCallbackSeconds: api.AgentCallbackTokenTTLSec,
		Batch: api.AgentMCPNotificationBatch, RetrySeconds: api.AgentMCPNotificationRetrySeconds,
	})
	if err != nil {
		return err
	}
	var failures []error
	for _, row := range rows {
		if err := h.notify(ctx, row, send); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (h *HostedMCP) notify(ctx context.Context, row mcpdb.AgentMcpAction, send agentmcp.Send) error {
	if row.NotifyAfter.InfinityModifier == pgtype.Infinity {
		return nil
	}
	p, err := h.decode(ctx, row)
	if err != nil || p.EventCall == "" {
		return state.ErrNotFound
	}
	status := actionStatus(row)
	if status == "pending" || status == "dispatching" {
		return nil
	}
	if time.Now().Before(p.Thread.ExpiresAt) {
		if h.live(ctx, p.Thread) {
			notice := agentmcp.Notice{ID: p.ID, Status: status, Digest: row.RequestSha256}
			if err := send(ctx, p.Thread, p.EventCall, notice); err != nil {
				return err
			}
		} else {
			closed, err := h.q.NotificationThreadClosed(ctx, h.pool, mcpdb.NotificationThreadClosedParams{
				AccountID: row.AccountID, EndpointID: uuid.MustParse(p.Thread.Endpoint),
				ThreadID: p.Thread.ThreadID, IssuedAt: pgtype.Timestamptz{Time: p.Thread.IssuedAt, Valid: true},
			})
			if err != nil || !closed {
				return err
			}
		}
	}
	return h.q.CompleteNotification(ctx, h.pool, mcpdb.CompleteNotificationParams{AccountID: row.AccountID, ID: row.ID})
}
