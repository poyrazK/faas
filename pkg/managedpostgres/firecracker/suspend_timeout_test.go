// adr: 1027 — suspend timeouts and compute activity (amendment 2026-12-30).
package firecracker

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

func TestConvergeSuspendTimeout(t *testing.T) {
	ctx := context.Background()
	const id = "0b0f4c1e-6d55-4d0e-9a53-3f1c2b7a9d10"
	p, sched, _ := newTestProvider(t)
	sched.vms[id] = &scheddpb.DatabaseRuntime{DatabaseId: id, State: "running"}
	// A running database takes the timeout at once; asking again is a no-op.
	for _, want := range []managedpostgres.SuspendTimeoutResult{managedpostgres.SuspendTimeoutChanged, managedpostgres.SuspendTimeoutConverged} {
		if got, err := p.ConvergeSuspendTimeout(ctx, id, 300); err != nil || got != want {
			t.Fatalf("converge = %v, %v; want %v", got, err, want)
		}
	}
	if got := sched.vms[id].GetIdleTimeoutSeconds(); got != 300 {
		t.Fatalf("schedd has %d s, want 300", got)
	}
	if _, err := p.ConvergeSuspendTimeout(ctx, "0b0f4c1e-6d55-4d0e-9a53-3f1c2b7a9d11", 300); !errors.Is(err, managedpostgres.ErrNotFound) {
		t.Fatalf("missing database = %v", err)
	}
	if _, err := p.ConvergeSuspendTimeout(ctx, id, 5); !errors.Is(err, managedpostgres.ErrInvalid) {
		t.Fatalf("5 s = %v, want ErrInvalid", err)
	}
	// A schedd that predates the call keeps the change for a later sweep.
	sched.idleErr = status.Error(codes.Unimplemented, "unknown method")
	if got, err := p.ConvergeSuspendTimeout(ctx, id, 600); err != nil || got != managedpostgres.SuspendTimeoutDeferred {
		t.Fatalf("old schedd = %v, %v; want deferred", got, err)
	}
}

func TestIdleTailReportsStartsSuspendsAndIdleTime(t *testing.T) {
	ctx := context.Background()
	from := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	window := managedpostgres.UsageWindow{From: from, To: from.Add(time.Hour)}
	run := func(start, end time.Duration, units int64) *scheddpb.DatabaseComputeRun {
		r := &scheddpb.DatabaseComputeRun{StartedAt: timestamppb.New(from.Add(start)), ComputeUnits: units}
		if end != 0 {
			r.EndedAt = timestamppb.New(from.Add(end))
		}
		return r
	}
	const m = time.Minute
	p, sched, _ := newTestProvider(t)
	sched.runs = &scheddpb.DatabaseComputeRunsResponse{IdleTimeoutSeconds: 120, Runs: []*scheddpb.DatabaseComputeRun{
		run(-10*m, m, 1),                 // idle for its last 2 min, 1 of them in the window: 60
		run(5*m, 15*m, 2),                // 2 min at 2 units: 240
		run(20*m, 21*m, 1),               // too short to have idled
		run(30*m, 40*m, 1),               // restarted 2 s later
		run(40*m+2*time.Second, 50*m, 1), // 120
		run(55*m, 61*m, 1),               // parks after the window, idle 1 min in it: 60
	}}
	tail, events, err := p.IdleTail(ctx, "db", window, 4)
	if err != nil || tail != (managedpostgres.IdleTail{Suspends: 3, ComputeUnitSeconds: 480, Requests: 1}) {
		t.Fatalf("tail = %+v, %v", tail, err)
	}
	var starts, suspends []time.Duration
	ids := map[string]bool{}
	for _, e := range events {
		ids[e.OperationID] = true
		if e.Kind == managedpostgres.ComputeEventStart {
			starts = append(starts, e.At.Sub(from))
		} else {
			suspends = append(suspends, e.At.Sub(from))
		}
	}
	if !slices.Equal(starts, []time.Duration{5 * m, 20 * m, 30 * m, 40*m + 2*time.Second, 55 * m}) ||
		!slices.Equal(suspends, []time.Duration{m, 15 * m, 21 * m, 40 * m, 50 * m}) || len(ids) != len(events) {
		t.Fatalf("starts %v suspends %v ids %d", starts, suspends, len(ids))
	}
	// A run still going has a start and no suspend.
	sched.runs = &scheddpb.DatabaseComputeRunsResponse{IdleTimeoutSeconds: 120, Runs: []*scheddpb.DatabaseComputeRun{run(m, 0, 1)}}
	if tail, events, err := p.IdleTail(ctx, "db", window, 4); err != nil || tail.Suspends != 0 || len(events) != 1 {
		t.Fatalf("running = %+v, %v, %v", tail, events, err)
	}
	// A schedd that predates the call must not stop the collector's pass.
	sched.runs, sched.idleErr = nil, status.Error(codes.Unimplemented, "unknown method")
	if _, _, err := p.IdleTail(ctx, "db", window, 4); !errors.Is(err, managedpostgres.ErrUnsupported) {
		t.Fatalf("old schedd = %v, want ErrUnsupported", err)
	}
}
