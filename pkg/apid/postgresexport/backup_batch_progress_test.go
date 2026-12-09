package postgresexport

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestEstimateBackupBatchRemaining(t *testing.T) {
	const active = "51942b2f-7d08-4d07-ac6e-b973fe20dfae"
	at := time.Unix(1000, 0).UTC()
	child := sqlc.ReadNativePostgresBackupBatchTimingsRow{
		DatabaseID:       scheduleUUID(active),
		ChildCreatedAt:   pgtype.Timestamptz{Time: at.Add(-90 * time.Second), Valid: true},
		ChildDeliveredAt: pgtype.Timestamptz{Time: at.Add(-30 * time.Second), Valid: true},
		DurationSeconds:  []float64{60, 100, 120},
	}
	pending := sqlc.ReadNativePostgresBackupBatchTimingsRow{DurationSeconds: []float64{20, 60, 90}}
	p := api.ProjectEnvironmentBackupBatchProgress{EvaluatedAt: at, ActiveDatabaseID: active, EstimateStatus: "unknown"}

	for _, tc := range []struct {
		phase string
		low   int64
		high  int64
	}{
		{phase: "exporting", low: 20, high: 120},
		{phase: "cleaning_up", low: 50, high: 180},
	} {
		p.ActivePhase = tc.phase
		got := estimateBackupBatchRemaining(p, []sqlc.ReadNativePostgresBackupBatchTimingsRow{child, pending})
		if got.EstimateStatus != "estimated" || got.RemainingMinSeconds == nil || *got.RemainingMinSeconds != tc.low ||
			got.RemainingMaxSeconds == nil || *got.RemainingMaxSeconds != tc.high {
			t.Fatalf("%s progress: %+v", tc.phase, got)
		}
	}
	p.EvaluatedAt = at.Add(2 * time.Minute)
	got := estimateBackupBatchRemaining(p, []sqlc.ReadNativePostgresBackupBatchTimingsRow{child, pending})
	if got.EstimateStatus != "unknown" || got.EstimateReason != "elapsed_exceeds_history" || got.RemainingMaxSeconds != nil {
		t.Fatalf("overdue progress: %+v", got)
	}
}
