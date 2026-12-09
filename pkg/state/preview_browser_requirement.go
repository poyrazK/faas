package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

type PreviewBrowserRequirementStore interface {
	RequirePreviewBrowserCheck(context.Context, GitHubDeployPolicy, PreviewBrowserSelection, string) error
}

func (s *PgStore) RequirePreviewBrowserCheck(ctx context.Context, policy GitHubDeployPolicy, selection PreviewBrowserSelection, checkID string) error {
	set := selection.Set
	if selection.SHA == "" || set.BrowserGeneration == "" || set.BrowserGeneration != policy.PreviewBrowserGeneration {
		return ErrConflict
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var deploymentID string
	var providerID int64
	err = tx.QueryRow(ctx, `
		select b.trigger_deployment_id::text, g.github_deployment_id
		from pr_preview_environment_browser_checks b
		join github_deployments g on g.deployment_id = b.trigger_deployment_id
		where b.id = $1 and b.root_app_id = $2 and b.commit_sha = $3 and b.selection_sha = $4
		  and b.outcome = 'passed'`, checkID, set.RootAppID, set.CommitSHA, selection.SHA).Scan(&deploymentID, &providerID)
	if err != nil {
		return previewBrowserRequirementError(err)
	}

	// Use the same lock and release selection as the runner. A new attempt
	// and a concurrent promotion cannot both act on the old passing result.
	var rootID string
	err = tx.QueryRow(ctx, lockPreviewEnvironmentBrowserSelection, set.InstallationID, set.RepoFullName, set.PRNumber,
		set.RootAppID, set.CommitSHA, deploymentID, providerID, set.BrowserSpec, selection.Deployments,
		len(selection.Workloads), set.BrowserGeneration).Scan(&rootID)
	if err != nil {
		return previewBrowserRequirementError(err)
	}

	current, err := readPreviewEnvironmentBrowserCheck(tx.QueryRow(ctx, `
		select report, expires_at from pr_preview_environment_browser_checks
		where root_app_id = $1 and commit_sha = $2 and selection_sha = $3
		order by created_at desc, id desc limit 1`, rootID, set.CommitSHA, selection.SHA))
	if err != nil {
		return err
	}
	if current == nil || current.ID != checkID || current.Outcome != api.PreviewBrowserCheckPassed ||
		!api.ValidBrowserSpecDigest(current.SpecSHA256) {
		return ErrConflict
	}
	updated, err := tx.Exec(ctx, `
		update github_deploy_policies set preview_browser_advisory = false, updated_at = now()
		where project_id = $1 and account_id = $2 and preview_browser_generation = $3
		  and preview_browser_advisory and preview_enabled`, policy.ProjectID, policy.AccountID, set.BrowserGeneration)
	if err != nil {
		return err
	}
	if updated.RowsAffected() == 0 {
		// Retrying an activation whose response was lost is safe while the
		// same passing proof and configuration remain current.
		var required bool
		err := tx.QueryRow(ctx, `
			select preview_enabled and not preview_browser_advisory from github_deploy_policies
			where project_id = $1 and account_id = $2 and preview_browser_generation = $3`,
			policy.ProjectID, policy.AccountID, set.BrowserGeneration).Scan(&required)
		if err != nil {
			return previewBrowserRequirementError(err)
		}
		if !required {
			return ErrConflict
		}
		return tx.Commit(ctx)
	}

	// The gate applies to every open PR preview for the project. Refresh
	// their GitHub readiness checks using a deployment at each current head.
	_, err = tx.Exec(ctx, `
		insert into github_check_updates (deployment_id)
		select distinct anchor.id
		from pr_preview_sets p
		join apps root on root.id = p.root_app_id and root.project_id = $1 and root.account_id = $2
		cross join lateral (
			select d.id from deployments d
			join github_deployments g on g.deployment_id = d.id
			where d.app_id::text = any(p.member_app_ids) and d.commit_sha = p.commit_sha
			  and d.kind = 'preview' and d.pr_number = p.pr_number and d.deleted_at is null
			order by d.created_at desc, d.id desc limit 1
		) anchor
		where p.closed_at is null and p.branch_fallback is null
		on conflict (deployment_id) do update
		set generation = github_check_updates.generation + 1, status = 'pending', attempts = 0,
		    next_attempt_at = now(), last_error = '', processed_at = null, updated_at = now()`, policy.ProjectID, policy.AccountID)
	if err != nil {
		return fmt.Errorf("state: refresh preview browser requirements: %w", err)
	}
	return tx.Commit(ctx)
}

func previewBrowserRequirementError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	return err
}
