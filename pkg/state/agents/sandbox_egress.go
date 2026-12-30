package agents

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ADR-20261214155209 amendment 5: a sandbox session VM's transmitted bytes
// count as its account's egress. schedd records the VM's counters
// (RecordSandboxEgress); apid meters them (MeterSandboxEgress).

// SandboxEgressReading is one reading of a session VM's cumulative transmit
// counters on a node. InternalTxBytes is the part of TxBytes sent to
// Gregale's own addresses, which is not egress.
type SandboxEgressReading struct {
	SandboxID       string
	NodeID          string
	TxBytes         int64
	InternalTxBytes int64
	ObservedAt      time.Time
}

// RecordSandboxEgress records one reading. It reports false when nothing
// was recorded: the session does not exist, or a newer reading is stored.
func (s *Store) RecordSandboxEgress(ctx context.Context, r SandboxEgressReading) (bool, error) {
	if !isUUID(r.SandboxID) || r.TxBytes < 0 {
		return false, nil
	}
	n, err := s.q.RecordSandboxSessionEgress(ctx, s.pool, sqlc.RecordSandboxSessionEgressParams{
		SandboxID: r.SandboxID, NodeID: r.NodeID, TxBytes: r.TxBytes, InternalTxBytes: max(r.InternalTxBytes, 0), ObservedAt: pgTime(r.ObservedAt),
	})
	if err != nil {
		return false, fmt.Errorf("record sandbox session egress: %w", err)
	}
	return n > 0, nil
}

// SandboxEgressMetered is one metering pass: the sessions whose cursor
// moved and the bytes metered.
type SandboxEgressMetered struct {
	Sessions     int64
	MeteredBytes int64
}

// MeterSandboxEgress meters up to batch sessions' transmitted bytes not yet
// metered, under mode: live adds them to usage_minutes rows of meter_kind
// 'sandbox'; off and shadow only move the cursor. Only one caller meters at
// a time; another returns zero.
func (s *Store) MeterSandboxEgress(ctx context.Context, mode api.SandboxRunningBillingMode, batch int) (SandboxEgressMetered, error) {
	if !mode.Valid() {
		return SandboxEgressMetered{}, fmt.Errorf("meter sandbox egress: mode %q", mode)
	}
	var out SandboxEgressMetered
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		locked, err := s.q.TryLockSandboxRunningBilling(ctx, tx)
		if err != nil || !locked {
			return err
		}
		row, err := s.q.MeterSandboxSessionEgress(ctx, tx, sqlc.MeterSandboxSessionEgressParams{Batch: int32(batch), Mode: string(mode)})
		if err != nil {
			return err
		}
		out = SandboxEgressMetered{Sessions: row.Sessions, MeteredBytes: row.MeteredBytes}
		return nil
	})
	if err != nil {
		return SandboxEgressMetered{}, fmt.Errorf("meter sandbox egress: %w", err)
	}
	return out, nil
}
