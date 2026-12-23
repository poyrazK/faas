package sched_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
)

// ADR-171 amendment 6: a Run's recorded start path follows the snapshot the
// claim resolver attached, like the restore histogram's path label.
func TestExecutionStartPathFollowsTheResolvedSnapshot(t *testing.T) {
	var request sched.ExecutionRestoreRequest
	if got := sched.ExecutionStartPath(request); got != api.ExecutionStartPathColdBoot {
		t.Fatalf("no snapshot = %q, want cold_boot", got)
	}
	request.Snapshot.StorageKey = "node-local/template"
	if got := sched.ExecutionStartPath(request); got != api.ExecutionStartPathTemplate {
		t.Fatalf("template snapshot = %q, want template", got)
	}
}
