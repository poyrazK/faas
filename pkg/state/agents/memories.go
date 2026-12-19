package agents

// ADR-20261214191500. Namespace membership comes from the live app route.
// The account transaction serializes version checks, quotas and mutation receipts.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

const (
	Remember     = "remember"
	Recall       = "recall"
	Forget       = "forget"
	ListMemories = "list_memories"
	SearchMemory = "search_memory"
)

var (
	ErrMemoryConflict = errors.New("memory version conflict or reused call ID")
	ErrMemoryValue    = errors.New("invalid or oversized JSON memory value")
	ErrMemoryProject  = errors.New("the calling app has no available project")
)

type MemoryRequest struct {
	Owner                                          EventOwner
	IssuedAt                                       time.Time
	CallID                                         string
	ProviderCallID                                 *string
	Operation, Scope, Key, After, Query, IfVersion string
	Value                                          json.RawMessage
	TTLSeconds                                     int32
}

type Memory struct {
	Scope     string          `json:"scope"`
	Key       string          `json:"key"`
	Version   string          `json:"version"`
	Value     json.RawMessage `json:"value,omitempty"`
	UpdatedAt time.Time       `json:"updated_at"`
	ExpiresAt *time.Time      `json:"expires_at,omitempty"`
	Forgotten bool            `json:"forgotten,omitempty"`
}

func (s *Store) memoryNamespace(ctx context.Context, tx pgx.Tx, in MemoryRequest) (sqlc.ReadAgentMemoriesParams, error) {
	o := in.Owner
	p := sqlc.ReadAgentMemoriesParams{Scope: in.Scope, ExactKey: in.Key, AfterKey: in.After, Term: in.Query, PageSize: api.AgentMemoryPageSize + 1}
	r, err := s.q.AgentLockRoute(ctx, tx, sqlc.AgentLockRouteParams{EndpointID: eventID(o.EndpointID), AccountID: eventID(o.AccountID),
		ThreadID: o.ThreadID, IssuedAt: eventTime(in.IssuedAt)})
	if errors.Is(err, pgx.ErrNoRows) {
		return p, ErrNotFound
	}
	if err != nil {
		return p, err
	}
	p.AccountID, p.OrgID = r.AccountID, r.OrgID
	switch in.Scope {
	case "thread":
		p.AppID, p.EndpointID, p.ThreadID = r.AppID, r.EndpointID, o.ThreadID
	case "agent":
		p.AppID = r.AppID
	case "project":
		p.ProjectID, err = s.q.AgentMemoryProject(ctx, tx, sqlc.AgentMemoryProjectParams{ID: r.AppID, AccountID: r.AccountID, OrgID: r.OrgID})
		if errors.Is(err, pgx.ErrNoRows) {
			return p, ErrMemoryProject
		}
		if err != nil {
			return p, err
		}
	default:
		return p, ErrNotFound
	}
	p.AsOf, err = s.q.AgentLockTime(ctx, tx)
	return p, err
}

func (s *Store) AgentMemory(ctx context.Context, in MemoryRequest) ([]Memory, error) {
	switch in.Operation {
	case Remember, Forget:
		if in.Key == "" || in.Query != "" || in.After != "" {
			return nil, ErrMemoryConflict
		}
		var receipt Memory
		err := s.locked(ctx, in.Owner.AccountID, func(tx pgx.Tx) error {
			p, err := s.memoryNamespace(ctx, tx, in)
			if err != nil {
				return err
			}
			receipt, err = s.mutateMemory(ctx, tx, in, p)
			return err
		})
		if err != nil {
			return nil, err
		}
		return []Memory{receipt}, nil
	case Recall:
		if in.Key == "" {
			return nil, ErrNotFound
		}
	case ListMemories, SearchMemory:
	default:
		return nil, ErrNotFound
	}
	return s.readMemories(ctx, in)
}

// Readers do not take the account-wide write and run admission lock.
func (s *Store) readMemories(ctx context.Context, in MemoryRequest) ([]Memory, error) {
	out := []Memory{}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.memoryNamespace(ctx, tx, in)
		if err != nil {
			return err
		}
		rows, err := s.q.ReadAgentMemories(ctx, tx, p)
		if err != nil {
			return err
		}
		if in.Operation == Recall && len(rows) == 0 {
			return ErrNotFound
		}
		for _, r := range rows {
			m := Memory{Key: r.MemoryKey, Scope: p.Scope, Version: r.Version.String(), UpdatedAt: r.UpdatedAt.Time.UTC()}
			if r.ExpiresAt.Valid {
				expires := r.ExpiresAt.Time.UTC()
				m.ExpiresAt = &expires
			}
			if in.Operation != ListMemories {
				m.Value = r.Value
			}
			out = append(out, m)
		}
		return nil
	})
	return out, err
}

// Retries may use a newly signed grant. The scope, route, issuer and input
// still have to match. A receipt never includes the memory value.
func (s *Store) mutateMemory(ctx context.Context, tx pgx.Tx, in MemoryRequest, p sqlc.ReadAgentMemoriesParams) (Memory, error) {
	var receipt Memory
	in.IssuedAt = time.Time{}
	in.Owner.RevokedBefore = time.Time{}
	raw, err := json.Marshal([]any{in, p.OrgID, p.AppID, p.ProjectID})
	if err != nil {
		return receipt, ErrMemoryValue
	}
	hash := sha256.Sum256(raw)
	key := sqlc.AgentMemoryCallParams{AccountID: p.AccountID, EndpointID: eventID(in.Owner.EndpointID), ThreadID: in.Owner.ThreadID, ToolCallID: in.CallID}
	saved, err := s.q.AgentMemoryCall(ctx, tx, key)
	if err == nil {
		if !bytes.Equal(saved.RequestHash, hash[:]) {
			return receipt, ErrMemoryConflict
		}
		err = json.Unmarshal(saved.Receipt, &receipt)
		return receipt, err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return receipt, err
	}
	receipt, err = s.applyMemory(ctx, tx, in, p)
	if err != nil {
		return receipt, err
	}
	body, err := json.Marshal(receipt)
	if err != nil {
		return receipt, err
	}
	return receipt, s.q.SaveAgentMemoryCall(ctx, tx, sqlc.SaveAgentMemoryCallParams{
		AccountID: key.AccountID, EndpointID: key.EndpointID, ThreadID: key.ThreadID, ToolCallID: key.ToolCallID,
		RequestHash: hash[:], Receipt: body, CreatedAt: p.AsOf})
}

func (s *Store) applyMemory(ctx context.Context, tx pgx.Tx, in MemoryRequest, p sqlc.ReadAgentMemoriesParams) (Memory, error) {
	m := Memory{Key: in.Key, Scope: in.Scope, UpdatedAt: p.AsOf.Time.UTC()}
	rows, err := s.q.ReadAgentMemories(ctx, tx, p)
	if err != nil {
		return m, err
	}
	if len(rows) == 0 {
		if in.IfVersion != "" || in.Operation == Forget {
			return m, ErrMemoryConflict
		}
	} else if rows[0].Version.String() != in.IfVersion {
		return m, ErrMemoryConflict
	}
	counts, err := s.q.AgentMemoryCounts(ctx, tx, sqlc.AgentMemoryCountsParams{AccountID: p.AccountID, AsOf: p.AsOf, Since: eventTime(m.UpdatedAt.Add(-24 * time.Hour))})
	if err != nil {
		return m, err
	}
	if counts.Calls >= api.AgentMemoryWritesPerDay {
		return m, &LimitError{Limit: "AgentMemoryWritesPerDay", Max: api.AgentMemoryWritesPerDay, Observed: int(counts.Calls) + 1}
	}
	if in.Operation == Forget {
		n, err := s.q.ForgetAgentMemory(ctx, tx, sqlc.ForgetAgentMemoryParams{AccountID: p.AccountID, Version: rows[0].Version})
		if err != nil {
			return m, err
		}
		if n != 1 {
			return m, ErrMemoryConflict
		}
		m.Version, m.Forgotten = in.IfVersion, true
		return m, nil
	}
	if len(rows) == 0 && counts.Entries >= api.AgentMemoriesPerAccount {
		return m, &LimitError{Limit: "AgentMemoriesPerAccount", Max: api.AgentMemoriesPerAccount, Observed: int(counts.Entries) + 1}
	}
	return s.saveMemory(ctx, tx, in, p, m)
}

func (s *Store) saveMemory(ctx context.Context, tx pgx.Tx, in MemoryRequest, p sqlc.ReadAgentMemoriesParams, m Memory) (Memory, error) {
	args := sqlc.SaveAgentMemoryParams{AccountID: p.AccountID, OrgID: p.OrgID, Scope: p.Scope, AppID: p.AppID,
		EndpointID: p.EndpointID, ThreadID: p.ThreadID, ProjectID: p.ProjectID, MemoryKey: in.Key, Value: in.Value, UpdatedAt: p.AsOf}
	if in.TTLSeconds > 0 {
		expires := m.UpdatedAt.Add(time.Duration(in.TTLSeconds) * time.Second)
		args.ExpiresAt = eventTime(expires)
		m.ExpiresAt = &expires
	}
	row, err := s.q.SaveAgentMemory(ctx, tx, args)
	if err != nil {
		var dbErr *pgconn.PgError
		if errors.As(err, &dbErr) && (dbErr.Code == "22P02" || dbErr.Code == "22P05" || dbErr.Code == "22003" || dbErr.Code == "23514") {
			return m, ErrMemoryValue
		}
		return m, err
	}
	// jsonb expands exponents. Bound the normalized response as well as input.
	value, err := json.Marshal(json.RawMessage(row.Value))
	if err != nil || len(value) > api.AgentMemoryValueBytes {
		return m, ErrMemoryValue
	}
	m.Version = row.Version.String()
	return m, nil
}

func (s *Store) SweepAgentMemories(ctx context.Context) error {
	if err := s.q.SweepExpiredAgentMemories(ctx, s.pool); err != nil {
		return err
	}
	now, err := s.q.AgentLockTime(ctx, s.pool)
	if err != nil {
		return err
	}
	return s.q.SweepAgentMemoryCalls(ctx, s.pool, eventTime(now.Time.Add(-api.AgentMemoryReplaySeconds*time.Second)))
}
