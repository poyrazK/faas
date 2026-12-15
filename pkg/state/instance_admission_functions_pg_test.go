//go:build !no_pg

// adr: 20261101160231, 20261109172421 — instance CPU and guest vCPU bookings.
package state

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/db/pgtest"
)

type countingBookingTx struct {
	pgx.Tx
	execs int
}

func (tx *countingBookingTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tx.execs++
	return tx.Tx.Exec(ctx, sql, args...)
}

func TestSetInstanceBookingsPostgres(t *testing.T) {
	conn, err := pgtest.Open(t).Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()

	// Read the settings as capture_instance_capacity does. Pin the connection
	// so a setting that outlives its transaction cannot hide in the pool.
	check := func(t *testing.T, wantCPU, wantVCPU string) {
		t.Helper()
		var cpu, vcpu string
		err := conn.QueryRow(t.Context(), `SELECT
			coalesce(current_setting('faas.instance_booked_cpu_millicores', true), ''),
			coalesce(current_setting('faas.instance_booked_vcpu', true), '')`).Scan(&cpu, &vcpu)
		if err != nil {
			t.Fatal(err)
		}
		if cpu != wantCPU || vcpu != wantVCPU {
			t.Fatalf("bookings = (%q, %q), want (%q, %q)", cpu, vcpu, wantCPU, wantVCPU)
		}
	}
	for _, tc := range []struct {
		name              string
		cpu, vcpu, execs  int
		wantCPU, wantVCPU string
		rollback          bool
	}{
		{"both commit", 375, 3, 1, "375", "3", false},
		{"both rollback", 250, 2, 1, "250", "2", true},
		{"cpu only", 125, -1, 1, "125", "", false},
		{"vcpu only", 0, 2, 1, "", "2", false},
		{"neither", -1, 0, 0, "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			tx, err := conn.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			counted := &countingBookingTx{Tx: tx}
			if err := setInstanceBookings(ctx, counted, tc.cpu, tc.vcpu); err != nil {
				t.Fatal(err)
			}
			if counted.execs != tc.execs {
				t.Errorf("booking statements = %d, want %d", counted.execs, tc.execs)
			}
			check(t, tc.wantCPU, tc.wantVCPU)
			if tc.rollback {
				err = tx.Rollback(ctx)
			} else {
				err = tx.Commit(ctx)
			}
			if err != nil {
				t.Fatal(err)
			}
			check(t, "", "")
		})
	}
}
