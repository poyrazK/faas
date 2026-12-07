package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type PRPreviewVerificationStore interface {
	RecordPRPreviewVerification(context.Context, string, PRPreviewSet, api.PreviewVerificationResponse) error
}

type ReadyPRPreviewVerificationStore interface {
	RecordReadyPRPreviewVerification(context.Context, string, PRPreviewEnvironment, api.PreviewVerificationResponse) error
}

// Browser attempts write under the same PR lock. Read their latest verdict
// after acquiring it, so a rerun cannot begin between the read and recording.
func (s *PgStore) RecordReadyPRPreviewVerification(ctx context.Context, accountID string, expected PRPreviewEnvironment, result api.PreviewVerificationResponse) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var rootID string
	err = tx.QueryRow(ctx, `select root_app_id::text from pr_preview_sets
		where account_id=$1 and installation_id=$2 and repo_full_name=$3 and pr_number=$4 and root_app_id=$5
		for update`, accountID, expected.Set.InstallationID, expected.Set.RepoFullName, expected.Set.PRNumber, expected.Set.RootAppID).Scan(&rootID)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	current, err := readPRPreviewEnvironment(ctx, tx, rootID, false)
	if errors.Is(err, ErrNotFound) {
		return ErrConflict
	}
	if err != nil {
		return err
	}
	if !samePreviewVerificationSelection(expected, current) {
		return ErrConflict
	}
	if set := current.Set; previewVerificationRequiresBrowser(set) {
		var spec, generation string
		var advisory bool
		err := tx.QueryRow(ctx, `select p.preview_browser_spec, p.preview_browser_generation, p.preview_browser_advisory
			from github_deploy_policies p join apps a on a.project_id=p.project_id and a.account_id=p.account_id
			where a.id=$1 for update of p`, rootID).Scan(&spec, &generation, &advisory)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && (spec != set.BrowserSpec || generation != set.BrowserGeneration || advisory) {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		selection := SelectPreviewBrowserWorkloads(set, current.Members)
		check, err := readPreviewEnvironmentBrowserCheck(tx.QueryRow(ctx, `select report, expires_at
			from pr_preview_environment_browser_checks where root_app_id=$1 and commit_sha=$2 and selection_sha=$3
			order by created_at desc, id desc limit 1`, rootID, set.CommitSHA, selection.SHA))
		if err != nil {
			return err
		}
		if check == nil || check.Outcome != api.PreviewBrowserCheckPassed {
			return ErrConflict
		}
	}
	if err := recordPRPreviewVerification(ctx, tx, accountID, current.Set, result, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func previewVerificationRequiresBrowser(set PRPreviewSet) bool {
	return set.BrowserSpec != "" && !set.BrowserAdvisory && set.BranchFallback == ""
}

func samePreviewVerificationSelection(expected, current PRPreviewEnvironment) bool {
	a, b := expected.Set, current.Set
	return a.RootAppID == b.RootAppID && a.CommitSHA == b.CommitSHA && !b.Closed && b.SetupError == "" &&
		a.BranchFallback == b.BranchFallback && a.BrowserSpec == b.BrowserSpec && a.BrowserAdvisory == b.BrowserAdvisory &&
		a.BrowserGeneration == b.BrowserGeneration && maps.Equal(a.MemberCommitSHAs, b.MemberCommitSHAs) &&
		slices.Equal(expected.Members, current.Members)
}

// RecordPRPreviewVerification commits the evidence and its GitHub outbox
// update only while the preview still pins the requested head and deployment.
func (s *PgStore) RecordPRPreviewVerification(ctx context.Context, accountID string, set PRPreviewSet, result api.PreviewVerificationResponse) error {
	return recordPRPreviewVerification(ctx, s.pool, accountID, set, result, nil)
}

func recordPRPreviewVerification(ctx context.Context, db sqlc.DBTX, accountID string, set PRPreviewSet, result api.PreviewVerificationResponse, repair *PromotionRepairPreviewProof) error {
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	var repairData []byte
	if repair != nil {
		repairData, err = json.Marshal(repair)
		if err != nil {
			return err
		}
	}
	rootCommit := set.MemberCommit(set.RootAppID)
	// GitHub check updates are keyed by a deployment's source commit. For a
	// reused root, enqueue the current PR head using a member built at that head.
	tag, err := db.Exec(ctx, `
		with selected as (
		  select p.response_verification,
		         case when $11::text = p.commit_sha then $6::uuid else (
		           select d.id from deployments d
		            where d.app_id::text = any(p.member_app_ids) and d.kind = 'preview'
		              and d.commit_sha = p.commit_sha and d.deleted_at is null
		              and (p.member_pins_head is distinct from p.commit_sha
		                   or coalesce(p.member_pins ->> d.app_id::text, p.commit_sha) = p.commit_sha)
		            order by d.created_at desc, d.id desc limit 1
		         ) end as check_deployment_id
		    from pr_preview_sets p
		   where p.account_id = $1::uuid and p.installation_id = $2 and p.repo_full_name = $3 and p.pr_number = $4
		     and p.root_app_id = $5::uuid and p.commit_sha = $8 and p.closed_at is null and p.setup_error is null
		     and p.member_app_ids @> array[$5::uuid::text]
		     and ($10::jsonb is null or (p.member_app_ids = array[$5::uuid::text]
		          and coalesce(p.branch_fallback, '') = '' and $11::text = p.commit_sha))
		     and (case when p.member_pins_head = p.commit_sha
		               then coalesce(p.member_pins ->> ($5::uuid::text), p.commit_sha)
		               else p.commit_sha end) = $11::text
		     and exists (select 1 from apps a where a.id = p.root_app_id and a.slug = $9
		                 and a.preview_pr_state = 'open' and a.deleted_at is null
		                 and ($10::jsonb is null or (a.require_authn and a.preview_of_slug = $10->>'app'
		                      and a.preview_pr_number = p.pr_number)))
		     and exists (
		       select 1 from (
		         select d.id, d.status, d.deleted_at from deployments d
		          where d.app_id = p.root_app_id and d.kind = 'preview' and d.commit_sha = $11::text
		          order by d.created_at desc, d.id desc limit 1
		       ) latest where latest.id = $6::uuid and latest.status = 'live' and latest.deleted_at is null
		     )
		   for update
		), recorded as (
		  update pr_preview_sets p set response_verification = $7::jsonb
		    from selected
		   where p.account_id = $1::uuid and p.installation_id = $2 and p.repo_full_name = $3 and p.pr_number = $4
		     and selected.check_deployment_id is not null
		   returning p.root_app_id, selected.response_verification as previous, selected.check_deployment_id
		), retained as (
		  update deployments d
		     set stage_state = coalesce(d.stage_state, '{}'::jsonb)
			         || case
			              when d.id = $6::uuid and $11::text = $8 then jsonb_build_object('preview_verification', $7::jsonb)
			              when d.id::text = recorded.previous->>'deployment_id' and d.commit_sha = recorded.previous->>'commit_sha'
			                and recorded.previous->>'root_slug' = $9 and d.stage_state->'preview_verification' is null
			              then jsonb_build_object('preview_verification', recorded.previous)
			              else '{}'::jsonb end
			         || case when d.id = $6::uuid and $11::text <> $8 then
			              jsonb_build_object('preview_verifications_by_head',
			                coalesce(d.stage_state->'preview_verifications_by_head', '{}'::jsonb) || jsonb_build_object($8::text, $7::jsonb))
			              else '{}'::jsonb end
		         || case
		              when d.id = $6::uuid and $10::jsonb is not null
		                then jsonb_build_object('promotion_repair_preview', $10::jsonb)
		              -- A manual replay of this same repair can refresh its verdict.
		              when d.id = $6::uuid and d.stage_state #>> '{promotion_repair_preview,response,commit_sha}' = $8
		                and d.stage_state #>> '{promotion_repair_preview,response,deployment_id}' = $6::uuid::text
		                and d.stage_state #>> '{promotion_repair_preview,response,checked_path}' = $7::jsonb->>'checked_path'
		                then jsonb_build_object('promotion_repair_preview',
		                  jsonb_set(d.stage_state->'promotion_repair_preview', '{response}', $7::jsonb))
		              else '{}'::jsonb end
		    from recorded
		   where d.app_id = recorded.root_app_id and d.kind = 'preview'
		     and (d.id = $6::uuid or (d.id::text = recorded.previous->>'deployment_id'
		          and d.commit_sha = recorded.previous->>'commit_sha' and recorded.previous->>'root_slug' = $9
		          and d.stage_state->'preview_verification' is null))
		)
		insert into github_check_updates (deployment_id)
		select check_deployment_id from recorded
		on conflict (deployment_id) do update
		  set generation = github_check_updates.generation + 1, status = 'pending', attempts = 0,
		      next_attempt_at = now(), last_error = '', processed_at = null, updated_at = now()`,
		accountID, set.InstallationID, set.RepoFullName, set.PRNumber, set.RootAppID,
		result.DeploymentID, data, result.CommitSHA, result.RootSlug, repairData, rootCommit)
	if err != nil {
		return fmt.Errorf("state: record preview verification: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

func (m *MemStore) RecordPRPreviewVerification(_ context.Context, accountID string, set PRPreviewSet, result api.PreviewVerificationResponse) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.recordPRPreviewVerificationLocked(accountID, set, result)
}

func (m *MemStore) RecordReadyPRPreviewVerification(_ context.Context, accountID string, expected PRPreviewEnvironment, result api.PreviewVerificationResponse) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	current, err := m.prPreviewEnvironmentLocked(expected.Set.RootAppID, false)
	if err != nil {
		return err
	}
	// MemStore does not run environment browser workflows.
	if previewVerificationRequiresBrowser(current.Set) || !samePreviewVerificationSelection(expected, current) {
		return ErrConflict
	}
	return m.recordPRPreviewVerificationLocked(accountID, current.Set, result)
}

func (m *MemStore) recordPRPreviewVerificationLocked(accountID string, set PRPreviewSet, result api.PreviewVerificationResponse) error {
	key := accountID + "\x00" + previewSetKey(set.InstallationID, set.RepoFullName, set.PRNumber)
	current := m.previewSets[key].copyForRead()
	root := m.apps[set.RootAppID]
	if current.RootAppID != set.RootAppID || current.Closed || current.SetupError != "" ||
		current.CommitSHA != result.CommitSHA || current.MemberCommit(root.ID) != set.MemberCommit(root.ID) ||
		root.Slug != result.RootSlug || root.PreviewPrState != PreviewPrStateOpen || root.Status == AppDeleted {
		return ErrConflict
	}
	rootCommit := current.MemberCommit(root.ID)
	latest := m.previewDeploymentForCommitLocked(root.ID, rootCommit)
	if latest.ID != result.DeploymentID || latest.Status != DeployLive {
		return ErrConflict
	}
	reusedRoot := rootCommit != current.CommitSHA
	if reusedRoot {
		// The current check needs a build on this head to publish its verdict.
		hasCurrentBuild := false
		for _, appID := range current.MemberAppIDs {
			if current.MemberCommit(appID) == current.CommitSHA && m.previewDeploymentForCommitLocked(appID, current.CommitSHA).ID != "" {
				hasCurrentBuild = true
				break
			}
		}
		if !hasCurrentBuild {
			return ErrConflict
		}
	}
	// Preserve the stored pin generation, which copyForRead omits.
	stored := m.previewSets[key]
	if prior := stored.ResponseVerification; prior.DeploymentID != "" && (prior.DeploymentID != latest.ID || reusedRoot) {
		old := m.deployments[prior.DeploymentID]
		if old.AppID == root.ID && old.Kind == DeploymentKindPreview && prior.Matches(root.Slug, old.CommitSHA, old.ID) {
			if err := m.retainPreviewVerificationLocked(old, prior, false); err != nil {
				return err
			}
		}
	}
	if err := m.retainPreviewVerificationLocked(m.deployments[latest.ID], result, true); err != nil {
		return err
	}
	stored.ResponseVerification = result
	m.previewSets[key] = stored
	return nil
}

// ReusedPRPreviewVerification returns the receipt checked at a PR head for
// which this deployment was selected, with the original build's proof intact.
func ReusedPRPreviewVerification(dep Deployment, slug, head string) *api.PreviewVerificationResponse {
	var stage StageState
	if head == dep.CommitSHA || json.Unmarshal(dep.StageState, &stage) != nil {
		return nil
	}
	proof := stage.PreviewVerificationsByHead[head]
	if !proof.Matches(slug, head, dep.ID) {
		return nil
	}
	return &proof
}

func (m *MemStore) retainPreviewVerificationLocked(dep Deployment, result api.PreviewVerificationResponse, replace bool) error {
	var stage map[string]json.RawMessage
	if len(dep.StageState) != 0 {
		if err := json.Unmarshal(dep.StageState, &stage); err != nil {
			return err
		}
	}
	if !replace && stage["preview_verification"] != nil {
		return nil
	}
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	if stage == nil {
		stage = make(map[string]json.RawMessage)
	}
	if result.CommitSHA == dep.CommitSHA {
		stage["preview_verification"] = data
	} else {
		heads := make(map[string]json.RawMessage)
		if raw := stage["preview_verifications_by_head"]; len(raw) != 0 {
			if err := json.Unmarshal(raw, &heads); err != nil {
				return err
			}
		}
		heads[result.CommitSHA] = data
		stage["preview_verifications_by_head"], err = json.Marshal(heads)
		if err != nil {
			return err
		}
	}
	dep.StageState, err = json.Marshal(stage)
	if err == nil {
		m.deployments[dep.ID] = dep
	}
	return err
}
