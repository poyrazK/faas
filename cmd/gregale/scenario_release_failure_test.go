package main_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

type releaseTaskLister struct {
	tasks []api.AppTaskResponse
	err   error
}

func (l releaseTaskLister) ListAppTasks(context.Context, string, int, int) (api.AppTaskListResponse, error) {
	return api.AppTaskListResponse{Tasks: l.tasks}, l.err
}

type pagedTaskLister struct{ pages [][]api.AppTaskResponse }

func (l pagedTaskLister) ListAppTasks(_ context.Context, _ string, limit, offset int) (api.AppTaskListResponse, error) {
	page := offset / limit
	if page >= len(l.pages) {
		return api.AppTaskListResponse{NextOffset: -1}, nil
	}
	next := -1
	if page+1 < len(l.pages) {
		next = offset + len(l.pages[page])
	}
	return api.AppTaskListResponse{Tasks: l.pages[page], Offset: offset, NextOffset: next}, nil
}

// A failed test deploy destroys its environment, and the task receipt the
// deploy error points to goes with it, so the run keeps the failed release
// command's last lines (production 2026-12-06: ECONNREFUSED 127.0.0.1:5432
// was visible only before cleanup).
func TestReleaseFailureOutput(t *testing.T) {
	var stderr []string
	for i := 1; i <= 20; i++ {
		stderr = append(stderr, "line "+strings.Repeat("x", i%3+1))
	}
	stderr = append(stderr, "Error: connect ECONNREFUSED 127.0.0.1:5432", "password=hunter2-in-a-log", "token sk_live_secretvalue", "dial postgres://app_user:s3cretpw@db.internal:5432/app failed")
	tasks := []api.AppTaskResponse{
		{Kind: api.AppTaskKindRelease, DeploymentID: "other", Status: api.AppTaskStatusFailed, StderrTail: "not this deploy"},
		{Kind: "one_off", DeploymentID: "dep-1", Status: api.AppTaskStatusFailed, StderrTail: "not a release"},
		{Kind: api.AppTaskKindRelease, DeploymentID: "dep-1", Status: api.AppTaskStatusFailed, StderrTail: strings.Join(stderr, "\n") + "\n"},
	}
	got := main.ReleaseFailureOutputForTest(t.Context(), releaseTaskLister{tasks: tasks}, "app", "dep-1", []string{"sk_live_secretvalue"})
	lines := strings.Split(got, "\n")
	if len(lines) != 15 || !strings.Contains(got, "ECONNREFUSED 127.0.0.1:5432") || strings.Contains(got, "not this deploy") || strings.Contains(got, "not a release") {
		t.Fatalf("output = %q", got)
	}
	if strings.Contains(got, "hunter2") || strings.Contains(got, "sk_live_secretvalue") || strings.Contains(got, "s3cretpw") || !strings.Contains(got, "postgres://app_user:[redacted]@db.internal") {
		t.Fatalf("output leaks a secret: %q", got)
	}
	for _, tc := range []struct {
		name   string
		lister releaseTaskLister
	}{
		{name: "list error", lister: releaseTaskLister{err: errors.New("gone")}},
		{name: "succeeded", lister: releaseTaskLister{tasks: []api.AppTaskResponse{{Kind: api.AppTaskKindRelease, DeploymentID: "dep-1", Status: api.AppTaskStatusSucceeded, StderrTail: "ok"}}}},
	} {
		if got := main.ReleaseFailureOutputForTest(t.Context(), tc.lister, "app", "dep-1", nil); got != "" {
			t.Fatalf("%s: output = %q, want none", tc.name, got)
		}
	}
	// The release sits behind a page of newer tasks from the same workload.
	var newer []api.AppTaskResponse
	for range 20 {
		newer = append(newer, api.AppTaskResponse{Kind: "one_off", DeploymentID: "dep-1", Status: api.AppTaskStatusSucceeded})
	}
	paged := pagedTaskLister{pages: [][]api.AppTaskResponse{newer, {{Kind: api.AppTaskKindRelease, DeploymentID: "dep-1", Status: api.AppTaskStatusFailed, StderrTail: "boom\n"}}}}
	if got := main.ReleaseFailureOutputForTest(t.Context(), paged, "app", "dep-1", nil); got != "  boom" {
		t.Fatalf("second page output = %q", got)
	}
	// Stdout stands in when the command wrote nothing to stderr.
	stdout := main.ReleaseFailureOutputForTest(t.Context(), releaseTaskLister{tasks: []api.AppTaskResponse{{Kind: api.AppTaskKindRelease, DeploymentID: "dep-1", Status: api.AppTaskStatusTimedOut, StdoutTail: "migrating...\n"}}}, "app", "dep-1", nil)
	if stdout != "  migrating..." {
		t.Fatalf("stdout fallback = %q", stdout)
	}
}
