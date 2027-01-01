package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/state"
)

// IssueRepository is where an explanation of app's issues reads its source.
func (r *server) IssueRepository(ctx context.Context, acct state.Account, app state.App) (string, int64) {
	repo := r.issueRepository(ctx, acct, app)
	return repo.name, repo.installationID
}
