package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewset"
)

// PreviewBrowserSelection binds a run to the PR head and the exact releases,
// including releases pinned to older commits.
type PreviewBrowserSelection struct {
	Set         PRPreviewSet
	Workloads   []api.PreviewBrowserWorkload
	Deployments map[string]string
	SHA         string
}

func SelectPreviewBrowserWorkloads(set PRPreviewSet, members []previewset.Member) PreviewBrowserSelection {
	selection := PreviewBrowserSelection{Set: set}
	if set.Closed || set.SetupError != "" || set.BranchFallback != "" || set.BrowserSpec == "" ||
		len(members) == 0 || len(members) != len(set.MemberAppIDs) {
		return selection
	}
	deployments := make(map[string]string, len(members))
	workloads := make([]api.PreviewBrowserWorkload, 0, len(members))
	for _, member := range members {
		if member.PreviewState != PreviewPrStateOpen || member.DeploymentStatus != string(DeployLive) ||
			!api.ValidDeploymentResponseCheckID(member.DeploymentID) || !api.ValidAppSlug(member.PreviewOfSlug) ||
			!api.ValidPreviewAppSlug(member.Slug) {
			return selection
		}
		deployments[member.AppID] = member.DeploymentID
		workloads = append(workloads, api.PreviewBrowserWorkload{Workload: member.WorkloadName,
			ParentApp: member.PreviewOfSlug, Preview: member.Slug, DeploymentID: member.DeploymentID,
			CommitSHA: set.MemberCommit(member.AppID)})
	}
	// JSON sorts map keys, so membership order cannot change the identity.
	identity, _ := json.Marshal(struct {
		Spec        string
		Deployments map[string]string
		Generation  string `json:",omitempty"`
	}{set.BrowserSpec, deployments, set.BrowserGeneration})
	digest := sha256.Sum256(identity)
	selection.Workloads, selection.Deployments, selection.SHA = workloads, deployments, hex.EncodeToString(digest[:])
	return selection
}

type PreviewEnvironmentBrowserStore interface {
	CurrentPreviewEnvironmentBrowserCheck(context.Context, PreviewBrowserSelection) (*api.PreviewBrowserCheck, error)
	PreviewEnvironmentBrowserCheck(context.Context, string, string) (*api.PreviewBrowserCheck, error)
	RecordPreviewEnvironmentBrowserCheck(context.Context, PreviewBrowserSelection, int64, api.PreviewBrowserCheck, []PreviewBrowserGrant) (api.PreviewBrowserCheck, error)
}

func (s *PgStore) CurrentPreviewEnvironmentBrowserCheck(ctx context.Context, selection PreviewBrowserSelection) (*api.PreviewBrowserCheck, error) {
	if selection.SHA == "" {
		return nil, nil
	}
	return readPublicPreviewEnvironmentBrowserCheck(s.pool.QueryRow(ctx, `
        select report, expires_at from pr_preview_environment_browser_checks
        where root_app_id = $1 and commit_sha = $2 and selection_sha = $3
        order by created_at desc, id desc limit 1`, selection.Set.RootAppID, selection.Set.CommitSHA, selection.SHA))
}

func (s *PgStore) PreviewEnvironmentBrowserCheck(ctx context.Context, rootID, id string) (*api.PreviewBrowserCheck, error) {
	return readPublicPreviewEnvironmentBrowserCheck(s.pool.QueryRow(ctx, `
        select report, expires_at from pr_preview_environment_browser_checks
        where root_app_id = $1 and id = $2`, rootID, id))
}

func readPublicPreviewEnvironmentBrowserCheck(row pgx.Row) (*api.PreviewBrowserCheck, error) {
	check, err := readPreviewEnvironmentBrowserCheck(row)
	if check != nil && check.Outcome != api.PreviewBrowserCheckFailed {
		check.FailedRequest = nil
	}
	return check, err
}

func readPreviewEnvironmentBrowserCheck(row pgx.Row) (*api.PreviewBrowserCheck, error) {
	var raw []byte
	var expires time.Time
	if err := row.Scan(&raw, &expires); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var check api.PreviewBrowserCheck
	if err := json.Unmarshal(raw, &check); err != nil {
		return nil, err
	}
	if check.Outcome == api.PreviewBrowserCheckRunning && !expires.After(time.Now()) {
		check.Outcome = api.PreviewBrowserCheckFailed
		check.FirstFailure = "Browser check timed out"
		check.FailedRequest = nil
	}
	return &check, nil
}

// Lock the recorded PR and recheck its selection at the write boundary. A
// release from any member can trigger the run, even when the root was reused.
const lockPreviewEnvironmentBrowserSelection = `
    select p.root_app_id::text
    from pr_preview_sets p
    join apps root on root.id = p.root_app_id
    join github_deploy_policies policy on policy.project_id = root.project_id and policy.account_id = root.account_id
    join github_deployments g on g.deployment_id = $6::uuid and g.github_deployment_id = $7
    join deployments anchor on anchor.id = g.deployment_id and anchor.commit_sha = p.commit_sha
    where p.installation_id = $1 and p.repo_full_name = $2 and p.pr_number = $3
      and p.root_app_id = $4 and p.commit_sha = $5 and p.closed_at is null and p.setup_error is null
      and p.branch_fallback is null and policy.preview_browser_spec = $8
      and $9::jsonb ->> anchor.app_id::text = anchor.id::text
      and $9::jsonb = (
        select jsonb_object_agg(member.app_id, latest.id::text)
        from unnest(p.member_app_ids) member(app_id)
        join apps a on a.id = member.app_id::uuid
          and a.account_id = root.account_id and a.project_id = root.project_id
          and a.preview_pr_number = p.pr_number and a.preview_pr_state = 'open'
          and a.deleted_at is null and (a.preview_expires_at is null or a.preview_expires_at > now())
        join lateral (
          select d.id, d.status, d.deleted_at from deployments d where d.app_id = a.id and d.kind = 'preview'
            and d.pr_number = p.pr_number and d.scope = 'default'
            and d.commit_sha = case when p.member_pins_head = p.commit_sha
                then coalesce(p.member_pins ->> member.app_id, p.commit_sha) else p.commit_sha end
          order by d.created_at desc, d.id desc limit 1
        ) latest on latest.status = 'live' and latest.deleted_at is null
      )
      and cardinality(p.member_app_ids) = $10 and policy.preview_browser_generation = $11
    for update of p, policy`

func (s *PgStore) RecordPreviewEnvironmentBrowserCheck(ctx context.Context, selection PreviewBrowserSelection, providerID int64,
	check api.PreviewBrowserCheck, grants []PreviewBrowserGrant) (api.PreviewBrowserCheck, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return check, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	set := selection.Set
	var rootID string
	err = tx.QueryRow(ctx, lockPreviewEnvironmentBrowserSelection, set.InstallationID, set.RepoFullName,
		set.PRNumber, set.RootAppID, set.CommitSHA, check.DeploymentID, providerID, set.BrowserSpec,
		selection.Deployments, len(selection.Workloads), set.BrowserGeneration).Scan(&rootID)
	if errors.Is(err, pgx.ErrNoRows) {
		return check, ErrConflict
	}
	if err != nil {
		return check, err
	}
	current, err := readPreviewEnvironmentBrowserCheck(tx.QueryRow(ctx, `
        select report, expires_at from pr_preview_environment_browser_checks
        where root_app_id = $1 and commit_sha = $2 and selection_sha = $3
        order by created_at desc, id desc limit 1 for update`, rootID, set.CommitSHA, selection.SHA))
	if err != nil {
		return check, err
	}
	if len(grants) > 0 {
		check, err = beginPreviewEnvironmentBrowserCheck(ctx, tx, selection, rootID, check, current, grants)
	} else {
		check, err = finishPreviewEnvironmentBrowserCheck(ctx, tx, check, current)
	}
	if err != nil {
		return check, err
	}
	_, err = tx.Exec(ctx, `insert into github_check_updates (deployment_id) values ($1)
        on conflict (deployment_id) do update
        set generation = github_check_updates.generation + 1, status = 'pending', attempts = 0,
        next_attempt_at = now(), last_error = '', processed_at = null, updated_at = now()`, check.DeploymentID)
	if err != nil {
		return check, err
	}
	return check, tx.Commit(ctx)
}

func beginPreviewEnvironmentBrowserCheck(ctx context.Context, tx pgx.Tx, selection PreviewBrowserSelection, rootID string,
	check api.PreviewBrowserCheck, current *api.PreviewBrowserCheck, grants []PreviewBrowserGrant) (api.PreviewBrowserCheck, error) {
	if current != nil {
		retry := current.WorkflowRunID == check.WorkflowRunID && check.RunAttempt > current.RunAttempt
		repeat := current.WorkflowRunID == check.WorkflowRunID && check.RunAttempt == current.RunAttempt &&
			current.DeploymentID == check.DeploymentID && current.Outcome == api.PreviewBrowserCheckRunning &&
			current.SpecSHA256 == check.SpecSHA256
		if !retry && !repeat {
			return check, ErrConflict
		}
		if repeat {
			check.ID = current.ID
		}
		// A new attempt immediately retires the previous attempt's grants.
		if _, err := tx.Exec(ctx, "delete from pr_preview_environment_browser_grants where check_id = $1", current.ID); err != nil {
			return check, err
		}
	}
	if check.ID == "" {
		check.ID = uuid.NewString()
	}
	expires := grants[0].ExpiresAt
	for _, grant := range grants {
		if grant.ExpiresAt.Before(expires) {
			expires = grant.ExpiresAt
		}
	}
	_, err := tx.Exec(ctx, `insert into pr_preview_environment_browser_checks
        (id, root_app_id, commit_sha, selection_sha, run_id, run_attempt, outcome, report, expires_at, trigger_deployment_id, policy_generation)
        values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
        on conflict (id) do update set report = excluded.report, expires_at = excluded.expires_at`,
		check.ID, rootID, check.CommitSHA, selection.SHA, check.WorkflowRunID, check.RunAttempt, check.Outcome, check, expires, check.DeploymentID, selection.Set.BrowserGeneration)
	if err != nil {
		return check, err
	}
	for _, grant := range grants {
		if _, err := tx.Exec(ctx, `insert into pr_preview_environment_browser_grants
            (check_id, deployment_id, token_digest, expires_at) values ($1, $2, $3, $4)`,
			check.ID, grant.DeploymentID, grant.TokenDigest, expires); err != nil {
			return check, err
		}
	}
	return check, nil
}

func finishPreviewEnvironmentBrowserCheck(ctx context.Context, tx pgx.Tx, check api.PreviewBrowserCheck, current *api.PreviewBrowserCheck) (api.PreviewBrowserCheck, error) {
	if current == nil || current.ID != check.ID || current.WorkflowRunID != check.WorkflowRunID ||
		current.RunAttempt != check.RunAttempt || current.DeploymentID != check.DeploymentID || current.SpecSHA256 != check.SpecSHA256 {
		return check, ErrConflict
	}
	if current.Outcome != api.PreviewBrowserCheckRunning {
		if current.Outcome == check.Outcome && current.FirstFailure == check.FirstFailure &&
			slices.Equal(current.ObservedWorkloads, check.ObservedWorkloads) {
			return *current, nil
		}
		return check, ErrConflict
	}
	if check.Outcome == api.PreviewBrowserCheckFailed {
		check.FailedRequest = current.FailedRequest
	}
	_, err := tx.Exec(ctx, "update pr_preview_environment_browser_checks set outcome = $2, report = $3 where id = $1", check.ID, check.Outcome, check)
	if err == nil {
		_, err = tx.Exec(ctx, "delete from pr_preview_environment_browser_grants where check_id = $1", check.ID)
	}
	return check, err
}

// ReadPreviewEnvironmentBrowserCheck evaluates the configured check after workload readiness. The browser
// workflow can acquire its grants as soon as those workload checks pass.
func ReadPreviewEnvironmentBrowserCheck(ctx context.Context, store PreviewEnvironmentBrowserStore, set PRPreviewSet,
	members []previewset.Member, result previewset.Result) (previewset.Result, *api.PreviewBrowserCheck, error) {
	if result.Phase != previewset.PhaseLive || set.Closed || set.BranchFallback != "" || set.BrowserSpec == "" {
		return result, nil, nil
	}
	selection := SelectPreviewBrowserWorkloads(set, members)
	var check *api.PreviewBrowserCheck
	if store != nil {
		var err error
		check, err = store.CurrentPreviewEnvironmentBrowserCheck(ctx, selection)
		if err != nil {
			return result, nil, err
		}
	}
	if set.BrowserAdvisory {
		return result, check, nil
	}
	switch {
	case check != nil && check.Outcome == api.PreviewBrowserCheckPassed:
	case check != nil && check.Outcome == api.PreviewBrowserCheckFailed:
		result.Phase, result.Summary = previewset.PhaseFailed, "The required preview browser check failed."
	default:
		result.Phase, result.Summary = previewset.PhaseBuilding, "Waiting for the required preview browser check."
	}
	return result, check, nil
}
