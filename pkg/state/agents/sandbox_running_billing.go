package agents

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxRunningMetered is what one billing pass metered.
type SandboxRunningMetered struct {
	Sessions    int64
	MeteredMBMs int64
}

// MeterSandboxRunningUse meters up to batch sessions' billable use not yet
// metered under mode (ADR-20261214155209 amendment 1): off only advances
// each session's cursor, shadow records it as would-have-been-billed, live
// writes usage_minutes rows of meter_kind 'sandbox' scaled by
// api.AgentUsedRAMConversion. Only one caller meters at a time; another
// returns zero.
func (s *Store) MeterSandboxRunningUse(ctx context.Context, mode api.SandboxRunningBillingMode, batch int) (SandboxRunningMetered, error) {
	if !mode.Valid() {
		return SandboxRunningMetered{}, fmt.Errorf("meter sandbox running use: mode %q", mode)
	}
	var out SandboxRunningMetered
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := s.q.TryLockSandboxRunningBilling(ctx, tx)
		if err != nil || !locked {
			return err
		}
		row, err := s.q.MeterSandboxRunningUse(ctx, tx, sqlc.MeterSandboxRunningUseParams{
			Batch: int32(batch), Mode: string(mode), Conversion: api.AgentUsedRAMConversion,
		})
		if err != nil {
			return err
		}
		out = SandboxRunningMetered{Sessions: row.Sessions, MeteredMBMs: row.MeteredMbMs}
		return nil
	})
	if err != nil {
		return SandboxRunningMetered{}, fmt.Errorf("meter sandbox running use: %w", err)
	}
	return out, nil
}
