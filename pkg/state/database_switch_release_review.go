package state

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrDatabaseSwitchReviewChanged = errors.New("state: database switch release review changed")

const lockDatabaseSwitchReleaseNamespace = `SELECT n.id::text FROM resource_namespaces n
 JOIN apps a ON a.account_id=n.id WHERE a.id=$1 FOR NO KEY UPDATE OF n`

// DatabaseSwitchReleaseReviewHash binds exact task identities, including repeat
// runs for the same deployment, and the statuses shown to the operator.
func DatabaseSwitchReleaseReviewHash(runs []ReleaseRun) string {
	runs = slices.Clone(runs)
	slices.SortFunc(runs, func(a, b ReleaseRun) int { return strings.Compare(a.TaskID, b.TaskID) })
	h := sha256.New()
	for _, run := range runs {
		_, _ = fmt.Fprintf(h, "%q %q %d %q %q\n", run.TaskID, run.DeploymentID, run.Revision, run.Status, run.StartedAt.UTC().Format(time.RFC3339Nano))
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func (s *PgStore) DatabaseSwitchReleaseRuns(ctx context.Context, app, target, scope string) ([]ReleaseRun, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	return databaseSwitchReleaseRunsDBTX(ctx, tx, app, target, scope)
}

func databaseSwitchReleaseRunsDBTX(ctx context.Context, db sqlc.DBTX, app, target, scope string) ([]ReleaseRun, error) {
	crossed, err := releaseRunsCrossedByDBTX(ctx, db, app, target)
	if err != nil {
		return nil, err
	}
	replacing, found, err := releaseRunReplacingDBTX(ctx, db, app, target)
	if err != nil {
		return nil, err
	}
	undone, err := sqlc.New().ListReleasesUndoneByDatabaseSwitches(ctx, db, sqlc.ListReleasesUndoneByDatabaseSwitchesParams{
		AppID: mustPgUUID(app), Scope: normalizedDeploymentScope(scope),
	})
	if err != nil {
		return nil, mapErr(err)
	}
	return databaseSwitchReleaseRuns(target, crossed, replacing, found, undone)
}

func (m *MemStore) DatabaseSwitchReleaseRuns(_ context.Context, app, target, scope string) ([]ReleaseRun, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.databaseSwitchReleaseRunsLocked(app, target, scope)
}

func (m *MemStore) databaseSwitchReleaseRunsLocked(app, target, scope string) ([]ReleaseRun, error) {
	replacing, found, err := m.releaseRunReplacingLocked(app, target)
	if err != nil {
		return nil, err
	}
	return databaseSwitchReleaseRuns(target, m.releaseRunsCrossedByLocked(app, target), replacing, found, m.releasesUndoneByDatabaseSwitchesLocked(app, scope))
}

func databaseSwitchReleaseRuns(target string, crossed []ReleaseRun, replacing ReleaseRun, found bool, undone []string) ([]ReleaseRun, error) {
	if slices.Contains(undone, target) {
		return nil, ErrRollbackTargetDatabaseRestored
	}
	crossed = slices.DeleteFunc(crossed, func(r ReleaseRun) bool { return slices.Contains(undone, r.DeploymentID) })
	if !found || slices.Contains(undone, replacing.DeploymentID) || slices.ContainsFunc(crossed, func(r ReleaseRun) bool {
		return r.TaskID == replacing.TaskID
	}) {
		return crossed, nil
	}
	// The replacing command started before the target stopped serving.
	return append([]ReleaseRun{replacing}, crossed...), nil
}

func checkDatabaseSwitchReleaseReview(ctx context.Context, db sqlc.DBTX, sw DatabaseSwitch, expected string) error {
	runs, err := databaseSwitchReleaseRunsDBTX(ctx, db, sw.AppID, sw.TargetDeploymentID, sw.Scope)
	return matchDatabaseSwitchReleaseReview(runs, err, expected)
}

func (m *MemStore) checkDatabaseSwitchReleaseReviewLocked(sw DatabaseSwitch) error {
	if sw.releaseReviewHash == "" {
		return nil
	}
	runs, err := m.databaseSwitchReleaseRunsLocked(sw.AppID, sw.TargetDeploymentID, sw.Scope)
	return matchDatabaseSwitchReleaseReview(runs, err, sw.releaseReviewHash)
}

func matchDatabaseSwitchReleaseReview(runs []ReleaseRun, err error, expected string) error {
	if errors.Is(err, ErrRollbackTargetDatabaseRestored) {
		return ErrDatabaseSwitchReviewChanged
	}
	if err != nil {
		return err
	}
	if DatabaseSwitchReleaseReviewHash(runs) != expected {
		return ErrDatabaseSwitchReviewChanged
	}
	return nil
}

func checkReservedDatabaseSwitchCutover(ctx context.Context, tx pgx.Tx, sw DatabaseSwitch) error {
	var expected *string
	err := tx.QueryRow(ctx, "SELECT release_review_hash FROM release_database_switch_recoveries WHERE switch_id=$1", sw.ID).Scan(&expected)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && expected == nil {
		return nil // Older switches did not persist a task-level review.
	}
	if err != nil {
		return err
	}
	return checkDatabaseSwitchReleaseReview(ctx, tx, sw, *expected)
}
