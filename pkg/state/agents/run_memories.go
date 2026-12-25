package agents

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// What an agent's runs remember, per tenant (ADR-20261224201500). outboundd
// writes facts after a run; the account's people decide, edit and delete
// them here.

// ErrMemoryExists means the agent already has that fact for the tenant.
var ErrMemoryExists = errors.New("agents: the agent already remembers this")

// RunMemory is one remembered fact. TenantID is empty for the account's own
// runs.
type RunMemory struct {
	ID          string
	TenantID    string
	Text        string
	State       string
	SourceRunID string
	Replaces    string
	DecidedBy   string
	CreatedAt   time.Time
	ConfirmedAt time.Time
	ExpiresAt   time.Time
}

// Cursor continues a list after m, also once m is deleted: rejecting a fact
// deletes it.
func (m RunMemory) Cursor() string {
	return strconv.FormatInt(m.CreatedAt.UnixMicro(), 10) + "_" + m.ID
}

func memoryCursor(cursor string) (at pgtype.Timestamptz, id pgtype.Text, ok bool) {
	if cursor == "" {
		return at, id, true
	}
	micros, rest, _ := strings.Cut(cursor, "_")
	n, err := strconv.ParseInt(micros, 10, 64)
	if err != nil || !isUUID(rest) {
		return at, id, false
	}
	return pgtype.Timestamptz{Time: time.UnixMicro(n), Valid: true}, optText(rest), true
}

// MemoryTenant picks facts by tenant. The zero value is every tenant; ID ""
// with Set is the account's own runs.
type MemoryTenant struct {
	Set bool
	ID  string
}

func (t MemoryTenant) id() pgtype.Text { return optText(t.ID) }

// RunMemoryFilter pages an agent's facts, newest first. After is the Cursor
// of the last fact seen.
type RunMemoryFilter struct {
	Tenant MemoryTenant
	State  string
	After  string
	Limit  int
}

// RunMemoryChange is a person's change to a fact: new text, acceptance, or
// both.
type RunMemoryChange struct {
	Text   string
	Accept bool
	By     string
}

// RunMemories lists what the agent remembers.
func (s *Store) RunMemories(ctx context.Context, accountID, agent string, f RunMemoryFilter) ([]RunMemory, error) {
	createdAt, id, ok := memoryCursor(f.After)
	if !ok || (f.Tenant.ID != "" && !isUUID(f.Tenant.ID)) {
		return nil, ErrNotFound
	}
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListAgentRunMemories(ctx, s.pool, sqlc.ListAgentRunMemoriesParams{AccountID: accountID, AgentID: a.ID, State: f.State,
		ByTenant: f.Tenant.Set, TenantID: f.Tenant.id(), BeforeCreatedAt: createdAt, BeforeID: id, MaxRows: int32(f.Limit)})
	if err != nil {
		return nil, fmt.Errorf("list agent memories: %w", err)
	}
	out := make([]RunMemory, 0, len(rows))
	for _, row := range rows {
		out = append(out, runMemoryFrom(sqlc.LockAgentRunMemoryRow(row)))
	}
	return out, nil
}

// ChangeRunMemory applies a person's change. Accepting a fact that replaces
// another deletes the other one.
func (s *Store) ChangeRunMemory(ctx context.Context, accountID, agent, id string, change RunMemoryChange) (out RunMemory, err error) {
	if !isUUID(id) {
		return RunMemory{}, ErrNotFound
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		a, err := s.activeAgent(ctx, tx, accountID, agent)
		if err != nil {
			return err
		}
		row, err := s.q.LockAgentRunMemory(ctx, tx, sqlc.LockAgentRunMemoryParams{ID: id, AccountID: accountID, AgentID: a.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("read agent memory: %w", err)
		}
		params := sqlc.DecideAgentRunMemoryParams{ID: id, Body: row.Body, State: row.State, DecidedBy: change.By,
			Replaces: optText(row.Replaces), KeepDays: api.AgentMemoryUnconfirmedDays}
		if change.Text != "" {
			params.Body = change.Text
		}
		if change.Accept && row.State == api.AgentMemoryPending {
			params.State, params.Replaces = api.AgentMemoryActive, optText("")
			if row.Replaces != "" {
				if _, err := s.q.DeleteAgentRunMemory(ctx, tx, sqlc.DeleteAgentRunMemoryParams{ID: row.Replaces, AccountID: accountID, AgentID: a.ID}); err != nil {
					return fmt.Errorf("delete the replaced memory: %w", err)
				}
			}
		}
		changed, err := s.q.DecideAgentRunMemory(ctx, tx, params)
		if isUniqueViolation(err) {
			return ErrMemoryExists
		}
		if err != nil {
			return fmt.Errorf("change agent memory: %w", err)
		}
		out = runMemoryFrom(sqlc.LockAgentRunMemoryRow(changed))
		return nil
	})
	return out, err
}

// DeleteRunMemory forgets one fact, which is also how a pending one is
// rejected.
func (s *Store) DeleteRunMemory(ctx context.Context, accountID, agent, id string) error {
	if !isUUID(id) {
		return ErrNotFound
	}
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return err
	}
	n, err := s.q.DeleteAgentRunMemory(ctx, s.pool, sqlc.DeleteAgentRunMemoryParams{ID: id, AccountID: accountID, AgentID: a.ID})
	if err != nil {
		return fmt.Errorf("delete agent memory: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteRunMemories forgets everything the agent remembers for tenant.
func (s *Store) DeleteRunMemories(ctx context.Context, accountID, agent string, tenant MemoryTenant) (int64, error) {
	if tenant.ID != "" && !isUUID(tenant.ID) {
		return 0, ErrNotFound
	}
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return 0, err
	}
	var n int64
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err = s.forget(ctx, tx, accountID, a.ID, tenant)
		return err
	})
	return n, err
}

// forget drops the waiting jobs first: a worker about to store facts from
// before finds its job gone, and one already storing them is waited for.

func (s *Store) forget(ctx context.Context, db sqlc.DBTX, accountID, agentID string, tenant MemoryTenant) (int64, error) {
	if err := s.q.DropAgentRunMemoryJobs(ctx, db, sqlc.DropAgentRunMemoryJobsParams{AccountID: accountID, AgentID: agentID,
		ByTenant: tenant.Set, TenantID: tenant.id()}); err != nil {
		return 0, fmt.Errorf("drop agent memory jobs: %w", err)
	}
	n, err := s.q.DeleteAgentRunMemories(ctx, db, sqlc.DeleteAgentRunMemoriesParams{AccountID: accountID, AgentID: agentID,
		ByTenant: tenant.Set, TenantID: tenant.id()})
	if err != nil {
		return 0, fmt.Errorf("delete agent memories: %w", err)
	}
	return n, nil
}

// recentRunMemories are the facts a starting run is told, most recently
// confirmed first, up to api.AgentMemorySummaryMaxBytes.
func (s *Store) recentRunMemories(ctx context.Context, db sqlc.DBTX, runID string) ([]string, error) {
	rows, err := s.q.RecentAgentRunMemories(ctx, db, sqlc.RecentAgentRunMemoriesParams{RunID: runID, MaxRows: api.AgentMemorySummaryMaxFacts})
	if err != nil {
		return nil, fmt.Errorf("read recent agent memories: %w", err)
	}
	room := api.AgentMemorySummaryMaxBytes
	var out []string
	for _, body := range rows {
		if room -= len(body); room < 0 {
			break
		}
		out = append(out, body)
	}
	return out, nil
}

func runMemoryFrom(r sqlc.LockAgentRunMemoryRow) RunMemory {
	return RunMemory{ID: r.ID, TenantID: r.TenantID, Text: r.Body, State: r.State, SourceRunID: r.SourceRunID, Replaces: r.Replaces,
		DecidedBy: r.DecidedBy, CreatedAt: r.CreatedAt.Time, ConfirmedAt: r.ConfirmedAt.Time, ExpiresAt: r.ExpiresAt.Time}
}
