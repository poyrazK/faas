package state

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubscope"
)

// FirstGitPreviewEnrollment routes one PR to its existing private preview.
// Unlike an app GitHub binding, it cannot participate in production pushes.
type FirstGitPreviewEnrollment struct {
	AccountID string
	ParentID  string
	PreviewID string
	RepoID    int64
	CheckPath string
}

type FirstGitPreviewAutomationStore interface {
	EnableFirstGitPreviewAutomation(context.Context, PRPreviewSet, FirstGitPreviewEnrollment, string, api.PreviewVerificationResponse) error
	FirstGitPreviewEnrollments(context.Context, int64, string, int) ([]FirstGitPreviewEnrollment, error)
	FirstGitPreviewRepositories(context.Context, int64, string) ([]FirstGitPreviewRepository, error)
}

func validFirstGitPreviewEnrollment(set PRPreviewSet, target FirstGitPreviewEnrollment, proof api.PreviewVerificationResponse) bool {
	return target.RepoID > 0 && set.RootAppID == target.PreviewID && len(set.MemberAppIDs) == 1 &&
		set.MemberAppIDs[0] == target.PreviewID && target.CheckPath == proof.CheckedPath &&
		api.ValidPreviewReviewPath(target.CheckPath) && proof.Verified &&
		proof.Matches(proof.RootSlug, set.CommitSHA, proof.DeploymentID)
}

func (s *PgStore) EnableFirstGitPreviewAutomation(ctx context.Context, set PRPreviewSet, target FirstGitPreviewEnrollment, baseBranch string, proof api.PreviewVerificationResponse) error {
	if !validFirstGitPreviewEnrollment(set, target, proof) || baseBranch != "" && !api.ValidGitHubPushBranch(baseBranch) {
		return ErrConflict
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Match the account lock used by webhook preview reservation. A replay
	// can recover the enrollment but cannot replace a newer head.
	var account string
	if err := tx.QueryRow(ctx, "select id::text from accounts where id=$1 for update", target.AccountID).Scan(&account); err != nil {
		return err
	}
	if set.PRNumber == 0 {
		if baseBranch == "" || !proof.Verified {
			return ErrConflict
		}
		if err := enableVerifiedRepositoryPreviews(ctx, tx, set, target, baseBranch, proof); err != nil {
			return err
		}
		return tx.Commit(ctx)
	}
	tag, err := tx.Exec(ctx, `
		insert into pr_preview_sets (account_id, installation_id, repo_full_name, pr_number,
			commit_sha, root_app_id, member_app_ids, first_preview_repository_id, first_preview_check_path)
		select $1::uuid, $2, $3, $4, $5, preview.id, array[preview.id::text],
           case when $10::text = '' then $8::bigint end, case when $10 = '' then $9::text end
		  from apps preview
		  join apps parent on parent.id=$7 and parent.account_id=preview.account_id and parent.org_id=preview.org_id
		    and parent.slug=preview.preview_of_slug and parent.root_dir is not distinct from preview.root_dir
		  join github_installations installation on installation.account_id=preview.account_id and installation.installation_id=$2
		 where preview.id=$6 and preview.account_id=$1 and preview.preview_pr_number=$4
		   and preview.preview_pr_state='open' and preview.preview_expires_at > now()
		   and preview.visibility='internal' and preview.project_id is null and preview.status='active'
		   and parent.visibility in ('internal','public') and parent.project_id is null and parent.status='active'
		   and preview.deleted_at is null and parent.deleted_at is null
		   and (parent.github_install_binding_id is null or
		     (parent.github_install_binding_id like 'first-git-production-%' and parent.github_preview_enabled is false
		      and parent.github_install_id=$2 and parent.github_install_account_id=$1
		      and parent.github_repo_id=$8 and lower(parent.github_repo_full_name)=lower($3)))
		on conflict (account_id, installation_id, repo_full_name, pr_number) do update
        set first_preview_repository_id=coalesce(excluded.first_preview_repository_id, pr_preview_sets.first_preview_repository_id),
            first_preview_check_path=coalesce(excluded.first_preview_check_path, pr_preview_sets.first_preview_check_path)
        where pr_preview_sets.closed_at is null and pr_preview_sets.commit_sha=excluded.commit_sha
          and pr_preview_sets.root_app_id=excluded.root_app_id and pr_preview_sets.member_app_ids=excluded.member_app_ids
          and (pr_preview_sets.first_preview_repository_id is null or
               (pr_preview_sets.first_preview_repository_id=$8 and pr_preview_sets.first_preview_check_path=$9))`,
		target.AccountID, set.InstallationID, set.RepoFullName, set.PRNumber, set.CommitSHA, target.PreviewID, target.ParentID,
		target.RepoID, target.CheckPath, baseBranch)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	if baseBranch != "" {
		if err := enableFirstGitPreviewRepository(ctx, tx, set, target, baseBranch); err != nil {
			return err
		}
	}
	if err := recordPRPreviewVerification(ctx, tx, target.AccountID, set, proof, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PgStore) FirstGitPreviewEnrollments(ctx context.Context, installation int64, repo string, pr int) ([]FirstGitPreviewEnrollment, error) {
	return readFirstGitPreviewEnrollments(ctx, s.pool, installation, repo, pr, githubscope.Account(ctx))
}

type previewEnrollmentDB interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func readFirstGitPreviewEnrollments(ctx context.Context, db previewEnrollmentDB, installation int64, repo string, pr int, account string) ([]FirstGitPreviewEnrollment, error) {
	rows, err := db.Query(ctx, `
		select p.account_id::text, parent.id::text, preview.id::text, p.first_preview_repository_id, p.first_preview_check_path
		  from pr_preview_sets p
		  join apps preview on preview.id=p.root_app_id and preview.account_id=p.account_id
		  join apps parent on parent.slug=preview.preview_of_slug and parent.account_id=p.account_id
		    and parent.org_id=preview.org_id and parent.root_dir is not distinct from preview.root_dir
		  join github_installations i on i.account_id=p.account_id and i.installation_id=p.installation_id
		 where ($1::bigint=0 or p.installation_id=$1) and lower(p.repo_full_name)=lower($2) and p.pr_number=$3
		   and ($4='' or p.account_id::text=$4) and p.first_preview_repository_id is not null
		   and preview.preview_pr_number=p.pr_number and preview.project_id is null and preview.visibility='internal'
		   and preview.status in ('active', 'evicted_cold') and preview.preview_pr_state in ('open','closed')
		   and parent.visibility in ('internal','public') and parent.project_id is null and parent.status='active'
		   and preview.deleted_at is null and parent.deleted_at is null
		   and (parent.github_install_binding_id is null or
		     (parent.github_install_binding_id like 'first-git-production-%' and parent.github_preview_enabled is false
		      and parent.github_install_id=p.installation_id and parent.github_install_account_id=p.account_id
		      and parent.github_repo_id=p.first_preview_repository_id and lower(parent.github_repo_full_name)=lower(p.repo_full_name)))`, installation, repo, pr, account)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []FirstGitPreviewEnrollment
	for rows.Next() {
		var t FirstGitPreviewEnrollment
		if err := rows.Scan(&t.AccountID, &t.ParentID, &t.PreviewID, &t.RepoID, &t.CheckPath); err != nil {
			return nil, err
		}
		targets = append(targets, t)
	}
	return targets, rows.Err()
}

func (m *MemStore) EnableFirstGitPreviewAutomation(_ context.Context, set PRPreviewSet, target FirstGitPreviewEnrollment, baseBranch string, proof api.PreviewVerificationResponse) error {
	if !validFirstGitPreviewEnrollment(set, target, proof) || baseBranch != "" && !api.ValidGitHubPushBranch(baseBranch) {
		return ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if set.PRNumber == 0 {
		return m.enableVerifiedRepositoryPreviewsLocked(set, target, baseBranch, proof)
	}
	key := target.AccountID + "\x00" + previewSetKey(set.InstallationID, set.RepoFullName, set.PRNumber)
	if !m.firstGitPreviewTargetLocked(set, target) {
		return ErrConflict
	}
	previous, exists := m.previewSets[key]
	if exists && (previous.Closed || previous.CommitSHA != set.CommitSHA || previous.RootAppID != set.RootAppID ||
		len(previous.MemberAppIDs) != 1 || previous.MemberAppIDs[0] != set.RootAppID ||
		previous.firstGitPreview.RepoID != 0 && previous.firstGitPreview != target) {
		return ErrConflict
	}
	root := m.apps[target.PreviewID]
	if root.PreviewPrState != PreviewPrStateOpen || root.PreviewExpiresAt == nil || !time.Now().Before(*root.PreviewExpiresAt) {
		return ErrConflict
	}
	var repo FirstGitPreviewRepository
	if baseBranch != "" {
		repo = FirstGitPreviewRepository{AccountID: target.AccountID, InstallationID: set.InstallationID, RepositoryID: target.RepoID,
			Repository: set.RepoFullName, ParentID: target.ParentID, BaseBranch: baseBranch, SourceRoot: root.RootDir, CheckPath: target.CheckPath}
		if current, ok := m.firstGitPreviewRepositories[repo.key()]; ok {
			current.Repository = repo.Repository
			if current != repo {
				return ErrConflict
			}
		}
	}
	if m.previewSets == nil {
		m.previewSets = make(map[string]PRPreviewSet)
	}
	if exists {
		set = previous
	}
	if baseBranch == "" {
		set.firstGitPreview = target
	}
	m.previewSets[key] = set
	if err := m.recordPRPreviewVerificationLocked(target.AccountID, set, proof); err != nil {
		if exists {
			m.previewSets[key] = previous
		} else {
			delete(m.previewSets, key)
		}
		return err
	}
	if baseBranch != "" {
		if m.firstGitPreviewRepositories == nil {
			m.firstGitPreviewRepositories = make(map[firstGitPreviewRepositoryKey]FirstGitPreviewRepository)
		}
		m.firstGitPreviewRepositories[repo.key()] = repo
	}
	return nil
}

func (m *MemStore) FirstGitPreviewEnrollments(ctx context.Context, installation int64, repo string, pr int) ([]FirstGitPreviewEnrollment, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	account := githubscope.Account(ctx)
	var targets []FirstGitPreviewEnrollment
	for _, set := range m.previewSets {
		target := set.firstGitPreview
		if target.RepoID > 0 && (installation == 0 || set.InstallationID == installation) && strings.EqualFold(set.RepoFullName, repo) && set.PRNumber == pr &&
			(account == "" || account == target.AccountID) && m.firstGitPreviewTargetLocked(set, target) {
			targets = append(targets, target)
		}
	}
	return targets, nil
}

func (m *MemStore) firstGitPreviewTargetLocked(set PRPreviewSet, target FirstGitPreviewEnrollment) bool {
	root, parent := m.apps[target.PreviewID], m.apps[target.ParentID]
	_, installed := m.githubInstalls[target.AccountID+"\x00"+strconv.FormatInt(set.InstallationID, 10)]
	return installed && set.RootAppID == root.ID && parent.AccountID == target.AccountID && root.AccountID == target.AccountID &&
		root.DeletedAt == nil && parent.DeletedAt == nil && root.OrgID == parent.OrgID && root.PreviewOfSlug == parent.Slug && root.RootDir == parent.RootDir &&
		root.PreviewPrNumber == set.PRNumber && root.ProjectID == "" && parent.ProjectID == "" &&
		root.Visibility == api.AppVisibilityInternal && parent.Status == AppActive &&
		firstGitPreviewParentCanRoute(parent, m.githubBindings[parent.ID], set.InstallationID, target.RepoID, set.RepoFullName) &&
		(root.Status == AppActive || root.Status == AppEvictedCold) &&
		(root.PreviewPrState == PreviewPrStateOpen || root.PreviewPrState == PreviewPrStateClosed)
}

// The independently approved preview can coexist with production-only
// tracking of the same installation and repository.
func firstGitPreviewParentCanRoute(parent App, binding GitHubBinding, installationID, repoID int64, repo string) bool {
	if parent.Visibility != api.AppVisibilityInternal && parent.Visibility != api.AppVisibilityPublic {
		return false
	}
	return binding.BindingID == "" || IsFirstGitTrackingBinding(binding.BindingID) && binding.PreviewsOff &&
		binding.AccountID == parent.AccountID && binding.InstallID == installationID &&
		binding.RepoID == repoID && strings.EqualFold(binding.RepoFullName, repo)
}
