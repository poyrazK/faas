package agents

// ADR-20261214124000. Each account's short transactions serialize admission,
// expiry and FIFO promotion. No database connection is held while an agent waits.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

const (
	LockAcquire   = "acquire"
	LockRenew     = "renew"
	LockRelease   = "release"
	LockGet       = "get"
	lockRetention = api.AgentLockRetentionSeconds * time.Second
)

var ErrLockConflict = errors.New("invalid lease transition or reused call ID")

type LockRequest struct {
	Owner                   EventOwner
	CallID                  string
	ProviderCallID          *string
	IssuedAt                time.Time
	Operation, Resource, ID string
	TTL, Wait               int32
}

type LockStatus struct {
	Resource  string    `json:"resource"`
	State     string    `json:"state"`
	ID        string    `json:"lock_id,omitempty"`
	Mine      bool      `json:"mine"`
	OwnerApp  string    `json:"owner_app,omitempty"`
	Fence     string    `json:"fence,omitempty"`
	GrantedAt time.Time `json:"granted_at,omitzero"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
	WaitUntil time.Time `json:"wait_until,omitzero"`
}

func lockOwner(r sqlc.AgentResourceLock) EventOwner {
	return EventOwner{AccountID: r.AccountID.String(), EndpointID: r.EndpointID.String(), ThreadID: r.ThreadID,
		IssuerOrg: r.IssuerOrg, IssuerAccount: r.IssuerAccount, IssuerRevision: r.IssuerRevision}
}

func ownsLock(r sqlc.AgentResourceLock, o EventOwner) bool {
	if !r.IssuedAt.Time.After(o.RevokedBefore) {
		return false
	}
	o.RevokedBefore = time.Time{}
	return lockOwner(r) == o
}

func lockStatus(r sqlc.AgentResourceLock, mine bool) LockStatus {
	out := LockStatus{Resource: r.Resource, State: r.State, Mine: mine, ExpiresAt: r.ExpiresAt.Time.UTC(), GrantedAt: r.GrantedAt.Time.UTC()}
	if r.State == "held" {
		out.OwnerApp = r.AppSlug
	}
	if mine {
		out.ID = r.ID.String()
		if r.State == "held" {
			out.Fence = strconv.FormatInt(r.Ticket, 10)
		}
		if r.State == "waiting" || r.State == "timed_out" {
			out.WaitUntil = r.WaitUntil.Time.UTC()
		}
	}
	return out
}

func (s *Store) withLocks(ctx context.Context, account string, fn func(pgx.Tx, time.Time) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.SerializeAgentLocks(ctx, tx, account); err != nil {
			return err
		}
		clock, err := s.q.AgentLockTime(ctx, tx)
		if err != nil {
			return err
		}
		args := sqlc.CloseDueAgentLocksParams{AccountID: eventID(account), AsOf: clock}
		if err = s.q.CloseDueAgentLocks(ctx, tx, args); err != nil {
			return err
		}
		if err = s.q.PromoteAgentLocks(ctx, tx, sqlc.PromoteAgentLocksParams(args)); err != nil {
			return err
		}
		if fn == nil {
			return nil
		}
		return fn(tx, clock.Time.UTC())
	})
}

// The replay key is local to an inbox thread. Re-signing a callback is
// allowed, but changing the issuer, app route or arguments is not.
func lockHash(in LockRequest, route sqlc.AgentLockRoute) []byte {
	in.IssuedAt = time.Time{}
	in.Owner.RevokedBefore = time.Time{}
	raw, _ := json.Marshal([]any{in, route.AppID, route.AppSlug, route.OrgID})
	sum := sha256.Sum256(raw)
	return sum[:]
}

func (s *Store) ResourceLock(ctx context.Context, in LockRequest) (LockStatus, error) {
	var out LockStatus
	o := in.Owner
	err := s.withLocks(ctx, o.AccountID, func(tx pgx.Tx, now time.Time) error {
		route, err := s.q.AgentLockRoute(ctx, tx, sqlc.AgentLockRouteParams{EndpointID: eventID(o.EndpointID), AccountID: eventID(o.AccountID),
			ThreadID: o.ThreadID, IssuedAt: eventTime(in.IssuedAt)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		hash := lockHash(in, route)
		saved, err := s.q.AgentLockCall(ctx, tx, sqlc.AgentLockCallParams{EndpointID: route.EndpointID, ThreadID: o.ThreadID, ToolCallID: in.CallID})
		if err == nil {
			if !bytes.Equal(saved.RequestHash, hash) || !saved.IssuedAt.Time.After(o.RevokedBefore) {
				return ErrLockConflict
			}
			return json.Unmarshal(saved.Result, &out)
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		counts, err := s.q.CountAgentLocks(ctx, tx, sqlc.CountAgentLocksParams{AccountID: route.AccountID, Since: eventTime(now.Add(-24 * time.Hour))})
		if err != nil {
			return err
		}
		if counts.Calls >= api.AgentLockCallsPerAccountPerDay && in.Operation != LockRelease {
			return &LimitError{Limit: "AgentLockCallsPerAccountPerDay", Max: api.AgentLockCallsPerAccountPerDay, Observed: int(counts.Calls)}
		}
		out, err = s.applyLock(ctx, tx, in, route, now, counts.Active)
		if err != nil {
			return err
		}
		body, err := json.Marshal(out)
		if err != nil {
			return err
		}
		return s.q.SaveAgentLockCall(ctx, tx, sqlc.SaveAgentLockCallParams{EndpointID: route.EndpointID, ThreadID: o.ThreadID,
			ToolCallID: in.CallID, AccountID: route.AccountID, IssuedAt: eventTime(in.IssuedAt), RequestHash: hash, Result: body, CreatedAt: eventTime(now)})
	})
	return out, err
}

func (s *Store) applyLock(ctx context.Context, tx pgx.Tx, in LockRequest, route sqlc.AgentLockRoute, now time.Time, active int32) (LockStatus, error) {
	if in.ID == "" {
		return s.namedLock(ctx, tx, in, route, now, active)
	}
	r, err := s.q.FindAgentLock(ctx, tx, sqlc.FindAgentLockParams{ID: eventID(in.ID), AccountID: route.AccountID, Cutoff: eventTime(now.Add(-lockRetention))})
	if errors.Is(err, pgx.ErrNoRows) {
		return LockStatus{}, ErrNotFound
	}
	if err != nil {
		return LockStatus{}, err
	}
	if !ownsLock(r, in.Owner) {
		return LockStatus{}, ErrNotFound
	}
	switch in.Operation {
	case LockGet:
		return lockStatus(r, true), nil
	case LockRenew:
		end := r.ExpiresAt.Time.Add(time.Duration(in.TTL) * time.Second)
		if r.State != "held" || in.TTL < 1 || in.TTL > api.AgentLockMaxSeconds || end.After(r.GrantedAt.Time.Add(api.AgentLockMaxHoldSeconds*time.Second)) {
			return LockStatus{}, ErrLockConflict
		}
		r, err = s.q.ExtendAgentLock(ctx, tx, sqlc.ExtendAgentLockParams{ID: r.ID, ExpiresAt: eventTime(end)})
	case LockRelease:
		if r.State != "held" && r.State != "waiting" {
			return LockStatus{}, ErrLockConflict
		}
		r, err = s.q.ReleaseAgentLock(ctx, tx, sqlc.ReleaseAgentLockParams{ID: r.ID, AsOf: eventTime(now)})
		if err == nil {
			err = s.q.PromoteAgentLocks(ctx, tx, sqlc.PromoteAgentLocksParams{AccountID: route.AccountID, AsOf: eventTime(now)})
		}
	default:
		return LockStatus{}, ErrLockConflict
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return LockStatus{}, ErrLockConflict
	}
	return lockStatus(r, true), err
}

func (s *Store) namedLock(ctx context.Context, tx pgx.Tx, in LockRequest, route sqlc.AgentLockRoute, now time.Time, active int32) (LockStatus, error) {
	rows, err := s.q.ActiveAgentLocks(ctx, tx, sqlc.ActiveAgentLocksParams{AccountID: route.AccountID, OrgID: route.OrgID, Resource: in.Resource})
	if err != nil {
		return LockStatus{}, err
	}
	if in.Operation == LockGet {
		if len(rows) == 0 {
			return LockStatus{Resource: in.Resource, State: "free"}, nil
		}
		return lockStatus(rows[0], ownsLock(rows[0], in.Owner)), nil
	}
	if in.Operation != LockAcquire || in.TTL < 1 || in.TTL > api.AgentLockMaxSeconds || in.Wait < 0 || in.Wait > api.AgentLockMaxWaitSeconds {
		return LockStatus{}, ErrLockConflict
	}
	for _, row := range rows {
		if row.EndpointID == route.EndpointID && row.ThreadID == in.Owner.ThreadID {
			return LockStatus{Resource: in.Resource, State: "busy", Mine: ownsLock(row, in.Owner)}, nil
		}
	}
	if len(rows) > 0 && in.Wait == 0 {
		return LockStatus{Resource: in.Resource, State: "busy"}, nil
	}
	if active >= api.AgentLocksActivePerAccount {
		return LockStatus{}, &LimitError{Limit: "AgentLocksActivePerAccount", Max: api.AgentLocksActivePerAccount, Observed: int(active)}
	}
	o := in.Owner
	args := sqlc.AddAgentLockParams{AccountID: route.AccountID, OrgID: route.OrgID, AppID: route.AppID, AppSlug: route.AppSlug,
		EndpointID: route.EndpointID, ThreadID: o.ThreadID, ToolCallID: in.CallID, Resource: in.Resource,
		IssuedAt: eventTime(in.IssuedAt), IssuerOrg: o.IssuerOrg, IssuerAccount: o.IssuerAccount, IssuerRevision: o.IssuerRevision,
		TtlSeconds: in.TTL, State: "waiting", CreatedAt: eventTime(now), WaitUntil: eventTime(now.Add(time.Duration(in.Wait) * time.Second))}
	if len(rows) == 0 {
		args.State = "held"
		args.GrantedAt = eventTime(now)
		args.ExpiresAt = eventTime(now.Add(time.Duration(in.TTL) * time.Second))
	}
	row, err := s.q.AddAgentLock(ctx, tx, args)
	return lockStatus(row, true), err
}

func (s *Store) RegisterLock(ctx context.Context, id string) error {
	return s.q.RegisterAgentLock(ctx, s.pool, eventID(id))
}

type LockEvent struct {
	Owner    EventOwner
	CallID   string
	IssuedAt time.Time
	Status   LockStatus
}

func (s *Store) ClaimLockEvents(ctx context.Context, limit int32) ([]LockEvent, error) {
	accounts, err := s.q.DueAgentLockAccounts(ctx, s.pool, limit)
	if err != nil {
		return nil, err
	}
	for _, account := range accounts {
		if err = s.withLocks(ctx, account.String(), nil); err != nil {
			return nil, err
		}
	}
	// Keep call receipts throughout the longest possible wait, lease and terminal history.
	if err = s.q.SweepAgentLocks(ctx, s.pool, sqlc.SweepAgentLocksParams{Retention: api.AgentLockRetentionSeconds,
		CallRetention: api.AgentLockMaxWaitSeconds + api.AgentLockMaxHoldSeconds + api.AgentLockRetentionSeconds}); err != nil {
		return nil, err
	}
	rows, err := s.q.ClaimAgentLockEvents(ctx, s.pool, sqlc.ClaimAgentLockEventsParams{MaxRows: limit, Retention: api.AgentLockRetentionSeconds})
	if err != nil {
		return nil, err
	}
	out := make([]LockEvent, 0, len(rows))
	for _, r := range rows {
		status := lockStatus(r, true)
		// Retries deliver the original grant, even if the lease has since been renewed.
		if status.State == "held" {
			status.ExpiresAt = status.GrantedAt.Add(time.Duration(r.TtlSeconds) * time.Second)
		}
		out = append(out, LockEvent{Owner: lockOwner(r), CallID: r.ToolCallID, IssuedAt: r.IssuedAt.Time.UTC(), Status: status})
	}
	return out, nil
}

func (s *Store) LockEventCurrent(ctx context.Context, status LockStatus) (bool, error) {
	return s.q.AgentLockEventCurrent(ctx, s.pool, sqlc.AgentLockEventCurrentParams{ID: eventID(status.ID), State: status.State})
}

func (s *Store) AckLockEvent(ctx context.Context, status LockStatus) error {
	return s.q.AckAgentLockEvent(ctx, s.pool, sqlc.AckAgentLockEventParams{ID: eventID(status.ID), State: status.State})
}
