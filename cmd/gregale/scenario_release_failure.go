package main

import (
	"context"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	testReleaseFailureLines    = 15
	testReleaseFailureLineSize = 300
	testReleaseTaskPageSize    = 20
	testReleaseTaskPages       = 5
)

type testReleaseTaskClient interface {
	ListAppTasks(ctx context.Context, slug string, limit, offset int) (api.AppTaskListResponse, error)
}

// testReleaseFailureOutput returns the last lines a failed release command
// wrote for deploymentID, redacted like other test diagnostics, or "" when
// there is none. A failed test deploy destroys its environment, and with it
// the task receipt the deploy error points to, so the run keeps the output.
func testReleaseFailureOutput(ctx context.Context, client testReleaseTaskClient, slug, deploymentID string, secrets []string) string {
	if slug == "" || deploymentID == "" {
		return ""
	}
	// Tasks list newest first, so the release is normally on the first page;
	// later pages cover workloads whose jobs or crons ran meanwhile.
	offset := 0
	for range testReleaseTaskPages {
		list, err := client.ListAppTasks(ctx, slug, testReleaseTaskPageSize, offset)
		if err != nil {
			return ""
		}
		for _, task := range list.Tasks {
			if task.Kind == api.AppTaskKindRelease && task.DeploymentID == deploymentID &&
				(task.Status == api.AppTaskStatusFailed || task.Status == api.AppTaskStatusTimedOut) {
				return formatTestReleaseFailureOutput(task, secrets)
			}
		}
		if list.NextOffset <= offset {
			return ""
		}
		offset = list.NextOffset
	}
	return ""
}

func formatTestReleaseFailureOutput(task api.AppTaskResponse, secrets []string) string {
	output := task.StderrTail
	if strings.TrimSpace(output) == "" {
		output = task.StdoutTail
	}
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	if len(lines) > testReleaseFailureLines {
		lines = lines[len(lines)-testReleaseFailureLines:]
	}
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if line = redactTestDiagnosticText(line, secrets, testReleaseFailureLineSize); strings.TrimSpace(line) != "" {
			kept = append(kept, "  "+line)
		}
	}
	return strings.Join(kept, "\n")
}
