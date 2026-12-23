// adr: 482 — the host schedd records memory pressure for hosted foreign instances (Amendment 2).
package scheddgrpc

import (
	"context"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/state"
)

// pressureRecordingEngine records memory-pressure reports; any other engine
// call panics on the nil embedded SchedAPI.
type pressureRecordingEngine struct {
	SchedAPI
	recorded []string
}

func (e *pressureRecordingEngine) RecordMemoryPressure(_ context.Context, instanceID string, _, _, _ int) error {
	e.recorded = append(e.recorded, instanceID)
	return nil
}

// A guest on this node whose app another schedd owns still lands in the
// app's memory-pressure rollup: the deploy verdict reads it to name an
// out-of-memory candidate (prod 2026-12-20). Reports about instances on
// other nodes, or that name another source node, stay refused.
func TestReportMemoryPressure_RecordsHostedForeignInstance(t *testing.T) {
	const self, peer = "node-host", "node-owner"
	cases := []struct {
		name       string
		hostNode   string
		sourceNode string
		authCode   codes.Code
		wantRecord bool
	}{
		{name: "hosted here, owned by peer", hostNode: self, wantRecord: true},
		{name: "hosted here, source names this node", hostNode: self, sourceNode: self, wantRecord: true},
		{name: "hosted here, source names another node", hostNode: self, sourceNode: "node-other"},
		{name: "hosted on another node", hostNode: "node-other"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := &fakeResolver{
				apps:  map[string]state.App{"app-1": {ID: "app-1", NodeID: peer}},
				insts: map[string]state.Instance{"ins-1": {ID: "ins-1", AppID: "app-1", NodeID: tc.hostNode}},
			}
			eng := &pressureRecordingEngine{}
			srv := New(eng, nil, nil).WithOwner(OwnerNodeID(self), res)

			ack, err := srv.ReportMemoryPressure(context.Background(), &scheddpb.ReportMemoryPressureRequest{
				InstanceId: "ins-1", SourceNodeId: tc.sourceNode, AvailableMb: 9, TotalMb: 103,
			})
			if err != nil || ack.GetQueued() {
				t.Fatalf("ack=%v err=%v; want an ack without a capture", ack, err)
			}
			if got := len(eng.recorded) == 1; got != tc.wantRecord {
				t.Fatalf("recorded=%v, want record=%v (ack reason %q)", eng.recorded, tc.wantRecord, ack.GetReason())
			}
		})
	}
}

// A lookup failure is no proof the instance is hosted here.
func TestHostsForeignInstanceRefusesUnresolvedInstance(t *testing.T) {
	res := &fakeResolver{instErr: state.ErrNotFound}
	srv := New(nil, nil, nil).WithOwner("node-host", res)
	authErr := status.Error(codes.FailedPrecondition, "owned elsewhere")
	if srv.hostsForeignInstance(t.Context(), authErr, "ins-1", "") {
		t.Fatal("an unresolved instance counted as hosted here")
	}
	res.instErr = nil
	res.insts = map[string]state.Instance{"ins-1": {ID: "ins-1", NodeID: "node-host"}}
	if srv.hostsForeignInstance(t.Context(), status.Error(codes.PermissionDenied, "no"), "ins-1", "") {
		t.Fatal("a non-ownership rejection counted as hosted here")
	}
}
