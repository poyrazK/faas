package apidserver

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// cloneDatabaseDocsURL documents managed PostgreSQL plans and limits.
const cloneDatabaseDocsURL = "https://gregale.dev/docs/postgres#plans"

// cloneErrorDetail explains a target database refusal, or returns nil for
// any other code (ADR-20261024224230 amendment 2026-12-16). A quota refusal
// carries the account's current database limit: the clone stopped because
// the databases counting toward it had reached it.
func (s *server) cloneErrorDetail(ctx context.Context, accountID, code string) *api.ProjectEnvironmentCloneErrorDetail {
	switch code {
	case state.CloneFailureDatabaseQuota:
		detail := &api.ProjectEnvironmentCloneErrorDetail{DocsURL: cloneDatabaseDocsURL,
			Message: "the account reached its managed PostgreSQL database limit; databases still provisioning, restoring or deleting count until they finish (`gregale postgres list` shows each state). Delete one, wait for a deletion to finish or upgrade the plan, then clone again"}
		if s.managedPostgres != nil {
			if limit, err := s.managedPostgres.DatabaseLimit(ctx, accountID); err == nil {
				detail.Limit, detail.Observed = limit, limit
				detail.Message = fmt.Sprintf("the account reached its limit of %d managed PostgreSQL databases; databases still provisioning, restoring or deleting count until they finish (`gregale postgres list` shows each state). Delete one, wait for a deletion to finish or upgrade the plan, then clone again", limit)
			}
		}
		return detail
	case state.CloneFailureDatabaseProvisioning:
		return &api.ProjectEnvironmentCloneErrorDetail{DocsURL: cloneDatabaseDocsURL,
			Message: "managed PostgreSQL provisioning is closed for this account or region, so the stage's copy could not be created"}
	case state.CloneFailureDatabaseUnsupported:
		return &api.ProjectEnvironmentCloneErrorDetail{DocsURL: cloneDatabaseDocsURL,
			Message: "the source database's backend cannot restore a copy of it, so the stage's copy could not be created"}
	}
	return nil
}
