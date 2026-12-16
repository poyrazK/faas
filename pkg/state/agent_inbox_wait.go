package state

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type queueDeliveryKey struct{}
type queueDelivery struct{ call, operation, resume string }

// WithAgentQueueDelivery marks a reply verified by the queue store. It is
// never populated from a callback body or its caller-provided metadata.
func WithAgentQueueDelivery(ctx context.Context, in AgentQueueRequest) context.Context {
	// These variants share a persisted operation or a pool receipt.
	op := in.Operation
	switch op {
	case AgentEnqueueBatch, AgentEnqueueAfter:
		op = AgentEnqueue
	case AgentPoolCreate, AgentPoolScale, AgentPoolPause, AgentPoolDelete:
		op = "worker_pool"
	}
	return context.WithValue(ctx, queueDeliveryKey{}, queueDelivery{in.CallID, op, in.ResumeID})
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
	Handled                                         bool // An earlier attempt already queued or answered the call.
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
	return AgentDeferredReply{Handled: row.AnsweredAt.Valid, EndpointID: row.EndpointID.String(), ThreadID: thread, CallID: row.ToolCallID, Operation: row.Operation, Digest: row.RequestDigest,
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
			if r.Handled {
				return nil
			}
		}

		// A pre-upgrade callback already owns its original issued_at. Never
		// graft a retry's token or issuer onto that link. A matching retry
		// also needs no second dispatch while an upgraded call is pending.
		if err := pendingAgentReply(ctx, tx, ep, key, &r); err != nil || r.Handled {
			return err
		}
		if existing.Operation != "" {
			// An older replica might have published without setting answered_at.
			used, err := agentReplyExists(ctx, tx, ep, key)
			if err != nil || !used {
				return err
			}
			r.Handled = true
			return q.AnswerAgentInboxCall(ctx, tx, sqlc.AnswerAgentInboxCallParams{EndpointID: ep, ReplyKey: key})
		}
		if err := checkAgentQueueAndHistory(ctx, tx, r.EndpointID, key, true); err != nil {
			return err
		}
		return q.InsertAgentInboxCall(ctx, tx, sqlc.InsertAgentInboxCallParams{
			EndpointID: ep, ReplyKey: key, AccountID: mustPgUUID(r.Grant.AccountID), Operation: r.Operation,
			ToolCallID: r.CallID, RequestDigest: r.Digest, IssuedAt: agentQueueTime(r.Grant.IssuedAt),
			IssuerOrg: r.Grant.IssuerOrg, IssuerAccount: r.Grant.IssuerAccount, IssuerRevision: r.Grant.IssuerRevision})
	})
	return r, err
}

// A nil retry means a new queue or pool mutation. In that case any
// outstanding callback at this wire address is a conflict.
func pendingAgentReply(ctx context.Context, tx pgx.Tx, ep pgtype.UUID, key string, retry *AgentDeferredReply) error {
	thread, suffix, digest := agentinbox.SplitReplyKey(key)
	rows, err := sqlc.New().AgentPendingReplies(ctx, tx, sqlc.AgentPendingRepliesParams{
		EndpointID: ep, Lane: thread, Suffix: suffix, Digest: digest,
		Channel: api.AgentInboxChannel, MessageID: agentinbox.ResultPrefix + suffix})
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.ScheduleID != "" {
			if retry == nil || retry.Operation != "gregale_sleep" || row.ScheduleID != agentinbox.SleepID(thread, retry.CallID) {
				return ErrAgentQueueCall
			}
		} else {
			if agentinbox.ReplyKey(thread, row.ToolCallID) != key {
				continue
			}
			if retry == nil || retry.CallID != row.ToolCallID || !pendingOperationMatches(retry.Operation, row.Operation) {
				return ErrAgentQueueCall
			}
		}
		retry.Handled = true
	}
	return nil
}

// The sandbox action table records the worker action instead of the RAP name.
func pendingOperationMatches(tool, op string) bool {
	switch {
	case strings.HasPrefix(op, "gregale_"):
		return tool == op
	case op == api.SandboxExecActionArtifactSave:
		return tool == "gregale_save_artifact"
	case op == api.SandboxExecActionArtifactImport:
		return tool == "gregale_get_artifact" || tool == "gregale_import_dependency_artifact"
	case api.IsSandboxExecActionKind(op):
		return tool == "gregale_sandbox"
	case slices.Contains(api.SandboxDesktopActionKinds, op):
		return tool == "gregale_desktop"
	default:
		return tool == "gregale_browser"
	}
}

func agentReplyExists(ctx context.Context, tx pgx.Tx, ep pgtype.UUID, key string) (bool, error) {
	thread, suffix, _ := agentinbox.SplitReplyKey(key)
	return sqlc.New().AgentInboxReplyExists(ctx, tx, sqlc.AgentInboxReplyExistsParams{
		EndpointID: ep, Channel: api.AgentInboxChannel, TargetMessageID: key,
		Lane: thread, MessageID: agentinbox.ResultPrefix + suffix})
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
		sleep, _ := ctx.Value(agentSleepKey{}).(string)
		if row.Operation != "gregale_sleep" || sleep != agentinbox.SleepID(thread, row.ToolCallID) {
			owner, ok := ctx.Value(deferredReplyKey{}).(AgentDeferredReply)
			if !ok || owner.Operation != row.Operation || owner.CallID != row.ToolCallID || owner.Digest != row.RequestDigest ||
				owner.EndpointID != endpoint || owner.ThreadID != thread {
				return ErrConflict
			}
		}
		// The append transaction rolls this back on every failed publication.
		return sqlc.New().AnswerAgentInboxCall(ctx, tx, sqlc.AnswerAgentInboxCallParams{EndpointID: row.EndpointID, ReplyKey: key})
	}
	if admitting {
		if err := pendingAgentReply(ctx, tx, mustPgUUID(endpoint), key, nil); err != nil {
			return err
		}
	}
	return checkAgentQueueAndHistory(ctx, tx, endpoint, key, admitting)
}

func checkAgentQueueAndHistory(ctx context.Context, tx pgx.Tx, endpoint, key string, admitting bool) error {
	thread, suffix, digest := agentinbox.SplitReplyKey(key)
	q := sqlc.New()
	ep := mustPgUUID(endpoint)
	if admitting {
		used, err := agentReplyExists(ctx, tx, ep, key)
		if err != nil {
			return err
		}
		if used {
			return ErrAgentQueueCall
		}
	}
	rows, err := q.AgentInboxQueueOwners(ctx, tx, sqlc.AgentInboxQueueOwnersParams{
		EndpointID: ep, ThreadID: thread, Suffix: suffix, Digest: digest})
	if err != nil {
		return err
	}
	delivery, verified := ctx.Value(queueDeliveryKey{}).(queueDelivery)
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
