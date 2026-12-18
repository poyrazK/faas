package state

import "context"

type ReleaseRebuildSelector struct {
	VisibleAppIDs []string
	DeploymentID  string
	Repository    string
	PullRequest   int
	RebuildID     string
	PreviewHead   string
	// ExactTarget means the deployment is itself a rebuild. Only receipts
	// for its original deployment can match its derived deployment ID.
	ExactTarget bool
}

type ReleaseRebuildReference struct {
	AppID, OriginalID, RebuildID string
}

type ReleaseRebuildLookupStore interface {
	FindReleaseRebuilds(context.Context, ReleaseRebuildSelector, int) ([]ReleaseRebuildReference, error)
}

func (s *PgStore) FindReleaseRebuilds(ctx context.Context, q ReleaseRebuildSelector, limit int) ([]ReleaseRebuildReference, error) {
	rows, err := s.pool.Query(ctx, `
		with origins as (
		  select d.id from deployments d
		  where d.id=nullif($2,'')::uuid and d.app_id=any($1::uuid[]) and d.scope='default'
		  union
		  select d.id from pr_preview_production_reviews pr
		  join deployments d on d.id=pr.candidate_deployment_id and d.app_id=pr.app_id and d.scope='default'
		  where pr.app_id=any($1::uuid[]) and lower(pr.repository)=lower($3) and pr.pr_number=$4
		  union
		  select original.id
		  from deployment_promotion_receipts p
		  join deployments d on d.id=p.deployment_id and d.app_id=p.app_id and d.scope='default'
		  join deployments original on original.id::text=d.stage_state->'rebuild'->>'original_deployment_id'
		    and original.app_id=d.app_id and original.scope='default'
		  where p.app_id=any($1::uuid[]) and p.scope='default' and p.repair_draft is not null
		    and ((lower(p.repair_draft->>'repository')=lower($3) and p.repair_draft->>'pr_number'=$4::integer::text)
		      or (not $6 and exists (
		        select 1 from pr_preview_production_reviews pr
		        where pr.candidate_deployment_id=nullif($2,'')::uuid and pr.app_id=p.app_id
		          and lower(pr.repository)=lower(p.repair_draft->>'repository')
		          and pr.pr_number::text=p.repair_draft->>'pr_number'
		          and pr.preview_commit_sha=p.repair_draft->>'fix_commit'
		      )))
		)
		select d.app_id::text, r.deployment_id::text, r.id::text
		from origins o join deployment_rebuilds r on r.deployment_id=o.id
		join deployments d on d.id=o.id and d.app_id=any($1::uuid[])
		where (r.started_at is not null or r.id=nullif($5,'')::uuid)
		  and ($5='' or r.id=nullif($5,'')::uuid)
		order by r.started_at desc nulls last, r.id
		limit case when $6 then null else $7::integer end`,
		q.VisibleAppIDs, q.DeploymentID, q.Repository, q.PullRequest, q.RebuildID, q.ExactTarget, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReleaseRebuildReference
	for rows.Next() {
		var ref ReleaseRebuildReference
		if err := rows.Scan(&ref.AppID, &ref.OriginalID, &ref.RebuildID); err != nil {
			return nil, err
		}
		out = append(out, ref)
	}
	return out, rows.Err()
}
