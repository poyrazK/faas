package state

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Compare a fingerprint of the native receipt record. A RAP claim ID alone
// cannot settle another thread's work or a later delivery of the same job.
func queueLeaseFingerprint(r sqlc.InvocationQueueLeaseReceipt) []byte {
	sum := sha256.Sum256([]byte(r.TokenHash))
	return sum[:]
}

func agentQueuePayload(payload json.RawMessage) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil || len(body) > api.AgentQueuePayloadBytes {
		return nil, ErrAgentQueuePayload
	}
	return body, nil
}

// agentQueuePayloadFits reports whether a hosted agent can take payload.
func agentQueuePayloadFits(payload json.RawMessage) bool {
	_, err := agentQueuePayload(payload)
	return err == nil
}

func claimAgentMessage(ctx context.Context, tx pgx.Tx, c sqlc.AgentQueueCall, in AgentQueueRequest, now time.Time) (AgentQueueResult, []byte, error) {
	out := AgentQueueResult{Queue: c.QueueName, Status: "empty"}
	if c.WaitUntil.Valid && !now.Before(c.WaitUntil.Time) {
		out.Status = "timeout"
		return out, nil, nil
	}
	leases, err := leaseQueueMessagesTx(ctx, tx, QueueLeaseRequest{AccountID: in.AccountID, AppID: c.AppID.String(),
		QueueName: c.QueueName, MaxMessages: 1, VisibilitySeconds: int(in.Visibility)}, true)
	if err != nil {
		return out, nil, err
	}
	if len(leases) == 0 {
		if c.WaitUntil.Valid {
			out.Status = "waiting"
		}
		return out, nil, nil
	}
	inv := leases[0].Invocation
	payload, err := agentQueuePayload(inv.Payload)
	// The hosted lease skips oversized payloads. Keep the check so a
	// payload that changed shape can never reach an inbox.
	if err != nil {
		return out, nil, err
	}
	r, err := sqlc.New().ReadQueueLeaseReceipt(ctx, tx, mustPgUUID(inv.ID))
	if err != nil {
		return out, nil, err
	}
	expires := r.LeaseExpiresAt.Time.UTC()
	inputs, err := bindAgentWorkInputs(ctx, tx, in, c, inv.ID)
	if err != nil {
		return out, nil, err
	}
	contract, err := sqlc.New().HasAgentWorkContract(ctx, tx, mustPgUUID(inv.ID))
	if err != nil {
		return out, nil, err
	}
	return AgentQueueResult{Queue: c.QueueName, Status: "claimed", ClaimID: c.ID.String(), MessageID: inv.ID, HasContract: contract,
		Payload: payload, Attempt: inv.Attempts, ExpiresAt: &expires, InputArtifactIDs: inputs}, queueLeaseFingerprint(r), nil
}

func currentAgentLease(ctx context.Context, tx pgx.Tx, c sqlc.AgentQueueCall, out AgentQueueResult) (Invocation, sqlc.InvocationQueueLeaseReceipt, error) {
	var inv Invocation
	var r sqlc.InvocationQueueLeaseReceipt
	if out.Status != "claimed" || out.ClaimID != c.ID.String() || !canonicalStateUUID(out.MessageID) {
		return inv, r, ErrAgentQueueStale
	}
	q := sqlc.New()
	row, err := q.LockQueueLeaseInvocation(ctx, tx, mustPgUUID(out.MessageID))
	if errors.Is(err, pgx.ErrNoRows) {
		return inv, r, ErrAgentQueueStale
	}
	if err != nil {
		return inv, r, err
	}
	inv, err = invocationFromSQLC(row)
	if err != nil {
		return inv, r, err
	}
	r, err = q.ReadQueueLeaseReceipt(ctx, tx, row.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return inv, r, ErrAgentQueueStale
	}
	if err != nil {
		return inv, r, err
	}
	clock, err := q.QueueLeaseClock(ctx, tx)
	if err != nil {
		return inv, r, err
	}
	sameBinding := inv.QueueBindingID == c.BindingID.String() || inv.QueueBindingID == "" && inv.QueueName == c.QueueName
	if !sameBinding || inv.AppID != c.AppID.String() || inv.AccountID != c.AccountID.String() || inv.Source != InvocationQueue ||
		inv.State != InvocationDispatching || inv.LeaseExpiresAt == nil || !inv.LeaseExpiresAt.After(clock.Time) ||
		inv.Attempts != int(r.Attempt) || inv.ReplayGeneration != r.ReplayGeneration || !bytes.Equal(c.LeaseFingerprint, queueLeaseFingerprint(r)) {
		return inv, r, ErrAgentQueueStale
	}
	return inv, r, nil
}

func (in AgentQueueRequest) decodeReceipt(ctx context.Context, c sqlc.AgentQueueCall, out *AgentQueueResult) error {
	raw, err := in.payloads.Open(ctx, "queue-receipt", c.Receipt, c.AccountID.String(), c.ID.String())
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, out)
}

func readAgentQueueReceipt(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, c sqlc.AgentQueueCall, assignment bool) (AgentQueueResult, error) {
	var out AgentQueueResult
	if err := in.decodeReceipt(ctx, c, &out); err != nil {
		return out, err
	}
	if out.Status == "claimed" {
		inv, lease, err := currentAgentLease(ctx, tx, c, out)
		if err != nil {
			return AgentQueueResult{}, err
		}
		if assignment {
			// A pool thread reads its live assignment. Transport retries of
			// an ordinary call still return the original immutable receipt.
			expires := lease.LeaseExpiresAt.Time.UTC()
			out.Queue, out.ExpiresAt, out.RetainUntilUnix = in.Queue, &expires, expires.Unix()
		}
		out.Payload, err = agentQueuePayload(inv.Payload)
		return out, err
	}
	return out, nil
}

func ownedAgentClaim(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, route sqlc.AgentQueueRouteRow) (sqlc.AgentQueueCall, error) {
	if !canonicalStateUUID(in.ClaimID) {
		return sqlc.AgentQueueCall{}, ErrInvalidArgument
	}
	c, err := sqlc.New().AgentQueueClaimByID(ctx, tx, sqlc.AgentQueueClaimByIDParams{
		ID: mustPgUUID(in.ClaimID), EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID})
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrAgentQueueStale
	}
	if err != nil {
		return c, err
	}
	var owner AgentQueueRequest
	if !sameAgentQueueRoute(c, route, in) || len(c.Receipt) == 0 || json.Unmarshal(c.Routing, &owner) != nil ||
		owner.IssuerOrg != in.IssuerOrg || owner.IssuerAccount != in.IssuerAccount || owner.IssuerRevision != in.IssuerRevision {
		return c, ErrAgentQueueStale
	}
	return c, nil
}

func (s *PgStore) settleAgentMessage(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, route sqlc.AgentQueueRouteRow, acct Account, now time.Time) (AgentQueueResult, error) {
	var out AgentQueueResult
	c, err := ownedAgentClaim(ctx, tx, in, route)
	if err != nil {
		return out, err
	}
	if err = in.decodeReceipt(ctx, c, &out); err != nil {
		return out, err
	}
	inv, r, err := currentAgentLease(ctx, tx, c, out)
	if err != nil {
		return out, err
	}
	out.Queue = in.Queue
	out.ExpiresAt = nil
	out.InputArtifactIDs = nil
	var applied bool
	switch in.Operation {
	case AgentCompleteWork, AgentValidateWorkOutput:
		check, e := checkAgentWorkOutput(ctx, tx, in, route, inv, out.HasContract)
		if e != nil || in.Operation == AgentValidateWorkOutput || check.Status == "invalid" {
			return check, e
		}
		// A contracted invocation can transition to completed only after
		// its validated work result has been written in this transaction.
		if err = finishAgentWork(ctx, tx, in, route, inv.ID); err != nil {
			return AgentQueueResult{}, err
		}
		out.Status = "completed"
		applied, err = s.ackQueueLeaseTx(ctx, tx, inv, now)
	case AgentRetryWork:
		next, e := queueLeaseRetry(inv, acct.Plan, now, time.Duration(in.Delay)*time.Second, in.Reason)
		if e != nil {
			return out, e
		}
		out.Status = string(next.State)
		if next.State == InvocationPending {
			out.RetryAt = &next.DueAt
		}
		applied, err = retryQueueLeaseTx(ctx, tx, inv, next)
	case AgentExtendWork:
		return extendAgentClaim(ctx, tx, in, acct, inv, r, now, out)
	}
	if err == nil && !applied {
		err = ErrAgentQueueStale
	}
	if err == nil {
		err = finishPoolWork(ctx, tx, in, out.Status)
	}
	return out, err
}

func extendAgentClaim(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, acct Account, inv Invocation, r sqlc.InvocationQueueLeaseReceipt, now time.Time, out AgentQueueResult) (AgentQueueResult, error) {
	_, seconds, err := queueLeaseLimits(acct, QueueLeaseRequest{QueueName: in.Queue, VisibilitySeconds: int(in.Visibility)})
	if err != nil {
		return out, err
	}
	lifetime := time.Duration(api.MustLimitsFor(acct.Plan).MaxAsyncInvocationDeadlineSeconds) * time.Second
	seconds, ok := queueLeaseExtension(r.IssuedAt.Time, now, seconds, lifetime)
	if !ok {
		return out, ErrAgentQueueStale
	}
	until, err := extendQueueLeaseTx(ctx, tx, inv, seconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrAgentQueueStale
	}
	if err != nil {
		return out, err
	}
	out.Status, out.ExpiresAt = "extended", &until
	return out, nil
}

// AgentWaitOwner also covers waits that have leased work but still need
// their inbox append acknowledged.
func (s *PgStore) AgentWaitOwner(ctx context.Context, endpoint, thread, call string) (string, error) {
	q := sqlc.New()
	ep, key := mustPgUUID(endpoint), agentinbox.ReplyKey(thread, call)
	// A literal digest can alias a longer ID. Reject it before dispatching
	// even tools outside the queue transaction.
	if _, suffix, digest := agentinbox.SplitReplyKey(key); digest {
		rows, err := q.AgentInboxQueueOwners(ctx, s.pool, sqlc.AgentInboxQueueOwnersParams{
			EndpointID: ep, ThreadID: thread, Suffix: suffix, Digest: true})
		if err != nil {
			return "", err
		}
		for _, row := range rows {
			if row.ToolCallID != call && agentinbox.ReplyKey(thread, row.ToolCallID) == key {
				return "", ErrAgentQueueCall
			}
		}
	}
	owner, err := q.AgentWaitOwner(ctx, s.pool, sqlc.AgentWaitOwnerParams{EndpointID: ep, ThreadID: thread, ToolCallID: call, ReplyKey: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return owner, err
}

// A waiter is a single pending RAP result, never a long-running VM or
// open connection. Multiple apid workers take disjoint batches.
func (s *PgStore) ClaimAgentQueueWaiters(ctx context.Context, n int32) ([]AgentQueueRequest, error) {
	rows, err := sqlc.New().ClaimAgentQueueWaiters(ctx, s.pool, n)
	if err != nil {
		return nil, err
	}
	result := make([]AgentQueueRequest, 0, len(rows))
	for _, row := range rows {
		var in AgentQueueRequest
		if err := json.Unmarshal(row.Routing, &in); err != nil {
			return nil, err
		}
		in.ResumeID, in.IssuedAt = row.ID.String(), row.IssuedAt.Time.UTC()
		result = append(result, in)
	}
	return result, nil
}

func (s *PgStore) AckAgentQueueWaiter(ctx context.Context, id string) error {
	return sqlc.New().AckAgentQueueWaiter(ctx, s.pool, mustPgUUID(id))
}

func (s *PgStore) SweepAgentQueueCalls(ctx context.Context, now time.Time) error {
	if err := sqlc.New().SweepAgentInboxCalls(ctx, s.pool); err != nil {
		return err
	}
	if err := sqlc.New().SweepAgentInboxPayloads(ctx, s.pool); err != nil {
		return err
	}
	if err := sqlc.New().ExpireHeldAgentWork(ctx, s.pool); err != nil {
		return err
	}
	return sqlc.New().SweepAgentQueueCalls(ctx, s.pool, agentQueueTime(now.Add(-api.AgentQueueReplaySeconds*time.Second)))
}
