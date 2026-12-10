package managedpg

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal"
	"github.com/onebox-faas/faas/pkg/postgresrehearsal/lockrisk"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var errMigrationPRLockRiskLease = errors.New("PostgreSQL pull request lease expired before storing lock advisories")

func hostedMigrationLockRisks(base, head postgresrehearsal.PRSource, root string) ([]api.PostgresMigrationLockRisk, bool) {
	return lockrisk.HostedFindings(root, postgresrehearsal.CandidateMigrationNames(base, head),
		func(_ int, name string) string { return head.Migrations[name] })
}

func (p *MigrationPullRequests) saveLockRisks(ctx context.Context, row *sqlc.ManagedPostgresRehearsalPullRequest, root string, findings []api.PostgresMigrationLockRisk, truncated bool) error {
	raw, err := json.Marshal(findings)
	if err != nil {
		return err
	}
	n, err := p.Runs.q.SavePostgresRehearsalPRLockRisks(ctx, p.Runs.pool, sqlc.SavePostgresRehearsalPRLockRisksParams{
		AppID: row.AppID, BindingID: row.BindingID, PrNumber: row.PrNumber, LeaseID: row.LeaseID,
		BaseSha: row.BaseSha, HeadSha: row.HeadSha, AppRoot: root, LockRisks: raw, Truncated: truncated,
	})
	if err == nil && n == 0 {
		return errMigrationPRLockRiskLease
	}
	return err
}

func (p *MigrationPullRequests) populateLockRisks(ctx context.Context, row sqlc.ManagedPostgresRehearsalPullRequest, root string, view *api.PostgresMigrationPullRequest) (string, error) {
	if view.Status == "inactive" || view.BaseSHA == "" || view.HeadSHA == "" {
		return "", nil
	}
	evidence, err := p.Runs.q.GetPostgresRehearsalPRLockRisks(ctx, p.Runs.pool, sqlc.GetPostgresRehearsalPRLockRisksParams{
		AppID: row.AppID, BindingID: row.BindingID, PrNumber: row.PrNumber,
		BaseSha: view.BaseSHA, HeadSha: view.HeadSHA, AppRoot: root,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var findings []api.PostgresMigrationLockRisk
	if err := json.Unmarshal(evidence.LockRisks, &findings); err != nil {
		return "", errors.New("stored PostgreSQL migration lock advisories are invalid")
	}
	view.LockRisks, view.LockRisksTruncated = &findings, evidence.Truncated
	return fmt.Sprintf("/lock_risks/%x/%t", sha256.Sum256(evidence.LockRisks), evidence.Truncated), nil
}

func (s *MigrationRehearsalStore) saveLockProbe(ctx context.Context, run rehearsalRun) error {
	raw, err := json.Marshal(run.lockProbe)
	if err != nil {
		return err
	}
	return s.q.SavePostgresMigrationLockProbe(ctx, s.pool, sqlc.SavePostgresMigrationLockProbeParams{
		AppID: rehearsalUUID(run.AppID), RunID: rehearsalUUID(run.RunID), Result: raw,
	})
}

func (p *MigrationPullRequests) populateLockProbe(ctx context.Context, view *api.PostgresMigrationPullRequest) (string, error) {
	raw, err := p.Runs.q.GetPostgresMigrationLockProbe(ctx, p.Runs.pool, sqlc.GetPostgresMigrationLockProbeParams{
		AppID: rehearsalUUID(view.Run.AppID), RunID: rehearsalUUID(view.Run.RunID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var probe api.PostgresMigrationLockProbe
	if err := json.Unmarshal(raw, &probe); err != nil {
		return "", errors.New("stored PostgreSQL migration lock probe is invalid")
	}
	view.LockProbe = &probe
	return fmt.Sprintf("/lock_probe/%x", sha256.Sum256(raw)), nil
}
