package managedpg

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var errWorkloadPostgresMajorChanged = errors.New("PostgreSQL major changed between workload databases")

func (w *MigrationRehearsalWorker) executeWorkloads(ctx context.Context, r *rehearsalRun) error {
	var testedMajor int16
	for index, workload := range r.plan.TrafficWorkloads {
		if index > 0 {
			if err := w.rotateWorkloadDatabase(ctx, r, workload.Name); err != nil {
				return err
			}
		}
		r.plan.Traffic = workload.Plan
		err := w.executeCase(ctx, r, testedMajor)
		r.workloadTraffic[index].TrafficEvidence = workload.Plan.RetainEvidence(r.traffic)
		if err != nil || r.BaseSmoke != nil && r.BaseSmoke.Status == "failed" ||
			r.HeadSmoke != nil && r.HeadSmoke.Status == "failed" {
			return err
		}
		testedMajor = r.TestedPostgresMajor
	}
	return nil
}

func (w *MigrationRehearsalWorker) rotateWorkloadDatabase(ctx context.Context, r *rehearsalRun, name string) error {
	// Keep the old reservation journaled until deletion is confirmed. Only
	// then replace its ID, before any provider call for the next case. The
	// regular sweeper can recover either active reservation after a crash.
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		deleted, err := w.Databases.DeleteMigrationRehearsalDatabase(ctx, r.account, r.DatabaseID)
		if err != nil && !errors.Is(err, managedpostgres.ErrUnavailable) && !errors.Is(err, managedpostgres.ErrConflict) {
			return err
		}
		if deleted {
			break
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
	next := uuid.NewSHA1(uuid.NameSpaceOID, []byte("postgres-migration-workload:"+r.DatabaseID+":"+name)).String()
	count, err := w.Store.q.RotatePostgresMigrationRehearsalDatabase(ctx, w.Store.pool, sqlc.RotatePostgresMigrationRehearsalDatabaseParams{
		AppID: rehearsalUUID(r.AppID), RunID: rehearsalUUID(r.RunID),
		PreviousDatabaseID: rehearsalUUID(r.DatabaseID), NextDatabaseID: rehearsalUUID(next),
	})
	if err != nil {
		return err
	}
	if count != 1 {
		return ErrMigrationRehearsalConflict
	}
	r.DatabaseID, r.Step, r.BaseSmoke, r.HeadSmoke = next, "provisioning", nil, nil
	return nil
}

func (r *rehearsalRun) initializeWorkloadEvidence() {
	for _, workload := range r.plan.TrafficWorkloads {
		r.workloadTraffic = append(r.workloadTraffic, storedMigrationTrafficWorkload{
			Name: workload.Name, TrafficEvidence: workload.Plan.RetainEvidence(nil),
		})
	}
}

type storedMigrationTrafficWorkload struct {
	Name string `json:"name"`
	postgresrehearsal.TrafficEvidence
}
