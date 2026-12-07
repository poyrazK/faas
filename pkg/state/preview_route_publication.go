package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/githubscope"
)

type PRPreviewRoutePublicationStore interface {
	RecordPRPreviewRoutePublication(context.Context, string, PRPreviewSet, api.PreviewRouteComparison) error
}

// PreviewRoutePublicationRecord is the approved metadata needed by the check
// worker. Request paths, route digests, bodies and logs never enter it.
type PreviewRoutePublicationRecord struct {
	Lookup       api.PreviewRouteComparisonLookup `json:"lookup"`
	BeforeCommit string                           `json:"before_commit"`
	BeforeStatus int                              `json:"before_status"`
	AfterStatus  int                              `json:"after_status"`
	AttemptID    string                           `json:"attempt_id"`
	api.PreviewRoutePublication
}

func previewRoutePublicationKey(lookup api.PreviewRouteComparisonLookup) string {
	return lookup.Before.RequestID + "-" + lookup.After.RequestID
}

func (r PreviewRoutePublicationRecord) Key() string {
	return previewRoutePublicationKey(r.Lookup)
}

type previewRouteStage struct {
	Publications map[string]PreviewRoutePublicationRecord `json:"preview_route_publications"`
	Generation   int64                                    `json:"preview_route_check_generation"`
}

func parsePreviewRouteStage(raw json.RawMessage) previewRouteStage {
	var stages previewRouteStage
	_ = json.Unmarshal(raw, &stages)
	return stages
}

func (d Deployment) PreviewRoutePublications() ([]PreviewRoutePublicationRecord, int64) {
	stages := parsePreviewRouteStage(d.StageState)
	records := make([]PreviewRoutePublicationRecord, 0, len(stages.Publications))
	for _, key := range slices.Sorted(maps.Keys(stages.Publications)) {
		records = append(records, stages.Publications[key])
	}
	return records, stages.Generation
}

func (d Deployment) PreviewRoutePublication(lookup api.PreviewRouteComparisonLookup) *api.PreviewRoutePublication {
	record, ok := parsePreviewRouteStage(d.StageState).Publications[previewRoutePublicationKey(lookup)]
	if !ok || record.Lookup != lookup {
		return nil
	}
	receipt := record.PreviewRoutePublication
	if d.Status != DeployLive && (receipt.Status == apihostingreceipt.PreviewFixPublicationQueued ||
		receipt.Status == apihostingreceipt.PreviewFixPublicationRetry) {
		return &api.PreviewRoutePublication{Status: apihostingreceipt.PreviewFixPublicationSuperseded}
	}
	return &receipt
}

func (s *PgStore) RecordPRPreviewRoutePublication(ctx context.Context, accountID string, set PRPreviewSet, comparison api.PreviewRouteComparison) error {
	before, after := comparison.Before, comparison.After
	if !comparison.Recovered || before.PreviewRequestLookup.Validate() != nil || after.PreviewRequestLookup.Validate() != nil ||
		before.App != after.App || before.WorkloadApp != after.WorkloadApp || before.DeploymentID == after.DeploymentID ||
		before.RequestID == after.RequestID || before.HTTPStatus < 400 || before.HTTPStatus > 599 ||
		after.HTTPStatus < 200 || after.HTTPStatus >= 300 || !api.ValidSourceConfigurationCommit(before.CommitSHA) || after.CommitSHA != set.CommitSHA {
		return ErrConflict
	}
	record := PreviewRoutePublicationRecord{
		Lookup:       api.PreviewRouteComparisonLookup{Before: before.PreviewRequestLookup, After: after.PreviewRequestLookup},
		BeforeCommit: before.CommitSHA, BeforeStatus: before.HTTPStatus, AfterStatus: after.HTTPStatus,
		AttemptID: uuid.NewString(), PreviewRoutePublication: api.PreviewRoutePublication{Status: apihostingreceipt.PreviewFixPublicationQueued},
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	checkName := "gregale-preview / " + githubscope.Tag(githubscope.WithAccount(ctx, accountID))
	// Lock the current PR set before locking the selected deployment. Both
	// identities must still point to the same live release and pinned check.
	var selected string
	err = tx.QueryRow(ctx, `
		select p.root_app_id::text from pr_preview_sets p
		where p.account_id = $1::uuid and p.installation_id = $2 and p.repo_full_name = $3 and p.pr_number = $4
		  and p.root_app_id = $5::uuid and p.commit_sha = $6 and p.closed_at is null
		  and p.setup_error is null and coalesce(p.branch_fallback,'') = ''
		  and exists (select 1 from github_check_runs c where c.repo_full_name = p.repo_full_name
		              and c.commit_sha = p.commit_sha and c.check_name = $7 and c.check_run_id > 0)
		  and exists (select 1 from deployments d join apps a on a.id = d.app_id
		              join apps root on root.id = p.root_app_id
		              where d.id = $8::uuid and a.account_id = p.account_id and root.account_id = p.account_id
		                and a.org_id is not distinct from root.org_id and a.project_id is not distinct from root.project_id
		                and root.preview_pr_state = 'open' and root.deleted_at is null
		                and a.preview_pr_state = 'open' and a.deleted_at is null and a.preview_of_slug = $9
		                and a.preview_pr_number = p.pr_number and p.member_app_ids @> array[a.id::text]
		                and (p.member_pins_head is distinct from p.commit_sha
		                     or coalesce(p.member_pins ->> a.id::text, p.commit_sha) = p.commit_sha)
		                and d.id = (select latest.id from deployments latest
		                            where latest.app_id = a.id and latest.kind = 'preview' and latest.commit_sha = p.commit_sha
		                            order by latest.created_at desc, latest.id desc limit 1))
		for update of p`, accountID, set.InstallationID, set.RepoFullName, set.PRNumber, set.RootAppID, after.CommitSHA,
		checkName, after.DeploymentID, after.WorkloadApp).Scan(&selected)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return fmt.Errorf("state: pin route publication: %w", err)
	}
	var raw json.RawMessage
	err = tx.QueryRow(ctx, `
		select d.stage_state from deployments d where d.id = $1::uuid and d.kind = 'preview'
		  and d.commit_sha = $2 and d.pr_number = $3 and d.scope = 'default' and d.status = 'live' and d.deleted_at is null
		  and exists (select 1 from deployments prior where prior.id = $4::uuid and prior.app_id = d.app_id
		              and prior.kind = 'preview' and prior.pr_number = d.pr_number and prior.scope = d.scope and prior.commit_sha = $5)
		for update of d`, after.DeploymentID, after.CommitSHA, set.PRNumber, before.DeploymentID, before.CommitSHA).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrConflict
	}
	if err != nil {
		return fmt.Errorf("state: lock route publication deployment: %w", err)
	}
	stage := parsePreviewRouteStage(raw)
	switch stage.Publications[record.Key()].Status {
	case apihostingreceipt.PreviewFixPublicationQueued, apihostingreceipt.PreviewFixPublicationPublished:
		return nil
	case apihostingreceipt.PreviewFixPublicationSuperseded:
		return ErrConflict
	}
	var previousGeneration int64
	var previousState string
	err = tx.QueryRow(ctx, `select generation, status from github_check_updates where deployment_id = $1::uuid for update`,
		after.DeploymentID).Scan(&previousGeneration, &previousState)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	outputOnly := previousState == "" || previousState == "succeeded" || previousGeneration == stage.Generation
	var generation int64
	err = tx.QueryRow(ctx, `
		insert into github_check_updates (deployment_id) values ($1::uuid)
		on conflict (deployment_id) do update
		  set generation = github_check_updates.generation + 1, status = 'pending', attempts = 0,
		      next_attempt_at = now(), last_error = '', processed_at = null, updated_at = now()
		returning generation`, after.DeploymentID).Scan(&generation)
	if err != nil {
		return err
	}
	if !outputOnly {
		generation = 0
	}
	payload, err := json.Marshal(record)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		update deployments set stage_state = coalesce(stage_state, '{}'::jsonb) || jsonb_build_object(
		    'preview_route_check_generation', $4::bigint,
		    'preview_route_publications', coalesce(stage_state->'preview_route_publications', '{}'::jsonb)
		        || jsonb_build_object($2::text, $3::jsonb))
		where id = $1::uuid`, after.DeploymentID, record.Key(), payload, generation)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PgStore) FinishPRPreviewRoutePublication(ctx context.Context, deploymentID, key, attemptID, status, checkURL string) error {
	raw, err := previewFixPublicationResult(attemptID, status, checkURL)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		update deployments set stage_state = jsonb_set(stage_state, array['preview_route_publications', $2::text],
		    stage_state #> array['preview_route_publications', $2::text] || $4::jsonb)
		where id = $1::uuid and kind = 'preview'
		  and stage_state #>> array['preview_route_publications', $2::text, 'attempt_id'] = $3
		  and stage_state #>> array['preview_route_publications', $2::text, 'status'] in ('queued','retry_available')`,
		deploymentID, key, attemptID, raw)
	return err
}
