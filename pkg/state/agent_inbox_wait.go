package state

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrAgentQueueAnswered acknowledges an identical, already verified queue
// delivery without inserting another message after history was pruned.
var ErrAgentQueueAnswered = errors.New("queue reply already published")

type queueDeliveryKey struct{}
type queueDelivery struct{ call, operation, resume string }

// WithAgentQueueDelivery marks a reply verified by the queue store. It is
// never populated from a callback body or its caller-provided metadata.
func WithAgentQueueDelivery(ctx context.Context, in AgentQueueRequest) context.Context {
	return context.WithValue(ctx, queueDeliveryKey{}, queueDelivery{in.CallID, AgentQueueReceiptOperation(in.Operation), in.ResumeID})
}

// AgentQueueReceiptOperation returns the operation recorded by the queue
// ledger. The store checks the precise operation and arguments on replay.
func AgentQueueReceiptOperation(op string) string {
	switch op {
	case AgentEnqueueBatch, AgentEnqueueAfter:
		op = AgentEnqueue
	case AgentPoolCreate, AgentPoolScale, AgentPoolPause, AgentPoolDelete:
		op = "worker_pool"
	}
	return op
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

// IsAgentSleep identifies one-shot RAP results, including schedules created
// before the inbox reservation table existed. Recurring ticks use a separate
// metadata format and must keep their occurrence-specific message IDs.
func (row ManagedRealtimeSchedule) IsAgentSleep() bool {
	return row.Channel == api.AgentInboxChannel && strings.HasPrefix(row.ID, agentinbox.SleepPrefix) &&
		strings.HasPrefix(row.Metadata["message_id"], agentinbox.ResultPrefix)
}

// Only the scheduler knows which persisted one-shot schedule it is delivering.
type agentSleepKey struct{}

type deferredReplyKey struct{}

// Limit the dispatch itself, not the lifetime of an asynchronous operation.
// Start the request timeout before acquiring a longer database lease.
const AgentDispatchTimeout = 2 * time.Minute

var ErrAgentDispatchBusy = errors.New("agent call is already being dispatched")

// AgentDeferredReply binds a hosted mutation and its immediate or delayed
// reply to one operation, request fingerprint and original authority.
type AgentDeferredReply struct {
	Grant                                           AgentInboxGrant
	EndpointID, ThreadID, CallID, Operation, Digest string
	// LegacyDigest is only for matching the exact request on older replicas.
	// New reservations always store the canonical Digest.
	LegacyDigest         string
	Pending, Answered    bool
	dispatchUntil        pgtype.Timestamptz
	subscriptionIssuedAt pgtype.Timestamptz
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
	return AgentDeferredReply{Answered: row.AnsweredAt.Valid, EndpointID: row.EndpointID.String(), ThreadID: thread, CallID: row.ToolCallID, Operation: row.Operation, Digest: row.RequestDigest,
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
			if old.CallID != r.CallID || old.Operation != r.Operation || (old.Digest != r.Digest && old.Digest != r.LegacyDigest) ||
				old.Grant.AccountID != r.Grant.AccountID || old.Grant.IssuerOrg != r.Grant.IssuerOrg ||
				old.Grant.IssuerAccount != r.Grant.IssuerAccount || old.Grant.IssuerRevision != r.Grant.IssuerRevision {
				return ErrAgentQueueCall
			}
			r = old
			if r.Answered {
				return registerAgentReceipt(ctx, tx, existing, r.ThreadID)
			}
		}

		// A pre-upgrade callback already owns its original issued_at. Never
		// graft a retry's token or issuer onto that link. A matching retry
		// also needs no second dispatch while an upgraded call is pending.
		if err := pendingAgentReply(ctx, tx, ep, key, &r, false); err != nil || r.Pending {
			return err
		}
		legacySub := existing.Operation == "" && r.subscriptionIssuedAt.Valid
		if existing.Operation != "" || legacySub {
			// An older replica might have published without setting answered_at.
			r.Answered, err = agentReplyExists(ctx, tx, ep, key)
			if err != nil {
				return err
			}
			if legacySub {
				// Re-acknowledge the existing subscription if the original reply
				// was lost. Never introduce a new grant for future events.
				r.Grant = AgentInboxGrant{AccountID: r.Grant.AccountID, IssuedAt: r.subscriptionIssuedAt.Time.UTC()}
				return nil
			}
			if r.Answered {
				return answerAgentReceipt(ctx, tx, existing, r.ThreadID)
			}
		} else {
			if err := checkAgentQueueAndHistory(ctx, tx, r.EndpointID, key, true); err != nil {
				return err
			}
			if err := q.InsertAgentInboxCall(ctx, tx, sqlc.InsertAgentInboxCallParams{
				EndpointID: ep, ReplyKey: key, AccountID: mustPgUUID(r.Grant.AccountID), Operation: r.Operation,
				ToolCallID: r.CallID, RequestDigest: r.Digest, IssuedAt: agentQueueTime(r.Grant.IssuedAt),
				IssuerOrg: r.Grant.IssuerOrg, IssuerAccount: r.Grant.IssuerAccount, IssuerRevision: r.Grant.IssuerRevision}); err != nil {
				return err
			}
		}
		// A reservation alone doesn't mean the first attempt committed work.
		// Let the caller retry a busy dispatch rather than acknowledging it.
		r.dispatchUntil, err = q.ClaimAgentInboxDispatch(ctx, tx, sqlc.ClaimAgentInboxDispatchParams{
			EndpointID: ep, ReplyKey: key, LeaseSeconds: int32(AgentDispatchTimeout/time.Second) + 15})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrAgentDispatchBusy
		}
		return err
	})
	return r, err
}

// ReleaseAgentInboxDispatch lets a failed attempt retry immediately. A lost
// release only delays a retry until the lease expires.
func (s *PgStore) ReleaseAgentInboxDispatch(ctx context.Context, r AgentDeferredReply) error {
	if !r.dispatchUntil.Valid {
		return nil
	}
	return sqlc.New().ReleaseAgentInboxDispatch(ctx, s.pool, sqlc.ReleaseAgentInboxDispatchParams{
		EndpointID: mustPgUUID(r.EndpointID), ReplyKey: agentinbox.ReplyKey(r.ThreadID, r.CallID), DispatchUntil: r.dispatchUntil})
}

// A legacy link owns the address both during admission and during publication.
// Only its matching retry, callback worker or persisted sleep may use it.
func pendingAgentReply(ctx context.Context, tx pgx.Tx, ep pgtype.UUID, key string, retry *AgentDeferredReply, publishing bool) error {
	thread, suffix, digest := agentinbox.SplitReplyKey(key)
	rows, err := sqlc.New().AgentPendingReplies(ctx, tx, sqlc.AgentPendingRepliesParams{
		EndpointID: ep, Lane: thread, Suffix: suffix, Digest: digest,
		Channel: api.AgentInboxChannel, MessageID: agentinbox.ResultPrefix + suffix})
	if err != nil {
		return err
	}
	for _, row := range rows {
		if row.ScheduleID != "" {
			if publishing {
				if sleep, _ := ctx.Value(agentSleepKey{}).(string); sleep != row.ScheduleID {
					return ErrAgentQueueCall
				}
				continue
			}
			if retry == nil || retry.Operation != "gregale_sleep" || row.ScheduleID != agentinbox.SleepID(thread, retry.CallID) {
				return ErrAgentQueueCall
			}
		} else {
			if agentinbox.ReplyKey(thread, row.ToolCallID) != key {
				continue
			}
			if retry == nil || retry.CallID != row.ToolCallID || !pendingOperationMatches(retry.Operation, row.Operation, publishing) {
				return ErrAgentQueueCall
			}
			if row.SubscriptionIssuedAt.Valid {
				// Subscription registration has an immediate reply. A stored
				// subscription alone does not imply that reply was published.
				retry.subscriptionIssuedAt = row.SubscriptionIssuedAt
				continue
			}
		}
		retry.Pending = true
	}
	return nil
}

// The sandbox action table records the worker action instead of the RAP name.
func pendingOperationMatches(tool, op string, publishing bool) bool {
	switch {
	case publishing && tool == "gregale_sandbox" && api.IsSandboxExecActionKind(op):
		// The sandbox worker also delivers both artifact transfers.
		return true
	case op == "gregale_task":
		return tool == op || tool == "gregale_list_mcp_tools" || tool == "gregale_call_mcp_tool"
	case strings.HasPrefix(op, "gregale_"):
		return tool == op
	case op == api.SandboxExecActionArtifactSave:
		return tool == "gregale_save_artifact"
	case op == api.SandboxExecActionArtifactImport:
		return tool == "gregale_get_artifact" || tool == "gregale_import_dependency_artifact" || tool == "gregale_import_object"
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

// Make the subscription usable in the same commit as its first receipt.
// Registration is idempotent so a retry can repair a pre-upgrade answer.
func registerAgentReceipt(ctx context.Context, tx pgx.Tx, row sqlc.AgentInboxCall, thread string) error {
	switch row.Operation {
	case "gregale_ask_human", "gregale_acquire_lock":
		return sqlc.New().RegisterAgentInboxReceipt(ctx, tx, sqlc.RegisterAgentInboxReceiptParams{
			EndpointID: row.EndpointID, ReplyKey: row.ReplyKey, ThreadID: thread})
	}
	return nil
}

func answerAgentReceipt(ctx context.Context, tx pgx.Tx, row sqlc.AgentInboxCall, thread string) error {
	if err := sqlc.New().AnswerAgentInboxCall(ctx, tx, sqlc.AnswerAgentInboxCallParams{
		EndpointID: row.EndpointID, ReplyKey: row.ReplyKey}); err != nil {
		return err
	}
	return registerAgentReceipt(ctx, tx, row, thread)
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
		// The callback acknowledgment is a separate write. After history
		// eviction the durable answer is the only remaining replay guard.
		if row.AnsweredAt.Valid {
			return ErrConflict
		}
		owner, ok := ctx.Value(deferredReplyKey{}).(AgentDeferredReply)
		if !ok || owner.Operation != row.Operation || owner.CallID != row.ToolCallID || owner.Digest != row.RequestDigest ||
			owner.EndpointID != endpoint || owner.ThreadID != thread {
			return ErrConflict
		}
		// A schedule ID proves which wake is due, not that its issuer still
		// has access. Require the worker's checked reservation above as well.
		if sleep, scheduled := ctx.Value(agentSleepKey{}).(string); scheduled &&
			(row.Operation != "gregale_sleep" || sleep != agentinbox.SleepID(thread, row.ToolCallID)) {
			return ErrConflict
		}
		// A stale dispatch cannot publish after a successor took its lease.
		if owner.dispatchUntil.Valid && !owner.dispatchUntil.Time.Equal(row.DispatchUntil.Time) {
			return ErrConflict
		}
		// The append transaction rolls this back on every failed publication.
		return answerAgentReceipt(ctx, tx, row, thread)
	}
	var proof *AgentDeferredReply
	if owner, ok := ctx.Value(deferredReplyKey{}).(AgentDeferredReply); !admitting && ok && owner.EndpointID == endpoint && owner.ThreadID == thread {
		proof = &owner
	}
	if err := pendingAgentReply(ctx, tx, mustPgUUID(endpoint), key, proof, !admitting); err != nil {
		if !admitting && errors.Is(err, ErrAgentQueueCall) {
			return ErrConflict
		}
		return err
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
	matched := false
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
		matched = true
		first, err := q.AnswerAgentQueueDelivery(ctx, tx, sqlc.AnswerAgentQueueDeliveryParams{
			OwnerID: row.ID, Operation: row.Operation, EndpointID: ep, ThreadID: thread, ToolCallID: row.ToolCallID})
		if err != nil {
			return err
		}
		if !first {
			return ErrAgentQueueAnswered
		}
	}
	// Reads have no ledger entry. A leased worker must still own one.
	if verified && delivery.resume != "" && !matched {
		return ErrConflict
	}
	return nil
}
