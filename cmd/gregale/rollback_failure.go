package main

import (
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// rollbackFailure names why a rollback failed and what to look at next.
// Prod hunt r94: a failed rollback printed only "Rollback did not restore
// the previous release", with no code or detail.
func rollbackFailure(op api.RollbackOperation) error {
	cause := strings.TrimSpace(op.Code)
	if detail := strings.TrimSpace(op.Error); detail != "" {
		cause = strings.TrimPrefix(cause+": "+detail, ": ")
	}
	if cause == "" {
		cause = "the target deployment did not become ready"
	}
	return fmt.Errorf("rollback to %s failed: %s; the release that was serving keeps serving. Run `%s release list` and check the app's timeline for the failed boot",
		op.TargetDeploymentID, cause, recoveryCLI())
}
