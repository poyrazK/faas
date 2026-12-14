package state

import (
	"context"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubscope"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// FirstGitPreviewRepository authorizes private pull-request previews for one
// source root and base branch. It is never a GitHub production binding.
type FirstGitPreviewRepository struct {
	AccountID      string
	InstallationID int64
	RepositoryID   int64
	Repository     string
	ParentID       string
	BaseBranch     string
	SourceRoot     string
	CheckPath      string
}

type firstGitPreviewRepositoryKey struct {
	account string
	install int64
	repo    int64
}

func (r FirstGitPreviewRepository) key() firstGitPreviewRepositoryKey {
	return firstGitPreviewRepositoryKey{r.AccountID, r.InstallationID, r.RepositoryID}
}

func enableFirstGitPreviewRepository(ctx context.Context, tx pgx.Tx, set PRPreviewSet, target FirstGitPreviewEnrollment, baseBranch string) error {
	account, parent, ok := pgUUIDPair(target.AccountID, target.ParentID)
	if !ok {
		return ErrConflict
	}
	count, err := sqlc.New().EnableFirstGitPreviewRepository(ctx, tx, sqlc.EnableFirstGitPreviewRepositoryParams{
		AccountID: account, InstallationID: set.InstallationID, RepositoryID: target.RepoID, RepoFullName: set.RepoFullName,
		ParentAppID: parent, BaseBranch: baseBranch, CheckPath: target.CheckPath,
	})
	if err == nil && count == 0 {
		return ErrConflict
	}
	return err
}

func (s *PgStore) FirstGitPreviewRepositories(ctx context.Context, installation int64, repo string) ([]FirstGitPreviewRepository, error) {
	rows, err := sqlc.New().ListFirstGitPreviewRepositories(ctx, s.pool, sqlc.ListFirstGitPreviewRepositoriesParams{
		InstallationID: installation, RepoFullName: repo, AccountID: githubscope.Account(ctx),
	})
	if err != nil {
		return nil, err
	}
	repositories := make([]FirstGitPreviewRepository, 0, len(rows))
	for _, row := range rows {
		repositories = append(repositories, FirstGitPreviewRepository{
			AccountID: uuidString(row.AccountID), InstallationID: row.InstallationID, RepositoryID: row.RepositoryID,
			Repository: row.RepoFullName, ParentID: uuidString(row.ParentAppID), BaseBranch: row.BaseBranch,
			SourceRoot: row.SourceRoot, CheckPath: row.CheckPath,
		})
	}
	return repositories, nil
}

func (m *MemStore) FirstGitPreviewRepositories(ctx context.Context, installation int64, repo string) ([]FirstGitPreviewRepository, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	account := githubscope.Account(ctx)
	var repositories []FirstGitPreviewRepository
	for _, r := range m.firstGitPreviewRepositories {
		if installation != 0 && r.InstallationID != installation || !strings.EqualFold(r.Repository, repo) || account != "" && r.AccountID != account {
			continue
		}
		_, installed := m.githubInstalls[r.AccountID+"\x00"+strconv.FormatInt(r.InstallationID, 10)]
		parent := m.apps[r.ParentID]
		if installed && parent.AccountID == r.AccountID && parent.RootDir == r.SourceRoot && parent.Visibility == api.AppVisibilityInternal &&
			parent.ProjectID == "" && parent.Status == AppActive && parent.DeletedAt == nil && m.githubBindings[parent.ID].BindingID == "" {
			repositories = append(repositories, r)
		}
	}
	return repositories, nil
}
