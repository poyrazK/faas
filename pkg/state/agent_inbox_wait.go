package state

import (
	"context"
	"errors"
	"slices"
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

// Lock every distinct result lane before taking endpoint or channel locks.
// Overlapping batches must take the locks in the same order as each other.
func guardAgentInboxBatch(ctx context.Context, tx pgx.Tx, endpoint string, items []ManagedRealtimeBatchItem) error {
	var keys []string
	for _, item := range items {
		lane, id := item.Metadata["thread_id"], item.Metadata["message_id"]
		if lane != "" && strings.HasPrefix(id, agentinbox.ResultPrefix) {
			keys = append(keys, agentinbox.Key(lane, id))
		}
	}
	slices.Sort(keys)
	for _, key := range slices.Compact(keys) {
		if err := guardAgentInboxReply(ctx, tx, endpoint, key, false); err != nil {
			return err
		}
	}
	return nil
}

// Only the scheduler knows which persisted one-shot schedule it is delivering.
type agentSleepKey struct{}

type deferredReplyKey struct{}

// AgentDeferredReply is the original authority for a hosted call whose
// completion runs outside the HTTP request (possibly on another replica).
type AgentDeferredReply struct {
	Grant                                           AgentInboxGrant
	EndpointID, ThreadID, CallID, Operation, Digest string
}

func WithAgentDeferredReply(ctx context.Context, r AgentDeferredReply) context.Context {
	return context.WithValue(ctx, deferredReplyKey{}, r)
}

func (s *PgStore) AgentDeferredReply(ctx context.Context, endpoint, thread, call string) (AgentDeferredReply, error) {
	row, err := sqlc.New().AgentInboxCall(ctx, s.pool, sqlc.AgentInboxCallParams{
		EndpointID: mustPgUUID(endpoint), ReplyKey: agentinbox.ReplyKey(thread, call)})
	if err != nil {
		return AgentDeferredReply{}, mapErr(err)
	}
	return deferredReply(row, thread), nil
}

func deferredReply(row sqlc.AgentInboxCall, thread string) AgentDeferredReply {
	return AgentDeferredReply{EndpointID: row.EndpointID.String(), ThreadID: thread, CallID: row.ToolCallID, Operation: row.Operation, Digest: row.RequestDigest,
		Grant: AgentInboxGrant{AccountID: row.AccountID.String(), IssuedAt: row.IssuedAt.Time.UTC(), IssuerOrg: row.IssuerOrg, IssuerAccount: row.IssuerAccount, IssuerRevision: row.IssuerRevision}}
}

// Reserve before dispatch. A lost HTTP response can be retried with a fresh
// token, but cannot transfer the reservation or change the operation.
func (s *PgStore) ReserveAgentDeferredReply(ctx context.Context, r AgentDeferredReply) (AgentDeferredReply, error) {
	key := agentinbox.ReplyKey(r.ThreadID, r.CallID)
	ep := mustPgUUID(r.EndpointID)
	q := sqlc.New()
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		existing, err := lockAgentInboxReply(ctx, tx, r.EndpointID, key)
		if err != nil {
			return err
		}
		if existing.Operation != "" {
			old := deferredReply(existing, r.ThreadID)
			if old.CallID != r.CallID || old.Operation != r.Operation || old.Digest != r.Digest ||
				old.Grant.AccountID != r.Grant.AccountID || old.Grant.IssuerOrg != r.Grant.IssuerOrg ||
				old.Grant.IssuerAccount != r.Grant.IssuerAccount || old.Grant.IssuerRevision != r.Grant.IssuerRevision {
				return ErrAgentQueueCall
			}
			r = old
			return nil
		}
		if err := checkAgentWaitAndHistory(ctx, tx, r.EndpointID, key, true); err != nil {
			return err
		}
		return q.InsertAgentInboxCall(ctx, tx, sqlc.InsertAgentInboxCallParams{
			EndpointID: ep, ReplyKey: key, AccountID: mustPgUUID(r.Grant.AccountID), Operation: r.Operation,
			ToolCallID: r.CallID, RequestDigest: r.Digest, IssuedAt: agentQueueTime(r.Grant.IssuedAt),
			IssuerOrg: r.Grant.IssuerOrg, IssuerAccount: r.Grant.IssuerAccount, IssuerRevision: r.Grant.IssuerRevision})
	})
	return r, err
}

func lockAgentInboxReply(ctx context.Context, tx pgx.Tx, endpoint, key string) (sqlc.AgentInboxCall, error) {
	ep := mustPgUUID(endpoint)
	q := sqlc.New()
	if err := q.LockAgentInboxReply(ctx, tx, sqlc.LockAgentInboxReplyParams{EndpointID: ep, ReplyKey: key}); err != nil {
		return sqlc.AgentInboxCall{}, err
	}
	row, err := q.AgentInboxCall(ctx, tx, sqlc.AgentInboxCallParams{EndpointID: ep, ReplyKey: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return sqlc.AgentInboxCall{}, nil
	}
	return row, err
}

// Both admission and publication hold this lock through commit. Whichever
// arrives second sees the committed reply or the original wait reservation.
func guardAgentInboxReply(ctx context.Context, tx pgx.Tx, endpoint, key string, admitting bool) error {
	thread, _, _ := agentinbox.SplitReplyKey(key)
	if thread == "" {
		return nil
	}
	row, err := lockAgentInboxReply(ctx, tx, endpoint, key)
	if err != nil {
		return err
	}
	if row.Operation != "" {
		if admitting {
			return ErrAgentQueueCall
		}
		if sleep, ok := ctx.Value(agentSleepKey{}).(string); ok && row.Operation == "gregale_sleep" && sleep == agentinbox.SleepID(thread, row.ToolCallID) {
			return nil
		}
		owner, ok := ctx.Value(deferredReplyKey{}).(AgentDeferredReply)
		if !ok || owner.Operation != row.Operation || owner.CallID != row.ToolCallID || owner.Digest != row.RequestDigest ||
			owner.EndpointID != endpoint || owner.ThreadID != thread {
			return ErrConflict
		}
		return nil
	}
	return checkAgentWaitAndHistory(ctx, tx, endpoint, key, admitting)
}

func checkAgentWaitAndHistory(ctx context.Context, tx pgx.Tx, endpoint, key string, admitting bool) error {
	thread, suffix, digest := agentinbox.SplitReplyKey(key)
	q := sqlc.New()
	ep := mustPgUUID(endpoint)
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
