package state

// ADR-20261215074800. Pools are managed only by the originating callback
// thread. An operator opts in by provisioning a separate ordered inbox.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	AgentPoolCreate    = "create_worker_pool"
	AgentPoolGet       = "get_worker_pool"
	AgentPoolScale     = "scale_worker_pool"
	AgentPoolPause     = "pause_worker_pool"
	AgentPoolDelete    = "delete_worker_pool"
	poolThreadPrefix   = "pool-worker-"
	poolAssignmentCall = "pool-assignment"
)

var ErrAgentWorkerPool = errors.New("worker pool unavailable. Check the submitting thread, production pull queue and approved worker inbox")

type AgentPoolRequest struct {
	Owner                           AgentQueueRequest
	PoolID, Worker                  string
	MaxWorkers, MaxJobs, TTLSeconds int32
}

type AgentPoolResult struct {
	PoolID        string    `json:"pool_id"`
	Queue         string    `json:"queue"`
	Worker        string    `json:"worker"`
	Status        string    `json:"status"`
	MaxWorkers    int32     `json:"max_workers"`
	MaxJobs       int32     `json:"max_jobs"`
	Visibility    int32     `json:"visibility_seconds"`
	ExpiresAt     time.Time `json:"expires_at"`
	Pending       int64     `json:"pending"`
	Delayed       int64     `json:"delayed"`
	ActiveWorkers int32     `json:"active_workers"`
	Threads       []string  `json:"active_threads,omitempty"`
	Started       int32     `json:"started"`
	Completed     int32     `json:"completed"`
	Retried       int32     `json:"retried"`
	DeadLetter    int32     `json:"dead_letter"`
	Expired       int32     `json:"expired_claims"`
	Cancelled     int32     `json:"cancelled"`
}

func validPoolRequest(req AgentPoolRequest) bool {
	o := req.Owner
	if !canonicalStateUUID(o.AccountID) || !canonicalStateUUID(o.EndpointID) || o.ThreadID == "" ||
		strings.HasPrefix(o.ThreadID, poolThreadPrefix) || o.CallID == "" || !o.IssuedAt.After(o.RevokedBefore) {
		return false
	}
	if o.Operation != AgentPoolCreate && !canonicalStateUUID(req.PoolID) {
		return false
	}
	switch o.Operation {
	case AgentPoolCreate:
		if !api.ValidQueueBindingName(o.Queue) || !api.ValidQueueBindingName(req.Worker) ||
			!strings.HasPrefix(req.Worker, "worker-") || req.PoolID != "" || o.Visibility < 1 || o.Visibility > api.AgentPoolMaxVisibilitySeconds ||
			req.MaxJobs < 1 || req.MaxJobs > api.AgentPoolMaxJobs || req.TTLSeconds < api.AgentPoolMinTTLSeconds || req.TTLSeconds > api.AgentPoolMaxTTLSeconds {
			return false
		}
		fallthrough
	case AgentPoolScale:
		return req.MaxWorkers >= 1 && req.MaxWorkers <= api.AgentPoolMaxWorkers
	case AgentPoolGet, AgentPoolPause, AgentPoolDelete:
		return true
	}
	return false
}

func (s *PgStore) ManageAgentPool(ctx context.Context, req AgentPoolRequest) (AgentPoolResult, error) {
	var out AgentPoolResult
	if !validPoolRequest(req) {
		return out, ErrInvalidArgument
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		if err := q.LockAgentQueueCalls(ctx, tx, req.Owner.AccountID); err != nil {
			return err
		}
		now, err := q.QueueLeaseClock(ctx, tx)
		if err != nil {
			return err
		}
		out, err = manageAgentPool(ctx, tx, req, now.Time.UTC())
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrNotFound) {
		return AgentPoolResult{}, ErrAgentWorkerPool
	}
	return out, err
}

func poolCall(ctx context.Context, tx pgx.Tx, o AgentQueueRequest) (sqlc.AgentWorkerPoolCall, error) {
	return sqlc.New().AgentPoolCallByKey(ctx, tx, sqlc.AgentPoolCallByKeyParams{
		EndpointID: mustPgUUID(o.EndpointID), ThreadID: o.ThreadID, ToolCallID: o.CallID})
}

func poolOwnerMatches(p sqlc.AgentWorkerPool, o AgentQueueRequest) bool {
	return p.AccountID.String() == o.AccountID && p.EndpointID.String() == o.EndpointID && p.ThreadID == o.ThreadID &&
		p.IssuerOrg == o.IssuerOrg && p.IssuerAccount == o.IssuerAccount && p.IssuerRevision == o.IssuerRevision &&
		p.IssuedAt.Time.After(o.RevokedBefore)
}

func manageAgentPool(ctx context.Context, tx pgx.Tx, req AgentPoolRequest, now time.Time) (AgentPoolResult, error) {
	q := sqlc.New()
	var out AgentPoolResult
	o := req.Owner
	raw, err := json.Marshal(req)
	if err != nil {
		return out, ErrInvalidArgument
	}
	digest := sha256.Sum256(raw)
	if o.Operation != AgentPoolGet {
		c, err := poolCall(ctx, tx, o)
		if err == nil {
			p, err := q.LockAgentPool(ctx, tx, c.PoolID)
			if err != nil {
				return out, err
			}
			if !poolOwnerMatches(p, o) || !bytes.Equal(c.RequestHash, digest[:]) {
				return out, ErrAgentQueueCall
			}
			err = json.Unmarshal(c.Receipt, &out)
			return out, err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return out, err
		}
		if err = checkPoolAdmission(ctx, tx, o); err != nil {
			return out, err
		}
	}
	var p sqlc.AgentWorkerPool
	if o.Operation == AgentPoolCreate {
		p, err = createAgentPool(ctx, tx, req, now)
	} else {
		p, err = changeAgentPool(ctx, tx, req, now)
	}
	if err != nil {
		return out, err
	}
	out, err = agentPoolSnapshot(ctx, tx, p, now, o.Operation == AgentPoolGet)
	if err != nil || o.Operation == AgentPoolGet {
		return out, err
	}
	receipt, err := json.Marshal(out)
	if err != nil {
		return out, err
	}
	return out, q.InsertAgentPoolCall(ctx, tx, sqlc.InsertAgentPoolCallParams{EndpointID: p.EndpointID, ThreadID: p.ThreadID,
		ToolCallID: o.CallID, PoolID: p.ID, RequestHash: digest[:], Receipt: receipt})
}

func checkPoolAdmission(ctx context.Context, tx pgx.Tx, o AgentQueueRequest) error {
	q := sqlc.New()
	if _, err := q.AgentQueueCallByKey(ctx, tx, sqlc.AgentQueueCallByKeyParams{EndpointID: mustPgUUID(o.EndpointID), ThreadID: o.ThreadID, ToolCallID: o.CallID}); err == nil {
		return ErrAgentQueueCall
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if _, err := resultCallByKey(ctx, tx, o); err == nil {
		return ErrAgentQueueCall
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	if err := guardAgentInboxReply(ctx, tx, o.EndpointID, agentinbox.ReplyKey(o.ThreadID, o.CallID), true); err != nil {
		return err
	}
	usage, err := q.AgentPoolUsage(ctx, tx, mustPgUUID(o.AccountID))
	if err != nil {
		return err
	}
	// Keep pause and deletion available when admission is exhausted.
	if o.Operation == AgentPoolCreate && usage.Pools >= api.AgentPoolsPerAccount ||
		(o.Operation == AgentPoolCreate || o.Operation == AgentPoolScale) && usage.Calls >= api.AgentPoolCallsPerDay {
		return ErrQuotaExceeded
	}
	return nil
}

func createAgentPool(ctx context.Context, tx pgx.Tx, req AgentPoolRequest, now time.Time) (sqlc.AgentWorkerPool, error) {
	var p sqlc.AgentWorkerPool
	o := req.Owner
	route, err := agentQueueRoute(ctx, tx, o)
	if err != nil {
		return p, err
	}
	acct, err := queuePolicyAccountDB(ctx, tx, o.AccountID, route.AppID.String(), true)
	if err != nil {
		return p, err
	}
	if _, _, err = queueLeaseLimits(acct, QueueLeaseRequest{QueueName: o.Queue, VisibilitySeconds: int(o.Visibility)}); err != nil {
		return p, err
	}
	if req.MaxWorkers > route.MaxConcurrency {
		return p, ErrInvalidArgument
	}
	q := sqlc.New()
	worker, err := q.AgentPoolWorkerRoute(ctx, tx, sqlc.AgentPoolWorkerRouteParams{OwnerEndpoint: mustPgUUID(o.EndpointID),
		AccountID: mustPgUUID(o.AccountID), AppID: route.AppID, OrgID: route.OrgID, Worker: req.Worker})
	if err != nil {
		return p, err
	}
	return q.InsertAgentWorkerPool(ctx, tx, sqlc.InsertAgentWorkerPoolParams{AccountID: mustPgUUID(o.AccountID), AppID: route.AppID, OrgID: route.OrgID,
		EndpointID: mustPgUUID(o.EndpointID), ThreadID: o.ThreadID, IssuedAt: agentQueueTime(o.IssuedAt),
		IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision,
		BindingID: route.BindingID, QueueName: o.Queue, WorkerEndpoint: worker, Worker: req.Worker,
		MaxWorkers: req.MaxWorkers, MaxJobs: req.MaxJobs, VisibilitySeconds: o.Visibility,
		ExpiresAt: agentQueueTime(now.Add(time.Duration(req.TTLSeconds) * time.Second))})
}

func changeAgentPool(ctx context.Context, tx pgx.Tx, req AgentPoolRequest, now time.Time) (sqlc.AgentWorkerPool, error) {
	q := sqlc.New()
	p, err := q.LockAgentPool(ctx, tx, mustPgUUID(req.PoolID))
	if err != nil {
		return p, err
	}
	o := req.Owner
	if !poolOwnerMatches(p, o) {
		return p, ErrAgentWorkerPool
	}
	if o.Operation == AgentPoolGet {
		return p, nil
	}
	if p.State == "deleted" || !p.ExpiresAt.Time.After(now) {
		return p, ErrAgentWorkerPool
	}
	switch o.Operation {
	case AgentPoolScale:
		o.Queue = p.QueueName
		r, err := agentQueueRoute(ctx, tx, o)
		if err != nil {
			return p, err
		}
		if r.BindingID != p.BindingID || r.AppID != p.AppID || r.OrgID != p.OrgID {
			return p, ErrAgentWorkerPool
		}
		if req.MaxWorkers > r.MaxConcurrency {
			return p, ErrInvalidArgument
		}
		p.MaxWorkers, p.State = req.MaxWorkers, "active"
	case AgentPoolPause:
		if p.State == "paused" {
			return p, ErrConflict
		}
		p.State = "paused"
	case AgentPoolDelete:
		p.State = "deleted"
	}
	return q.UpdateAgentPool(ctx, tx, sqlc.UpdateAgentPoolParams{ID: p.ID, MaxWorkers: p.MaxWorkers, State: p.State})
}

func agentPoolSnapshot(ctx context.Context, tx pgx.Tx, p sqlc.AgentWorkerPool, now time.Time, threads bool) (AgentPoolResult, error) {
	var out AgentPoolResult
	q := sqlc.New()
	progress, err := q.AgentPoolProgress(ctx, tx, p.ID)
	if err != nil {
		return out, err
	}
	out = AgentPoolResult{PoolID: p.ID.String(), Queue: p.QueueName, Worker: p.Worker, MaxWorkers: p.MaxWorkers, MaxJobs: p.MaxJobs,
		Visibility: p.VisibilitySeconds, ExpiresAt: p.ExpiresAt.Time.UTC(), Status: p.State,
		Started: progress.Started, ActiveWorkers: progress.Active, Completed: progress.Completed, Retried: progress.Retried,
		DeadLetter: progress.DeadLetter, Cancelled: progress.Cancelled, Expired: progress.Expired}
	if threads {
		out.Threads = progress.ActiveThreads
	}
	switch {
	case p.State == "deleted":
		if progress.Active > 0 {
			out.Status = "draining"
		}
	case !now.Before(out.ExpiresAt):
		out.Status = "expired"
	case progress.Started >= p.MaxJobs:
		out.Status = "exhausted"
	case p.State == "active" && !progress.Eligible:
		out.Status = "unavailable"
	}
	if progress.Eligible {
		stats, err := q.AgentQueueDepth(ctx, tx, sqlc.AgentQueueDepthParams{AccountID: p.AccountID, AppID: p.AppID, BindingID: p.BindingID, QueueName: p.QueueName})
		if err != nil {
			return AgentPoolResult{}, err
		}
		out.Pending, out.Delayed = stats.Pending, stats.Delayed
	}
	return out, nil
}
