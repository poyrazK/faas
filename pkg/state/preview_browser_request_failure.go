package state

import (
	"context"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
)

// RecordPreviewBrowserRequestFailure is called by the gateway before an
// exact response is sent. The still-active grant identifies the run. Only the
// first observation is kept, and the check exposes it once the run fails.
func (s *PgStore) RecordPreviewBrowserRequestFailure(ctx context.Context, appID, deploymentID, digest string,
	lookup api.PreviewRequestURLLookup, status int) error {
	host, err := lookup.Host()
	if err != nil {
		return err
	}
	if lookup.URL != "https://"+host || len(lookup.AllowedAppIDs) != 0 ||
		status < http.StatusInternalServerError || status > 599 {
		return ErrConflict
	}
	_, err = s.pool.Exec(ctx, `
        with browser_request as (
            select b.id, jsonb_build_object(
                'workload', workload.value ->> 'workload',
                'workload_app', workload.value ->> 'parent_app',
                'deployment_id', d.id::text,
                'http_status', $5::integer,
                'lookup', $4::jsonb
            ) evidence
            from pr_preview_environment_browser_grants g
            join pr_preview_environment_browser_checks b on b.id = g.check_id
            join deployments d on d.id = g.deployment_id
            join pr_preview_sets p on p.root_app_id = b.root_app_id and p.commit_sha = b.commit_sha
                and p.closed_at is null and p.setup_error is null
            cross join lateral jsonb_array_elements(b.report -> 'workloads') workload(value)
            where d.app_id = $1 and d.id = $2 and d.kind = 'preview' and d.deleted_at is null
                and g.token_digest = $3 and g.expires_at > now()
                and workload.value ->> 'deployment_id' = d.id::text and p.member_app_ids @> array[d.app_id::text]
                and b.outcome = 'running' and b.expires_at > now()
        )
        update pr_preview_environment_browser_checks b
        set report = jsonb_set(b.report, '{failed_request}', browser_request.evidence)
        from browser_request where b.id = browser_request.id and b.outcome = 'running'
            and b.report -> 'failed_request' is null
            and exists (
                select 1 from pr_preview_environment_browser_grants g
                where g.check_id = b.id and g.deployment_id = $2 and g.token_digest = $3 and g.expires_at > now()
            )`, appID, deploymentID, digest, lookup, status)
	return err
}
