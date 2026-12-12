package state

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

type PRPreviewConfiguration struct {
	Report      api.PreviewConfigurationReport `json:"report"`
	ParentAppID string                         `json:"parent_app_id"`
	DeliveryID  string                         `json:"delivery_id"`
}

type PRPreviewConfigurationStore interface {
	RecordPRPreviewConfiguration(context.Context, string, PRPreviewSet, PRPreviewConfiguration, string) error
}

type PRPreviewConfigurationRetryStore interface {
	RequestPRPreviewConfigurationRetry(context.Context, string, string, PRPreviewSet) error
}

// PRPreviewConfigurationRetry is internal to the authenticated delivery inbox.
// Event is the original signed PR payload. The deployment worker revalidates
// the provider's current head and the account's binding before dispatch.
type PRPreviewConfigurationRetry struct {
	AccountID   string          `json:"account_id"`
	RootAppID   string          `json:"root_app_id"`
	ParentAppID string          `json:"parent_app_id"`
	CommitSHA   string          `json:"commit_sha"`
	Event       json.RawMessage `json:"event"`
}

func (s *PgStore) RecordPRPreviewConfiguration(ctx context.Context, accountID string, set PRPreviewSet, config PRPreviewConfiguration, reason string) error {
	data, err := json.Marshal(config)
	if err != nil {
		return err
	}
	tag, err := s.pool.Exec(ctx, `
		update pr_preview_sets p
		set configuration_preflight =
		    case when p.configuration_preflight->'report'->>'commit_sha' = p.commit_sha
		           and p.configuration_preflight->>'parent_app_id' = $7
		      then jsonb_set($5::jsonb, '{delivery_id}', p.configuration_preflight->'delivery_id')
		      else $5::jsonb end,
		    setup_error = nullif($6, ''), updated_at = now()
		where p.account_id = $1::uuid and p.root_app_id = $2::uuid and p.commit_sha = $3
		  and p.closed_at is null and p.pr_number = $4 and p.member_app_ids = array[p.root_app_id::text]
		  and p.installation_id = $8 and p.repo_full_name = $9
		  and not exists (select 1 from deployments d where d.app_id = p.root_app_id
		                  and d.kind = 'preview' and d.commit_sha = p.commit_sha)`,
		accountID, set.RootAppID, config.Report.CommitSHA, set.PRNumber, data, reason, config.ParentAppID, set.InstallationID, set.RepoFullName)
	if err != nil {
		return fmt.Errorf("state: record preview configuration: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrConflict
	}
	return nil
}

func (m *MemStore) RecordPRPreviewConfiguration(_ context.Context, accountID string, set PRPreviewSet, config PRPreviewConfiguration, reason string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := accountID + "\x00" + previewSetKey(set.InstallationID, set.RepoFullName, set.PRNumber)
	current := m.previewSets[key]
	if current.RootAppID != set.RootAppID || current.Closed || current.CommitSHA != config.Report.CommitSHA ||
		len(current.MemberAppIDs) != 1 || m.previewDeploymentForCommitLocked(set.RootAppID, current.CommitSHA).ID != "" {
		return ErrConflict
	}
	if previous := current.Configuration; previous.Report.CommitSHA == current.CommitSHA && previous.ParentAppID == config.ParentAppID {
		config.DeliveryID = previous.DeliveryID
	}
	current.Configuration, current.SetupError = config, reason
	m.previewSets[key] = current
	return nil
}

// RequestPRPreviewConfigurationRetry atomically admits one retry for this
// account, preview, and head. A completed blocked retry can be requested
// again. An in-flight retry retains its worker lease and delivery identity.
func (s *PgStore) RequestPRPreviewConfigurationRetry(ctx context.Context, accountID, parentAppID string, set PRPreviewSet) error {
	var found bool
	err := s.pool.QueryRow(ctx, `
		with current as (
		  select p.* from pr_preview_sets p
		  join apps a on a.id = p.root_app_id and a.account_id = p.account_id
		  where p.account_id = $1::uuid and p.root_app_id = $2::uuid and p.commit_sha = $3
		    and p.installation_id = $6 and p.repo_full_name = $7 and p.pr_number = $8
		    and p.closed_at is null and p.member_app_ids = array[p.root_app_id::text]
		    and a.deleted_at is null and a.preview_pr_state = 'open'
		    and p.configuration_preflight->>'parent_app_id' = $4
		    and p.configuration_preflight->'report'->>'commit_sha' = p.commit_sha
		    and p.configuration_preflight->'report'->>'status' in ('blocked', 'unknown', 'provisioning')
		    and not exists (select 1 from deployments d where d.app_id = p.root_app_id
		                    and d.kind = 'preview' and d.commit_sha = p.commit_sha)
		  for update of p
		), original as (
		  select p.*, d.payload from current p join github_webhook_deliveries d
		    on d.delivery_id = p.configuration_preflight->>'delivery_id'
		   and d.event_type = 'pull_request'
		   and d.installation_id = p.installation_id and lower(d.repo_full_name) = lower(p.repo_full_name)
		   and d.commit_sha = p.commit_sha
		), requested as (
		  insert into github_webhook_deliveries
		    (delivery_id, event_type, payload, installation_id, repo_full_name, commit_sha)
		  select 'preview-configuration:' || root_app_id::text || ':' || commit_sha, $5,
		    convert_to(jsonb_build_object('account_id', account_id, 'root_app_id', root_app_id,
		      'parent_app_id', $4::text, 'commit_sha', commit_sha, 'event', convert_from(payload, 'UTF8')::jsonb)::text, 'UTF8'),
		    installation_id, repo_full_name, commit_sha
		  from original
		  on conflict (delivery_id) do update set payload = excluded.payload, status = 'pending',
		    attempts = 0, next_attempt_at = now(), updated_at = now(), processed_at = null, last_error = '', skip_reason = ''
		  where github_webhook_deliveries.event_type = $5 and github_webhook_deliveries.status in ('succeeded', 'dead')
		  returning delivery_id
		), readmitted as (
		  update pr_preview_sets p set setup_error = null, updated_at = now()
		  from original o
		  where p.account_id = o.account_id and p.root_app_id = o.root_app_id and p.commit_sha = o.commit_sha
		    and p.setup_error is not null and exists (select 1 from requested)
		)
		select exists (select 1 from original)`, accountID, set.RootAppID, set.CommitSHA, parentAppID,
		api.PreviewConfigurationRetryEvent, set.InstallationID, set.RepoFullName, set.PRNumber).Scan(&found)
	if err != nil {
		return fmt.Errorf("state: request preview retry: %w", err)
	}
	if !found {
		return ErrConflict
	}
	return nil
}
