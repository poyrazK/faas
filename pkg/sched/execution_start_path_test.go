package sched_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/sched"
)

type methodExecutionVMM struct {
	recordingRoutedExecutionVMM
	method fcvm.WakeMethod
}

func (m *methodExecutionVMM) RestoreExecution(_ context.Context, _ string, req sched.ExecutionRestoreRequest) (*sched.ExecutionRestoreOutcome, error) {
	return &sched.ExecutionRestoreOutcome{Instance: req.ID, Method: m.method}, nil
}

// ADR-171 amendment 6: a Run's recorded start path, like the restore
// histogram's path label, is what vmmd did. A template that vmmd refused or
// could not restore is a cold boot.
func TestExecutionStartPathFollowsWhatVmmdDid(t *testing.T) {
	for _, tc := range []struct {
		name, snapshot string
		method         fcvm.WakeMethod
		want           api.ExecutionStartPath
	}{
		{"no template", "", fcvm.WakeColdBoot, api.ExecutionStartPathColdBoot},
		{"restored template", "node-local/template", fcvm.WakeRestore, api.ExecutionStartPathTemplate},
		{"template not used", "node-local/template", fcvm.WakeColdBoot, api.ExecutionStartPathColdBoot},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := sched.NewRoutedVmmdExecutionBackend(&methodExecutionVMM{method: tc.method},
				func(context.Context, []byte, string) (string, json.RawMessage, error) { return "", nil, nil })
			request := sched.ExecutionRestoreRequest{ID: "run-1", NodeID: "node-1"}
			request.Snapshot.StorageKey = tc.snapshot
			session, err := backend.Restore(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			if got := sched.ExecutionStartPath(request, session); got != tc.want {
				t.Fatalf("start path = %q, want %q", got, tc.want)
			}
		})
	}
}
