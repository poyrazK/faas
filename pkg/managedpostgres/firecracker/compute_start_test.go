package firecracker

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

// adr: 20261125105038
func TestStartComputeWakesOnlyAParkedUnheldDatabase(t *testing.T) {
	const id = "0b0f4c1e-6d55-4d0e-9a53-3f1c2b7a9d10"
	for _, tc := range []struct {
		name    string
		vm      *scheddpb.DatabaseRuntime
		wakeErr error
		started bool
		wakes   int
		wantErr error
	}{
		{name: "parked", vm: &scheddpb.DatabaseRuntime{State: "parked"}, started: true, wakes: 1},
		{name: "parking", vm: &scheddpb.DatabaseRuntime{State: "parking"}, started: true, wakes: 1},
		{name: "running", vm: &scheddpb.DatabaseRuntime{State: "running"}},
		{name: "waking", vm: &scheddpb.DatabaseRuntime{State: "waking"}},
		{name: "upgrading", vm: &scheddpb.DatabaseRuntime{State: "upgrading"}},
		{name: "held", vm: &scheddpb.DatabaseRuntime{State: "parked", Held: true}},
		{name: "missing", wantErr: managedpostgres.ErrNotFound},
		{name: "no room on the node", vm: &scheddpb.DatabaseRuntime{State: "parked"}, wakes: 1,
			wakeErr: status.Error(codes.ResourceExhausted, "no capacity"), wantErr: managedpostgres.ErrQuotaExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, sched, _ := newTestProvider(t)
			if tc.vm != nil {
				tc.vm.DatabaseId = id
				sched.vms[id] = tc.vm
			}
			sched.wakeErr = tc.wakeErr
			started, err := p.StartCompute(context.Background(), id)
			if started != tc.started || !errors.Is(err, tc.wantErr) || sched.wakes != tc.wakes {
				t.Fatalf("StartCompute = %v, %v after %d wakes; want %v, %v after %d", started, err, sched.wakes, tc.started, tc.wantErr, tc.wakes)
			}
		})
	}
	p, _, _ := newTestProvider(t)
	if _, err := p.StartCompute(context.Background(), ""); !errors.Is(err, managedpostgres.ErrInvalid) {
		t.Fatalf("StartCompute without a database = %v, want ErrInvalid", err)
	}
}
