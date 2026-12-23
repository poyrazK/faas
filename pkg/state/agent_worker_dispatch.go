package state

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type AgentPoolTicket struct {
	PoolID string
	Owner  AgentQueueRequest
}

type AgentPoolDelivery struct {
	ClaimID          string
	Owner, Worker    AgentQueueRequest
	Active, Eligible bool
}

func (s *PgStore) ClaimDueAgentPools(ctx context.Context, limit int32) ([]AgentPoolTicket, error) {
	rows, err := sqlc.New().ClaimDueAgentPools(ctx, s.pool, limit)
	if err != nil {
		return nil, err
	}
	out := make([]AgentPoolTicket, 0, len(rows))
	for _, p := range rows {
		out = append(out, AgentPoolTicket{PoolID: p.ID.String(), Owner: AgentQueueRequest{
			AccountID: p.AccountID.String(), EndpointID: p.EndpointID.String(), ThreadID: p.ThreadID, IssuedAt: p.IssuedAt.Time.UTC(),
			IssuerOrg: p.IssuerOrg, IssuerAccount: p.IssuerAccount, IssuerRevision: p.IssuerRevision, Queue: p.QueueName}})
	}
	return out, nil
}

// The lease and its durable wake-up commit together. A scheduler racing
// another replica, a manual consumer or a pause must recheck all limits.
func (s *PgStore) FillAgentPool(ctx context.Context, t AgentPoolTicket, limit int32) (int32, error) {
	if !canonicalStateUUID(t.PoolID) || !canonicalStateUUID(t.Owner.AccountID) || limit < 1 {
		return 0, ErrInvalidArgument
	}
	var n int32
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		if err := q.LockAgentQueueCalls(ctx, tx, t.Owner.AccountID); err != nil {
			return err
		}
		p, err := q.LockAgentPool(ctx, tx, mustPgUUID(t.PoolID))
		if err != nil {
			return mapErr(err)
		}
		if !poolOwnerMatches(p, t.Owner) || p.State != "active" {
			return nil
		}
		progress, err := q.AgentPoolProgress(ctx, tx, p.ID)
		if err != nil {
			return err
		}
		if !progress.Eligible {
			return nil
		}
		remaining := p.MaxJobs - progress.Started
		want := min(limit, p.MaxWorkers-progress.Active, remaining)
		if want > 0 {
			n, err = s.assignAgentWorkers(ctx, tx, p, want)
			if err != nil {
				return err
			}
		}
		if n >= remaining {
			return q.StopAgentPoolChecks(ctx, tx, p.ID)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return n, nil
}

func (s *PgStore) assignAgentWorkers(ctx context.Context, tx pgx.Tx, p sqlc.AgentWorkerPool, want int32) (int32, error) {
	q := sqlc.New()
	acct, err := queuePolicyAccountDB(ctx, tx, p.AccountID.String(), p.AppID.String(), true)
	if err != nil {
		return 0, err
	}
	if _, _, err = queueLeaseLimits(acct, QueueLeaseRequest{QueueName: p.QueueName, VisibilitySeconds: int(p.VisibilitySeconds)}); err != nil {
		return 0, err
	}
	b, err := q.QueueLeaseLockBinding(ctx, tx, sqlc.QueueLeaseLockBindingParams{AccountID: p.AccountID, AppID: p.AppID, QueueName: p.QueueName})
	if err != nil {
		return 0, mapErr(err)
	}
	if b.ID != p.BindingID {
		return 0, ErrNotFound
	}
	r := sqlc.AgentQueueRouteRow{AppID: p.AppID, OrgID: p.OrgID, BindingID: p.BindingID}
	for n := int32(0); n < want; n++ {
		clock, err := q.QueueLeaseClock(ctx, tx)
		if err != nil {
			return 0, err
		}
		if !clock.Time.Before(p.ExpiresAt.Time) {
			return n, nil
		}
		worker := AgentQueueRequest{AccountID: p.AccountID.String(), EndpointID: p.WorkerEndpoint.String(),
			ThreadID: poolThreadPrefix + uuid.NewString(), IssuedAt: clock.Time.UTC(), CallID: poolAssignmentCall,
			Operation: AgentClaimWork, Queue: p.QueueName, Visibility: p.VisibilitySeconds}
		// Commit empty polls so dead letters and lane expiries persist.
		// A failed admission still rolls back only this worker's savepoint.
		idle := false
		err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			job, err := s.agentQueueWrite(ctx, sp, worker, r, acct, Invocation{})
			if err != nil {
				return err
			}
			if job.Status == "empty" {
				idle = true
				return nil
			}
			if job.Status != "claimed" {
				return ErrConflict
			}
			return q.InsertAgentPoolWorker(ctx, sp, sqlc.InsertAgentPoolWorkerParams{
				PoolID: p.ID, ClaimID: mustPgUUID(job.ClaimID), MessageID: mustPgUUID(job.MessageID)})
		})
		if errors.Is(err, ErrQuotaExceeded) || errors.Is(err, ErrAgentQueuePayload) {
			return n, nil
		}
		if err != nil {
			return 0, err
		}
		if idle {
			return n, nil
		}
	}
	return want, nil
}

// The generated thread can only retrieve its assignment. It cannot claim
// additional work outside the pool's dispatch budget.
func assignedPoolWork(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	var out AgentQueueResult
	c, err := sqlc.New().AgentQueueCallByKey(ctx, tx, sqlc.AgentQueueCallByKeyParams{
		EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID, ToolCallID: poolAssignmentCall})
	if errors.Is(err, pgx.ErrNoRows) {
		return out, ErrAgentQueueStale
	}
	if err != nil {
		return out, err
	}
	in.ClaimID = c.ID.String()
	if _, err = ownedAgentClaim(ctx, tx, in, r); err != nil {
		return out, err
	}
	return readAgentQueueReceipt(ctx, tx, in, c, true)
}

func finishPoolWork(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, status string) error {
	if !strings.HasPrefix(in.ThreadID, poolThreadPrefix) {
		return nil
	}
	if status == "pending" {
		status = "retried"
	}
	return sqlc.New().FinishAgentPoolWorker(ctx, tx, sqlc.FinishAgentPoolWorkerParams{ClaimID: mustPgUUID(in.ClaimID), Outcome: status})
}

func (s *PgStore) ClaimAgentPoolDeliveries(ctx context.Context, limit int32) ([]AgentPoolDelivery, error) {
	rows, err := sqlc.New().ClaimAgentPoolDeliveries(ctx, s.pool, limit)
	if err != nil {
		return nil, err
	}
	out := make([]AgentPoolDelivery, 0, len(rows))
	for _, row := range rows {
		out = append(out, AgentPoolDelivery{ClaimID: row.ClaimID.String(), Active: row.Status == "active", Eligible: row.Eligible,
			Owner: AgentQueueRequest{AccountID: row.AccountID.String(), EndpointID: row.EndpointID.String(), ThreadID: row.ThreadID,
				IssuedAt: row.IssuedAt.Time.UTC(), IssuerOrg: row.IssuerOrg, IssuerAccount: row.IssuerAccount, IssuerRevision: row.IssuerRevision},
			Worker: AgentQueueRequest{AccountID: row.AccountID.String(), EndpointID: row.WorkerEndpoint.String(), ThreadID: row.WorkerThread,
				IssuedAt: row.WorkerIssued.Time.UTC(), Queue: row.QueueName}})
	}
	return out, nil
}

func (s *PgStore) AckAgentPoolDelivery(ctx context.Context, claimID string) error {
	if !canonicalStateUUID(claimID) {
		return ErrInvalidArgument
	}
	return sqlc.New().AckAgentPoolDelivery(ctx, s.pool, mustPgUUID(claimID))
}

func (s *PgStore) SweepAgentWorkerPools(ctx context.Context, now time.Time) error {
	return sqlc.New().SweepAgentWorkerPools(ctx, s.pool, agentQueueTime(now.Add(-api.AgentQueueReplaySeconds*time.Second)))
}
