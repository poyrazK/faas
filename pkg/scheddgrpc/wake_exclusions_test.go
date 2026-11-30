package scheddgrpc

import (
	"context"
	"testing"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/sched"
)

func TestNoteWakeExclusionsMarksOnlyFlaggedInstances(t *testing.T) {
	rec := &sched.WakeExclusionRecorder{}
	ctx := sched.WithWakeExclusionRecorder(context.Background(), rec)
	noteWakeExclusions(ctx, &scheddpb.AdmitInstanceResponse{InstanceId: "oom", StartupOom: true})
	noteWakeExclusions(ctx, &scheddpb.WakeResponse{InstanceId: "grace", SnapshotGrace: true})
	noteWakeExclusions(ctx, &scheddpb.EnsureWakeResponse{InstanceId: "healthy"})
	for _, tc := range []struct {
		id              string
		wantOOM, wantGr bool
	}{
		{id: "oom", wantOOM: true},
		{id: "grace", wantGr: true},
		{id: "healthy"},
	} {
		if got := rec.HasStartupOOM(tc.id); got != tc.wantOOM {
			t.Errorf("%s: startup OOM = %v, want %v", tc.id, got, tc.wantOOM)
		}
		if got := rec.HasSnapshotGrace(tc.id); got != tc.wantGr {
			t.Errorf("%s: snapshot grace = %v, want %v", tc.id, got, tc.wantGr)
		}
	}
}
