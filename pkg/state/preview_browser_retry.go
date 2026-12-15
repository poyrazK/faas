package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

type PreviewBrowserRetry struct {
	api.PreviewBrowserRetry
	AccountID      string
	RootAppID      string
	SelectionSHA   string
	InstallationID int64
}

type PreviewBrowserRetryStore interface {
	PlanPreviewBrowserRetry(context.Context, PreviewBrowserRetry) (PreviewBrowserRetry, error)
	GetPreviewBrowserRetry(context.Context, string, string, string) (PreviewBrowserRetry, error)
	ClaimPreviewBrowserRetry(context.Context, PreviewBrowserRetry, PreviewBrowserSelection, int64) (bool, error)
	SetPreviewBrowserRetryStatus(context.Context, PreviewBrowserRetry, string) error
}

const previewBrowserRetryColumns = `id::text, account_id::text, root_app_id::text, selection_sha, installation_id, review, status, expires_at`

func readPreviewBrowserRetry(row pgx.Row) (PreviewBrowserRetry, error) {
	var p PreviewBrowserRetry
	var raw []byte
	var id, status string
	var expires time.Time
	err := row.Scan(&id, &p.AccountID, &p.RootAppID, &p.SelectionSHA, &p.InstallationID, &raw, &status, &expires)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			err = ErrNotFound
		}
		return PreviewBrowserRetry{}, err
	}
	if err := json.Unmarshal(raw, &p.PreviewBrowserRetry); err != nil {
		return PreviewBrowserRetry{}, err
	}
	p.ID, p.Status, p.ExpiresAt = id, status, expires
	return p, nil
}

func (s *PgStore) PlanPreviewBrowserRetry(ctx context.Context, p PreviewBrowserRetry) (PreviewBrowserRetry, error) {
	review, err := json.Marshal(p.PreviewBrowserRetry)
	if err != nil {
		return PreviewBrowserRetry{}, err
	}
	// Repeated reviews share an ID for the same attempt. An unclaimed
	// review can be replaced after expiry or a change in the selection.
	// A claimed receipt continues to own that attempt permanently.
	result, err := readPreviewBrowserRetry(s.pool.QueryRow(ctx, `
		insert into preview_browser_retries
			(id, account_id, root_app_id, run_id, attempt, selection_sha, installation_id, review, status, expires_at)
		values ($1, $2, $3, $4, $5, $6, $7, $8, 'planned', now() + interval '15 minutes')
		on conflict (root_app_id, run_id, attempt) do update
		set id = excluded.id, selection_sha = excluded.selection_sha, installation_id = excluded.installation_id,
		    review = excluded.review, expires_at = excluded.expires_at
		where preview_browser_retries.account_id = excluded.account_id and preview_browser_retries.status = 'planned'
		  and (preview_browser_retries.expires_at <= now() or preview_browser_retries.selection_sha <> excluded.selection_sha)
		returning `+previewBrowserRetryColumns,
		uuid.NewString(), p.AccountID, p.RootAppID, p.Job.RunID, p.Job.Attempt, p.SelectionSHA, p.InstallationID, review))
	if errors.Is(err, ErrNotFound) {
		return readPreviewBrowserRetry(s.pool.QueryRow(ctx, `
			select `+previewBrowserRetryColumns+` from preview_browser_retries
			where account_id = $1 and root_app_id = $2 and run_id = $3 and attempt = $4`,
			p.AccountID, p.RootAppID, p.Job.RunID, p.Job.Attempt))
	}
	return result, err
}

func (s *PgStore) GetPreviewBrowserRetry(ctx context.Context, account, root, id string) (PreviewBrowserRetry, error) {
	return readPreviewBrowserRetry(s.pool.QueryRow(ctx, `
		select `+previewBrowserRetryColumns+` from preview_browser_retries
		where account_id = $1 and root_app_id = $2 and id = $3`, account, root, id))
}

// ClaimPreviewBrowserRetry records an uncertain outcome before the provider
// call. No process may take over or re-send an already claimed retry.
func (s *PgStore) ClaimPreviewBrowserRetry(ctx context.Context, p PreviewBrowserRetry, selection PreviewBrowserSelection, providerID int64) (bool, error) {
	set := selection.Set
	if selection.SHA == "" || selection.SHA != p.SelectionSHA || set.RootAppID != p.RootAppID ||
		set.InstallationID != p.InstallationID || set.CommitSHA != p.CommitSHA ||
		set.RepoFullName != p.Repository || set.BrowserWorkflow != p.Workflow {
		return false, ErrConflict
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var rootID string
	err = tx.QueryRow(ctx, lockPreviewEnvironmentBrowserSelection, set.InstallationID, set.RepoFullName, set.PRNumber,
		set.RootAppID, set.CommitSHA, p.Job.DeploymentID, providerID, set.BrowserSpec, selection.Deployments,
		len(selection.Workloads), set.BrowserGeneration).Scan(&rootID)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrConflict
	}
	if err != nil {
		return false, err
	}
	browser, err := readPreviewEnvironmentBrowserCheck(tx.QueryRow(ctx, `
		select report, expires_at from pr_preview_environment_browser_checks
		where root_app_id = $1 and commit_sha = $2 and selection_sha = $3
		order by created_at desc, id desc limit 1`, rootID, set.CommitSHA, selection.SHA))
	if err != nil {
		return false, err
	}
	if browser != nil && (browser.Outcome != api.PreviewBrowserCheckFailed ||
		browser.WorkflowRunID != p.Job.RunID || browser.RunAttempt > p.Job.Attempt) {
		return false, ErrConflict
	}
	tag, err := tx.Exec(ctx, `
		update preview_browser_retries set status = 'outcome_unknown'
		where id = $1 and account_id = $2 and root_app_id = $3 and status = 'planned' and expires_at > clock_timestamp()`,
		p.ID, p.AccountID, rootID)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, tx.Commit(ctx)
}

func (s *PgStore) SetPreviewBrowserRetryStatus(ctx context.Context, p PreviewBrowserRetry, status string) error {
	_, err := s.pool.Exec(ctx, `
		update preview_browser_retries set status = $4
		where id = $1 and account_id = $2 and root_app_id = $3
		  and (status = 'outcome_unknown' or (status = 'accepted' and $4 = 'attempt_observed'))`,
		p.ID, p.AccountID, p.RootAppID, status)
	return err
}
