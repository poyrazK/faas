package managedpg

import (
	"context"
	"errors"
	"path"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// GetRetainedWriterEvidence resolves an already-tracked pair for a pinned
// promotion preview. It does not refresh a PR or fall back to a newer pair.
// Closing a PR does not discard evidence for its last tracked pair.
func (p *MigrationPullRequests) GetRetainedWriterEvidence(ctx context.Context, app state.App, binding state.GitHubBinding,
	number int64, baseSHA, headSHA string,
) (api.PostgresMigrationPullRequest, error) {
	out := api.PostgresMigrationPullRequest{App: app.Slug, PR: number}
	row, err := p.Runs.q.GetPostgresRehearsalPullRequest(ctx, p.Runs.pool, sqlc.GetPostgresRehearsalPullRequestParams{
		AppID: rehearsalUUID(app.ID), BindingID: rehearsalUUID(binding.BindingID), PrNumber: number,
	})
	if err != nil {
		return out, err
	}
	out.BaseSHA, out.HeadSHA = row.BaseSha, row.HeadSha
	if row.BaseSha != baseSHA || row.HeadSha != headSHA {
		out.Status, out.Code = "stale", "commit_pair_changed"
		return out, nil
	}
	pair := ci.PullRequestState{BaseSHA: baseSHA, HeadSHA: headSHA}
	if !row.OptedIn || !row.AttemptID.Valid || row.AttemptID != migrationPRAttempt(row, pair, app.RootDir) {
		out.Status, out.Code = "unverified", "rehearsal_source_unverified"
		return out, nil
	}
	run, err := p.Runs.get(ctx, app.AccountID, app.ID, uuid.UUID(row.AttemptID.Bytes).String())
	if errors.Is(err, pgx.ErrNoRows) {
		out.Status, out.Code = row.Status, row.Code
		if exposesMigrationRun(out.Status, out.Code) {
			out.Status, out.Code = "expired", "rehearsal_evidence_expired"
		}
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if run.BaseSHA != baseSHA || run.HeadSHA != headSHA {
		out.Status, out.Code = "stale", "commit_pair_changed"
		return out, nil
	}
	out.Status, out.Code = managedRunConclusion(run.PostgresMigrationRehearsal)
	if code := p.rehearsalSourceCode(ctx, app.ID, run); code != "" {
		out.Status, out.Code = "waiting", code
		return out, nil
	}
	out.Run, out.AppRoot = &run.PostgresMigrationRehearsal, path.Clean(app.RootDir)
	if out.Status == "passed" {
		evidence, _, err := p.Runs.readMigrationEvidence(ctx, app.ID, run.RunID)
		if err != nil {
			return out, err
		}
		out.WriterCompatibility = evidence.Writers
		p.populateWriterAttempt(ctx, app, &out)
		postgresrehearsal.AttachHostedWriterVerifyArgs(&out)
	}
	return out, nil
}
