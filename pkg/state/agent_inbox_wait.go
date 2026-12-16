package state

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type waitDeliveryKey struct{}
type waitDelivery struct{ call, operation, resume string }

// WithAgentWaitDelivery marks a reply verified by the queue store. It is
// never populated from a callback body or its caller-provided metadata.
func WithAgentWaitDelivery(ctx context.Context, in AgentQueueRequest) context.Context {
	return context.WithValue(ctx, waitDeliveryKey{}, waitDelivery{in.CallID, in.Operation, in.ResumeID})
}

// Scheduled deliveries may have no idempotency key. The consumer still
// deduplicates them by thread and message ID.
func guardAgentInboxPublication(ctx context.Context, tx pgx.Tx, endpoint, key string, metadata map[string]string) error {
	if lane, id := metadata["thread_id"], metadata["message_id"]; lane != "" && strings.HasPrefix(id, agentinbox.ResultPrefix) {
		wire := agentinbox.Key(lane, id)
		if existing, _, _ := agentinbox.SplitReplyKey(key); existing != "" && wire != key {
			return ErrConflict
		}
		key = wire
	}
	return guardAgentInboxReply(ctx, tx, endpoint, key, false)
}

// Both admission and publication hold this lock through commit. Whichever
// arrives second sees the committed reply or the original wait reservation.
func guardAgentInboxReply(ctx context.Context, tx pgx.Tx, endpoint, key string, admitting bool) error {
	thread, suffix, digest := agentinbox.SplitReplyKey(key)
	if thread == "" {
		return nil
	}
	q := sqlc.New()
	ep := mustPgUUID(endpoint)
	if err := q.LockAgentInboxReply(ctx, tx, sqlc.LockAgentInboxReplyParams{EndpointID: ep, ReplyKey: key}); err != nil {
		return err
	}
	if admitting {
		used, err := q.AgentInboxReplyExists(ctx, tx, sqlc.AgentInboxReplyExistsParams{
			EndpointID: ep, Channel: api.AgentInboxChannel, TargetMessageID: key,
			Lane: thread, MessageID: agentinbox.ResultPrefix + suffix})
		if err != nil {
			return err
		}
		if used {
			return ErrAgentQueueCall
		}
	}
	rows, err := q.AgentInboxReplyWaits(ctx, tx, sqlc.AgentInboxReplyWaitsParams{
		EndpointID: ep, ThreadID: thread, Suffix: suffix, Digest: digest})
	if err != nil {
		return err
	}
	delivery, verified := ctx.Value(waitDeliveryKey{}).(waitDelivery)
	for _, row := range rows {
		if agentinbox.ReplyKey(thread, row.ToolCallID) != key {
			continue
		}
		if admitting {
			return ErrAgentQueueCall
		}
		if !verified || delivery.call != row.ToolCallID || delivery.operation != row.Operation ||
			(delivery.resume != "" && delivery.resume != row.ID.String()) {
			return ErrConflict
		}
	}
	return nil
}
