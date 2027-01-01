// adr: 1027 — per-database idle timeouts and compute runs (amendment
// 2026-12-30).
package dbsched

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestParkIdleUsesTheDatabasesOwnTimeout(t *testing.T) {
	s, store, _ := newTestScheduler(t, 4096) // IdleTimeout: one minute
	ctx := context.Background()
	patient, plain := provision(t, s), provision(t, s)
	if got, err := s.SetIdleTimeout(ctx, patient.DatabaseID, 10*time.Minute); err != nil || got.IdleTimeout != 10*time.Minute {
		t.Fatalf("SetIdleTimeout = %+v, %v", got, err)
	}
	for _, vm := range []VM{patient, plain} {
		if _, err := s.Wake(ctx, vm.DatabaseID); err != nil {
			t.Fatal(err)
		}
		if err := store.Touch(ctx, vm.DatabaseID, time.Now().Add(-5*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	states := func() [2]State {
		a, _ := store.Get(ctx, patient.DatabaseID)
		b, _ := store.Get(ctx, plain.DatabaseID)
		return [2]State{a.State, b.State}
	}
	if n, err := s.ParkIdle(ctx); err != nil || n != 1 || states() != [2]State{StateRunning, StateParked} {
		t.Fatalf("ParkIdle = %d, %v, states %v; want only the default one parked", n, err, states())
	}
	// A shorter timeout applies to the running database from the next sweep.
	if _, err := s.SetIdleTimeout(ctx, patient.DatabaseID, 2*time.Minute); err != nil {
		t.Fatal(err)
	}
	if n, err := s.ParkIdle(ctx); err != nil || n != 1 || states()[0] != StateParked {
		t.Fatalf("ParkIdle after shortening = %d, %v, states %v", n, err, states())
	}
	if got, err := s.SetIdleTimeout(ctx, patient.DatabaseID, 0); err != nil || got.IdleTimeout != 0 {
		t.Fatalf("clearing = %+v, %v", got, err)
	}
	for _, bad := range []time.Duration{-time.Second, 59 * time.Second, 8 * 24 * time.Hour, 90*time.Second + time.Millisecond} {
		if _, err := s.SetIdleTimeout(ctx, patient.DatabaseID, bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("SetIdleTimeout(%s) = %v, want ErrInvalid", bad, err)
		}
	}
}

func TestStoreIdleTimeoutAndComputeIntervals(t *testing.T) {
	for name, factory := range storeFactories(t) {
		t.Run(name, func(t *testing.T) {
			s, ctx := factory(t), context.Background()
			seedNodes(t, s, Node{ID: "db-a", TargetURL: "unix:///a", AdmissionCeilingMB: 4096, VolumeCapacityBytes: 100 << 30, Lifecycle: NodeActive})
			vm, err := s.Place(ctx, newVM(1<<30, 384))
			if err != nil || vm.IdleTimeout != 0 {
				t.Fatalf("Place = %+v, %v; want no own timeout", vm, err)
			}
			id := vm.DatabaseID
			for _, want := range []time.Duration{5 * time.Minute, 0} {
				if err := s.SetIdleTimeout(ctx, id, want); err != nil {
					t.Fatal(err)
				}
				got, _ := s.Get(ctx, id)
				listed, _ := s.List(ctx, StateProvisioning)
				if got.IdleTimeout != want || len(listed) != 1 || listed[0].IdleTimeout != want {
					t.Fatalf("Get %s, List %+v; want %s", got.IdleTimeout, listed, want)
				}
			}
			if err := s.SetIdleTimeout(ctx, uuid.NewString(), time.Minute); !errors.Is(err, ErrNotFound) {
				t.Fatalf("timeout of a missing database = %v, want ErrNotFound", err)
			}

			base := time.Now().Add(-time.Hour).Truncate(time.Second)
			at := func(d time.Duration) time.Time { return base.Add(d) }
			// Two vCPUs from 0 to 2 min, resized to four at 2 min.
			for _, sample := range []struct {
				rate int64
				at   time.Duration
			}{{2, 0}, {4, 2 * time.Minute}} {
				if err := s.SampleUsage(ctx, id, MeterCompute, sample.rate, at(sample.at)); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := s.ComputeIntervals(ctx, id, at(2*time.Minute), at(10*time.Minute))
			if err != nil || len(rows) != 2 || rows[0].Rate != 2 || !rows[0].End.Equal(at(2*time.Minute)) || rows[1].Rate != 4 || !rows[1].End.IsZero() {
				t.Fatalf("intervals = %+v, %v; want the one ending at the window's start and the open one", rows, err)
			}
			if rows, err := s.ComputeIntervals(ctx, id, at(3*time.Minute), at(4*time.Minute)); err != nil || len(rows) != 1 {
				t.Fatalf("intervals of a later window = %+v, %v", rows, err)
			}
			if _, err := s.ComputeIntervals(ctx, uuid.NewString(), at(0), at(time.Minute)); !errors.Is(err, ErrNotFound) {
				t.Fatalf("intervals of a database with no ledger = %v, want ErrNotFound", err)
			}
		})
	}
}

func TestComputeRunsFollowWakesAndParks(t *testing.T) {
	ctx := context.Background()
	s, store, _ := newTestScheduler(t, 4096)
	start := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	clock := start
	now := func() time.Time { return clock }
	store.now, s.now = now, now
	db := provision(t, s)
	id := db.DatabaseID
	step := func(d time.Duration, do func() error) {
		t.Helper()
		clock = start.Add(d)
		if err := do(); err != nil {
			t.Fatal(err)
		}
	}
	wake := func() error { _, err := s.Wake(ctx, id); return err }
	park := func() error { return s.Park(ctx, id) }
	step(10*time.Minute, wake)
	// A resize while it runs is not a stop.
	step(12*time.Minute, func() error { return store.SampleUsage(ctx, id, MeterCompute, 2, clock) })
	step(20*time.Minute, park)
	step(30*time.Minute, wake)
	clock = start.Add(40 * time.Minute)

	runs, err := s.ComputeRuns(ctx, id, start.Add(5*time.Minute), start.Add(35*time.Minute))
	want := []ComputeRun{{Start: start.Add(10 * time.Minute), End: start.Add(20 * time.Minute), Units: 2}, {Start: start.Add(30 * time.Minute), Units: 1}}
	if err != nil || runs.IdleTimeout != time.Minute || len(runs.Runs) != 2 || runs.Runs[0] != want[0] || runs.Runs[1] != want[1] {
		t.Fatalf("ComputeRuns = %+v, %v; want %+v", runs, err, want)
	}
	// A window that opens at the resize still sees one run from its start.
	runs, err = s.ComputeRuns(ctx, id, start.Add(12*time.Minute), start.Add(15*time.Minute))
	if err != nil || len(runs.Runs) != 1 || runs.Runs[0] != want[0] {
		t.Fatalf("ComputeRuns from the resize = %+v, %v; want %+v", runs, err, want[0])
	}
	// One that opens as the database parks has no run.
	if runs, err = s.ComputeRuns(ctx, id, start.Add(20*time.Minute), start.Add(25*time.Minute)); err != nil || len(runs.Runs) != 0 {
		t.Fatalf("ComputeRuns while parked = %+v, %v", runs, err)
	}
	if _, err := s.ComputeRuns(ctx, id, start, start); !errors.Is(err, ErrInvalid) {
		t.Fatalf("empty window = %v, want ErrInvalid", err)
	}
	// The ledger outlives the database; its timeout does not.
	if err := s.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if runs, err = s.ComputeRuns(ctx, id, start, start.Add(time.Hour)); err != nil || len(runs.Runs) != 2 || runs.IdleTimeout != 0 {
		t.Fatalf("ComputeRuns of a deleted database = %+v, %v", runs, err)
	}
}
