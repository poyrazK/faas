//go:build !no_pg

// adr: 20261027220445
package state_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/state"
)

// Both admission paths check the node's vCPU and CPU budgets the same way.
func TestNodeComputeReservationPostgres(t *testing.T) {
	store, pool := lifecycleCompletionPGStore(t)
	if !state.AdmissionFunctionsUsable(t.Context(), store) {
		t.Fatal("migrated database lacks the admission functions")
	}
	check := func(t *testing.T, s *state.PgStore) {
		checkNodeComputeReservation(t, s)
		t.Run("joint booking", func(t *testing.T) {
			// Use values distinct from the app and size defaults so dropping
			// either setting before the insert cannot pass unnoticed.
			f := newComputeNodeFixture(t, s, "vcpu", 8, 8)
			if err := f.admitBookings(t, state.NodeCompute{CPUMillicores: 250, VCPU: 2}, 250, 2); err != nil {
				t.Fatal(err)
			}
			var cpu, vcpu int
			if err := pool.QueryRow(t.Context(), `SELECT booked_cpu_millicores, booked_vcpu
				FROM instances WHERE app_id = $1 AND node_id = $2`, f.app, f.node.ID).Scan(&cpu, &vcpu); err != nil {
				t.Fatal(err)
			}
			if cpu != 250 || vcpu != 2 {
				t.Fatalf("stored bookings = (%d, %d), want (250, 2)", cpu, vcpu)
			}
		})
	}
	t.Run("function", func(t *testing.T) { check(t, store) })
	t.Run("statements", func(t *testing.T) { check(t, state.StatementAdmissionStore(store)) })
}
