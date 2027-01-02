package state

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// SandboxRefusal is a destination the account's sandbox sessions were not
// allowed to reach.
type SandboxRefusal struct {
	Host      string
	Port      int
	Reason    string
	Refusals  int64
	Sandboxes int64
}

// SandboxRefusalStore reads the refusals behind a sandbox_refused_connections
// alert rule (ADR-20270101090000 §5). It is optional: the evaluator degrades
// a rule on a store without it.
type SandboxRefusalStore interface {
	// CountSandboxRefusals counts the connections the account's sessions
	// were not allowed to make since since.
	CountSandboxRefusals(ctx context.Context, accountID string, since time.Time) (int64, error)
	// ListSandboxRefusals lists up to limit destinations, most refused first.
	ListSandboxRefusals(ctx context.Context, accountID string, since time.Time, limit int) ([]SandboxRefusal, error)
}

// CountSandboxRefusals runs the sqlc CountAccountSandboxRefusals query.
func (s *PgStore) CountSandboxRefusals(ctx context.Context, accountID string, since time.Time) (int64, error) {
	n, err := sqlc.New().CountAccountSandboxRefusals(ctx, s.pool, sqlc.CountAccountSandboxRefusalsParams{
		AccountID: accountID, Since: pgtype.Timestamptz{Time: since, Valid: true}, Reasons: api.SandboxRefusalAlertReasons})
	if err != nil {
		return 0, fmt.Errorf("state: count sandbox refusals: %w", err)
	}
	return n, nil
}

// ListSandboxRefusals runs the sqlc ListAccountSandboxRefusals query.
func (s *PgStore) ListSandboxRefusals(ctx context.Context, accountID string, since time.Time, limit int) ([]SandboxRefusal, error) {
	rows, err := sqlc.New().ListAccountSandboxRefusals(ctx, s.pool, sqlc.ListAccountSandboxRefusalsParams{
		AccountID: accountID, Since: pgtype.Timestamptz{Time: since, Valid: true}, Reasons: api.SandboxRefusalAlertReasons,
		RowLimit: int32(limit)}) //nolint:gosec // G115: a small constant.
	if err != nil {
		return nil, fmt.Errorf("state: list sandbox refusals: %w", err)
	}
	out := make([]SandboxRefusal, 0, len(rows))
	for _, r := range rows {
		out = append(out, SandboxRefusal{Host: r.Host, Port: int(r.Port), Reason: r.Reason, Refusals: r.Refusals, Sandboxes: r.Sandboxes})
	}
	return out, nil
}
