//go:build !no_pg

// adr: 590
package state_test

import (
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// prod 2026-12-23: a project that ever had a full environment clone could not
// be deleted. Its stage was gone, but the clone's configuration ownership
// receipt restricts the delete, so every attempt answered a retryable 503.
func TestPgProjectDeleteAfterAFullClone(t *testing.T) {
	for _, tc := range []struct {
		name, status string
		evidence     bool
		want         error
	}{
		{name: "ready clone", status: "ready"},
		{name: "unfinished clone", status: "copying", want: state.ErrConflict},
		{name: "retained data records", status: "ready", evidence: true, want: state.ErrProjectCloneRecordsRetained},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, pool, lease, _ := configurationOwnershipFixture(t)
			ctx, op := t.Context(), lease.Operation
			limits, _ := api.LimitsFor(api.PlanPro)
			if _, err := s.MaterializeProjectEnvironmentCloneForLease(ctx, lease, nil, 0, limits, nil); err != nil {
				t.Fatal(err)
			}
			if err := s.DeleteProjectIfNoStages(ctx, op.AccountID, op.ProjectID); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("delete with the stage present = %v, want a conflict", err)
			}
			if _, err := pool.Exec(ctx, "DELETE FROM project_environments WHERE project_id=$1 AND slug='stage'", op.ProjectID); err != nil {
				t.Fatal(err)
			}
			if _, err := pool.Exec(ctx, "UPDATE project_environment_clone_operations SET status=$2 WHERE id=$1", op.ID, tc.status); err != nil {
				t.Fatal(err)
			}
			if tc.evidence {
				if _, err := pool.Exec(ctx, `INSERT INTO project_environment_clone_postgres_secret_withdrawals
					(operation_id, ownership_sha256, publication_plan_sha256, publication_withdrawn_at, manifest, manifest_sha256)
					VALUES ($1, repeat('a',64), repeat('b',64), now()-interval '1 minute', '{}', repeat('c',64))`, op.ID); err != nil {
					t.Fatal(err)
				}
			}
			err := s.DeleteProjectIfNoStages(ctx, op.AccountID, op.ProjectID)
			if !errors.Is(err, tc.want) || tc.want == nil && err != nil {
				t.Fatalf("delete = %v, want %v", err, tc.want)
			}
			var receipts int
			if err := pool.QueryRow(ctx, "SELECT count(*) FROM project_environment_clone_configuration_ownership WHERE operation_id=$1", op.ID).Scan(&receipts); err != nil {
				t.Fatal(err)
			}
			if want := map[bool]int{true: 0, false: 1}[tc.want == nil]; receipts != want {
				t.Fatalf("ownership receipts = %d, want %d", receipts, want)
			}
		})
	}
}
