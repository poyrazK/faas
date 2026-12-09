package state

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/githubscope"
)

type PRPreviewFixPublicationStore interface {
	RecordPRPreviewFixPublication(context.Context, string, PRPreviewSet, apihostingreceipt.PreviewFixRequest) error
}

type previewFixPublicationAttempt struct {
	apihostingreceipt.PreviewFixPublication
	AttemptID string `json:"attempt_id,omitempty"`
}

func (d Deployment) PublishedPreviewFixBaseline() string {
	var stages StageState
	if d.Kind == DeploymentKindPreview && json.Unmarshal(d.StageState, &stages) == nil &&
		api.ValidDeploymentResponseCheckID(stages.PreviewFixFailedDeploymentID) {
		return stages.PreviewFixFailedDeploymentID
	}
	return ""
}

func (d Deployment) PreviewFixPublicationAttemptID() string {
	var stages struct {
		Publication previewFixPublicationAttempt `json:"preview_fix_publication"`
	}
	if json.Unmarshal(d.StageState, &stages) != nil {
		return ""
	}
	return stages.Publication.AttemptID
}

func ComparePRPreviewFix(slug string, appID string, pr int, before, after Deployment) (apihostingreceipt.PreviewFixComparison, error) {
	for _, dep := range []Deployment{before, after} {
		if dep.AppID != appID || dep.Kind != DeploymentKindPreview || dep.PRNumber != pr ||
			(dep.Scope != "" && dep.Scope != api.DefaultEnvScope) || !api.ValidDeploymentResponseCheckID(dep.ID) ||
			!api.ValidSourceConfigurationCommit(dep.CommitSHA) {
			return apihostingreceipt.PreviewFixComparison{}, ErrNotFound
		}
	}
	if before.ID == after.ID || before.Status != DeployFailed {
		return apihostingreceipt.PreviewFixComparison{}, ErrConflict
	}
	asReceipt := func(d Deployment) api.DeploymentResponse {
		return api.DeploymentResponse{ID: d.ID, AppID: d.AppID, Kind: string(d.Kind), Status: string(d.Status),
			CommitSHA: d.CommitSHA, PRNumber: d.PRNumber, StageState: d.StageState, APIHostingReceipt: d.APIHostingReceipt,
			BuildID: d.BuildID, ErrorCode: d.ErrorCode, Error: d.Error, ErrorRelevantLogs: d.ErrorRelevantLogs,
			SourceURL: d.SourceURL, SourceRoot: d.SourceRoot}
	}
	return apihostingreceipt.CompareRecordedPreviewFix(slug, asReceipt(before), asReceipt(after)), nil
}

// ComparePRPreviewWorkloadFix binds publication evidence to its recorded PR
// set. Multi-workload repair starts with build comparisons.
func ComparePRPreviewWorkloadFix(slug string, set PRPreviewSet, before, after Deployment) (apihostingreceipt.PreviewFixComparison, error) {
	if !slices.Contains(set.MemberAppIDs, after.AppID) {
		return apihostingreceipt.PreviewFixComparison{}, ErrConflict
	}
	comparison, err := ComparePRPreviewFix(slug, after.AppID, set.PRNumber, before, after)
	if err != nil || !comparison.Verified() {
		return comparison, ErrConflict
	}
	if comparison.Outcome == apihostingreceipt.PreviewBuildFixVerified {
		repo, pinned := apihostingreceipt.PinnedPreviewRepository(api.DeploymentResponse{SourceURL: before.SourceURL, CommitSHA: before.CommitSHA})
		if !pinned || !strings.EqualFold(repo, set.RepoFullName) {
			return comparison, ErrConflict
		}
	} else if len(set.MemberAppIDs) != 1 || set.RootAppID != after.AppID {
		return comparison, ErrConflict
	}
	return comparison, nil
}

// RecordPRPreviewFixPublication pins the reviewed pair and queues its existing
// GitHub check in one transaction. The current-set lock fences a head change.
func (s *PgStore) RecordPRPreviewFixPublication(ctx context.Context, accountID string, set PRPreviewSet, req apihostingreceipt.PreviewFixRequest) error {
	return s.recordPRPreviewFixPublication(ctx, accountID, set, req, false)
}

func (s *PgStore) recordPRPreviewFixPublication(ctx context.Context, accountID string, set PRPreviewSet, req apihostingreceipt.PreviewFixRequest, automatic bool) error {
	if req.Validate() != nil || req.FixDeploymentID == "" {
		return ErrConflict
	}
	before, err := s.DeploymentByID(ctx, req.FailedDeploymentID)
	if err != nil {
		return err
	}
	after, err := s.DeploymentByID(ctx, req.FixDeploymentID)
	if err != nil {
		return err
	}
	comparison, err := ComparePRPreviewWorkloadFix("", set, before, after)
	if err != nil || after.CommitSHA != req.FixCommitSHA {
		return ErrConflict
	}
	// Match the account-scoped name used by the deployment check worker.
	checkName := "gregale-preview / " + githubscope.Tag(githubscope.WithAccount(ctx, accountID))
	attempt := uuid.NewString()
	var recorded bool
	err = s.pool.QueryRow(ctx, `
		with selected as (
		  select $12::uuid as app_id from pr_preview_sets p
		   where p.account_id = $1::uuid and p.installation_id = $2 and p.repo_full_name = $3 and p.pr_number = $4
		     and p.root_app_id = $5::uuid and p.commit_sha = $8 and p.closed_at is null
		     and p.setup_error is null and coalesce(p.branch_fallback,'') = ''
		     and p.member_app_ids @> array[$12::uuid::text]
		     and ($13::boolean or (p.root_app_id = $12::uuid and p.member_app_ids = array[$12::uuid::text]))
		     and (p.member_pins_head is distinct from p.commit_sha
		          or coalesce(p.member_pins ->> ($12::uuid::text), p.commit_sha) = p.commit_sha)
		     and exists (select 1 from apps a join apps root on root.id = p.root_app_id
		                 where a.id = $12::uuid and a.account_id = p.account_id
		                   and a.project_id is not distinct from root.project_id and a.org_id is not distinct from root.org_id
		                   and root.account_id = a.account_id and root.deleted_at is null and root.preview_pr_state = 'open'
		                   and a.preview_pr_number = p.pr_number and a.preview_pr_state = 'open' and a.deleted_at is null)
		     and exists (select 1 from github_check_runs c where c.repo_full_name = p.repo_full_name
		                 and c.commit_sha = p.commit_sha and c.check_name = $9 and c.check_run_id > 0)
		     and (not $11::boolean or exists (select 1 from pr_preview_fix_tracks t
		                 where t.app_id = $12::uuid and t.failed_deployment_id = $7::text::uuid
		                   and t.fix_commit_sha = $8 and t.fix_deployment_id = $6::uuid and t.publication_status = 'waiting_for_verification'))
		     and $6::uuid = (select d.id from deployments d
		           where d.app_id = $12::uuid and d.kind = 'preview' and d.commit_sha = p.commit_sha
		           order by d.created_at desc, d.id desc limit 1)
		   for update of p
		), recorded as (
		  update deployments d set stage_state = jsonb_set(jsonb_set(coalesce(d.stage_state, '{}'::jsonb),
		        '{preview_fix_failed_deployment_id}', to_jsonb($7::text)), '{preview_fix_publication}',
		        case when d.stage_state #>> '{preview_fix_publication,status}' in ('queued', 'published')
		             then d.stage_state->'preview_fix_publication'
		             else jsonb_build_object('status', 'queued', 'attempt_id', $10::text) end)
		   from selected
		   where d.id = $6::uuid and d.app_id = selected.app_id and d.kind = 'preview'
		     and d.commit_sha = $8 and d.pr_number = $4 and d.scope = 'default' and d.status = 'live'
		     and coalesce(d.stage_state->>'preview_fix_failed_deployment_id', $7::text) = $7::text
		     and coalesce(d.stage_state #>> '{preview_fix_publication,status}', '') <> 'superseded'
		     and exists (select 1 from deployments prior where prior.id = $7::text::uuid and prior.app_id = d.app_id
		                 and prior.kind = 'preview' and prior.pr_number = d.pr_number and prior.scope = d.scope and prior.status = 'failed')
		   returning d.id, d.stage_state #>> '{preview_fix_publication,attempt_id}' as attempt_id
		), queued as (
		  insert into github_check_updates (deployment_id)
		  select id from recorded where attempt_id = $10
		  on conflict (deployment_id) do update
		    set generation = github_check_updates.generation + 1, status = 'pending', attempts = 0,
		        next_attempt_at = now(), last_error = '', processed_at = null, updated_at = now()
		), handed_off as (
		  update pr_preview_fix_tracks t set publication_status = 'recorded', publication_next_attempt_at = null
		    from recorded where $11::boolean and t.app_id = $12::uuid and t.failed_deployment_id = $7::text::uuid
		      and t.fix_commit_sha = $8 and t.fix_deployment_id = recorded.id and t.publication_status = 'waiting_for_verification'
		)
		select exists(select 1 from recorded)`,
		accountID, set.InstallationID, set.RepoFullName, set.PRNumber, set.RootAppID,
		after.ID, before.ID, req.FixCommitSHA, checkName, attempt, automatic, after.AppID,
		comparison.Outcome == apihostingreceipt.PreviewBuildFixVerified).Scan(&recorded)
	if err != nil {
		return fmt.Errorf("state: record preview fix publication: %w", err)
	}
	if !recorded {
		return ErrConflict
	}
	return nil
}

func (m *MemStore) RecordPRPreviewFixPublication(_ context.Context, accountID string, set PRPreviewSet, req apihostingreceipt.PreviewFixRequest) error {
	if req.Validate() != nil || req.FixDeploymentID == "" {
		return ErrConflict
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := accountID + "\x00" + previewSetKey(set.InstallationID, set.RepoFullName, set.PRNumber)
	current := m.previewSets[key].copyForRead()
	root := m.apps[set.RootAppID]
	target := m.deployments[req.FixDeploymentID]
	workload := m.apps[target.AppID]
	if current.RootAppID != root.ID || root.ID == "" || current.Closed || current.SetupError != "" ||
		current.BranchFallback != "" || current.CommitSHA != req.FixCommitSHA ||
		!slices.Contains(current.MemberAppIDs, workload.ID) || current.MemberCommit(workload.ID) != req.FixCommitSHA ||
		workload.AccountID != accountID || workload.ProjectID != root.ProjectID || workload.OrgID != root.OrgID ||
		workload.PreviewPrNumber != current.PRNumber || workload.PreviewPrState != PreviewPrStateOpen || workload.Status == AppDeleted {
		return ErrConflict
	}
	latest := m.previewDeploymentForCommitLocked(workload.ID, req.FixCommitSHA)
	if latest.ID != req.FixDeploymentID || latest.Status != DeployLive {
		return ErrConflict
	}
	before := m.deployments[req.FailedDeploymentID]
	comparison, err := ComparePRPreviewWorkloadFix(workload.Slug, current, before, latest)
	if err != nil {
		return ErrConflict
	}
	if existing := latest.PublishedPreviewFixBaseline(); existing != "" && existing != before.ID {
		return ErrConflict
	}
	if receipt := comparison.Publication; receipt != nil {
		switch receipt.Status {
		case apihostingreceipt.PreviewFixPublicationQueued, apihostingreceipt.PreviewFixPublicationPublished:
			return nil
		case apihostingreceipt.PreviewFixPublicationSuperseded:
			return ErrConflict
		}
	}
	var stages map[string]json.RawMessage
	if err := json.Unmarshal(latest.StageState, &stages); err != nil || stages == nil {
		return ErrConflict
	}
	stages["preview_fix_failed_deployment_id"], _ = json.Marshal(before.ID)
	stages["preview_fix_publication"], _ = json.Marshal(previewFixPublicationAttempt{
		PreviewFixPublication: apihostingreceipt.PreviewFixPublication{Status: apihostingreceipt.PreviewFixPublicationQueued},
		AttemptID:             uuid.NewString(),
	})
	latest.StageState, _ = json.Marshal(stages)
	m.deployments[latest.ID] = latest
	return nil
}

// FinishPRPreviewFixPublication applies a provider result to the attempt that
// observed it. Concurrent retries and later check syncs preserve confirmations.
func (s *PgStore) FinishPRPreviewFixPublication(ctx context.Context, deploymentID, failedID, attemptID, status, checkURL string) error {
	raw, err := previewFixPublicationResult(attemptID, status, checkURL)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		update deployments
		   set stage_state = jsonb_set(stage_state, '{preview_fix_publication}', $4::jsonb)
		 where id = $1::uuid and kind = 'preview'
		   and stage_state->>'preview_fix_failed_deployment_id' = $2
		   and coalesce(stage_state #>> '{preview_fix_publication,attempt_id}', '') = $3
		   and coalesce(stage_state #>> '{preview_fix_publication,status}', 'queued') in ('queued', 'retry_available')`,
		deploymentID, failedID, attemptID, raw)
	if err != nil {
		return fmt.Errorf("state: record preview fix publication result: %w", err)
	}
	return nil
}

func (m *MemStore) FinishPRPreviewFixPublication(_ context.Context, deploymentID, failedID, attemptID, status, checkURL string) error {
	raw, err := previewFixPublicationResult(attemptID, status, checkURL)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	d := m.deployments[deploymentID]
	if d.PublishedPreviewFixBaseline() != failedID || d.PreviewFixPublicationAttemptID() != attemptID {
		return nil
	}
	current := apihostingreceipt.ReadPreviewFixPublication(d.StageState, failedID)
	if current == nil || (current.Status != apihostingreceipt.PreviewFixPublicationQueued && current.Status != apihostingreceipt.PreviewFixPublicationRetry) {
		return nil
	}
	var stages map[string]json.RawMessage
	if err := json.Unmarshal(d.StageState, &stages); err != nil {
		return err
	}
	stages["preview_fix_publication"] = raw
	d.StageState, _ = json.Marshal(stages)
	m.deployments[d.ID] = d
	return nil
}

func previewFixPublicationResult(attemptID, status, checkURL string) (json.RawMessage, error) {
	result := previewFixPublicationAttempt{AttemptID: attemptID,
		PreviewFixPublication: apihostingreceipt.PreviewFixPublication{Status: status}}
	switch status {
	case apihostingreceipt.PreviewFixPublicationPublished:
		if !apihostingreceipt.ValidPreviewFixGitHubCheckURL(checkURL) {
			return nil, ErrConflict
		}
		now := time.Now().UTC()
		result.GitHubCheckURL, result.PublishedAt = checkURL, &now
	case apihostingreceipt.PreviewFixPublicationRetry, apihostingreceipt.PreviewFixPublicationSuperseded:
	default:
		return nil, ErrConflict
	}
	return json.Marshal(result)
}
