package state

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
)

// DeploymentHistoryStore is optional for older store adapters. A timestamp
// alone remains an exclusive cutoff for pre-keyset callers.
type DeploymentHistoryStore interface {
	ListAppDeploymentPage(context.Context, string, cursor.Key, int) ([]Deployment, error)
	ListAccountDeploymentPage(context.Context, string, cursor.Key, int) ([]Deployment, error)
}

// VisibleAccountDeploymentHistoryStore applies current app visibility before
// the page limit. An empty app list always selects zero deployments.
type VisibleAccountDeploymentHistoryStore interface {
	ListVisibleAccountDeploymentPage(ctx context.Context, accountID string, appIDs []string, before cursor.Key, limit int) ([]Deployment, error)
}

// DeploymentCommitHistoryStore filters before applying the page limit.
// Both live and snapshot readers support this optional app-scoped query.
type DeploymentCommitHistoryStore interface {
	ListAppDeploymentCommitPage(ctx context.Context, appID, commitSHA string, before cursor.Key, limit int) ([]Deployment, error)
}

// FilteredDeploymentHistoryStore applies all predicates before the keyset
// page limit, including when reading through an insertion snapshot.
type FilteredDeploymentHistoryStore interface {
	ListFilteredAppDeploymentPage(context.Context, string, api.DeploymentHistoryFilter, cursor.Key, int) ([]Deployment, error)
}

// DeploymentSnapshotStore pins insertion membership without keeping a
// transaction or connection open between requests. Only pass a token
// previously returned by this store and authenticated by the caller.
// A fresh read still enforces ownership, deletion and current status.
type DeploymentSnapshotStore interface {
	DeploymentHistorySnapshot(ctx context.Context, token string) (DeploymentHistoryStore, string, error)
}

type memDeploymentHistory struct {
	store   *MemStore
	through uint64
	// withCleared keeps soft-deleted rows. Only the legacy timestamp
	// readers set it: internal callers (served-deployment lookups, preview
	// regression history) still need cleared rows, while the public keyset
	// pages hide them as clearing promises.
	withCleared bool
}

func (m *MemStore) DeploymentHistorySnapshot(_ context.Context, token string) (DeploymentHistoryStore, string, error) {
	if token == "" {
		m.mu.Lock()
		m.stampDeploymentHistoryLocked()
		token = strconv.FormatUint(m.deploymentSequence, 10)
		m.mu.Unlock()
	}
	n, err := strconv.ParseUint(token, 10, 64)
	if err != nil {
		return nil, "", err
	}
	return memDeploymentHistory{store: m, through: n}, token, nil
}

// ListDeploymentsForAppBefore is the internal history reader and, unlike the
// public pages, includes cleared deployments.
func (m *MemStore) ListDeploymentsForAppBefore(ctx context.Context, appID string, before time.Time, limit int) ([]Deployment, error) {
	return (memDeploymentHistory{store: m, through: ^uint64(0), withCleared: true}).ListAppDeploymentPage(ctx, appID, cursor.Key{CreatedAt: before}, limit)
}

// ListDeploymentsForAccount includes cleared deployments; callers filter.
func (m *MemStore) ListDeploymentsForAccount(ctx context.Context, accountID string, before time.Time, limit int) ([]Deployment, error) {
	return (memDeploymentHistory{store: m, through: ^uint64(0), withCleared: true}).ListAccountDeploymentPage(ctx, accountID, cursor.Key{CreatedAt: before}, limit)
}

func (m *MemStore) ListAppDeploymentPage(ctx context.Context, appID string, before cursor.Key, limit int) ([]Deployment, error) {
	return (memDeploymentHistory{store: m, through: ^uint64(0)}).ListAppDeploymentPage(ctx, appID, before, limit)
}

func (m *MemStore) ListAppDeploymentCommitPage(ctx context.Context, appID, commitSHA string, before cursor.Key, limit int) ([]Deployment, error) {
	return (memDeploymentHistory{store: m, through: ^uint64(0)}).ListAppDeploymentCommitPage(ctx, appID, commitSHA, before, limit)
}

func (m *MemStore) ListFilteredAppDeploymentPage(ctx context.Context, appID string, f api.DeploymentHistoryFilter, before cursor.Key, limit int) ([]Deployment, error) {
	return (memDeploymentHistory{store: m, through: ^uint64(0)}).ListFilteredAppDeploymentPage(ctx, appID, f, before, limit)
}

func (m *MemStore) ListVisibleAccountDeploymentPage(ctx context.Context, accountID string, appIDs []string, before cursor.Key, limit int) ([]Deployment, error) {
	return (memDeploymentHistory{store: m, through: ^uint64(0)}).ListVisibleAccountDeploymentPage(ctx, accountID, appIDs, before, limit)
}

func (m *MemStore) ListAccountDeploymentPage(ctx context.Context, accountID string, before cursor.Key, limit int) ([]Deployment, error) {
	return (memDeploymentHistory{store: m, through: ^uint64(0)}).ListAccountDeploymentPage(ctx, accountID, before, limit)
}

func (h memDeploymentHistory) ListAppDeploymentPage(ctx context.Context, appID string, before cursor.Key, limit int) ([]Deployment, error) {
	return h.ListAppDeploymentCommitPage(ctx, appID, "", before, limit)
}

func (h memDeploymentHistory) ListAppDeploymentCommitPage(ctx context.Context, appID, commitSHA string, before cursor.Key, limit int) ([]Deployment, error) {
	return h.ListFilteredAppDeploymentPage(ctx, appID, api.DeploymentHistoryFilter{CommitSHA: commitSHA}, before, limit)
}

func (h memDeploymentHistory) ListFilteredAppDeploymentPage(ctx context.Context, appID string, f api.DeploymentHistoryFilter, before cursor.Key, limit int) ([]Deployment, error) {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	return h.deploymentPageLocked(before, limit, func(d Deployment) bool {
		return d.AppID == appID && f.Matches(d.CommitSHA, string(d.Status), d.Scope, d.CreatedAt)
	}), nil
}

func (h memDeploymentHistory) ListAccountDeploymentPage(_ context.Context, accountID string, before cursor.Key, limit int) ([]Deployment, error) {
	return h.accountPage(accountID, nil, before, limit), nil
}

func (h memDeploymentHistory) ListVisibleAccountDeploymentPage(_ context.Context, accountID string, appIDs []string, before cursor.Key, limit int) ([]Deployment, error) {
	allowed := make(map[string]bool, len(appIDs))
	for _, id := range appIDs {
		allowed[id] = true
	}
	return h.accountPage(accountID, allowed, before, limit), nil
}

func (h memDeploymentHistory) accountPage(accountID string, allowed map[string]bool, before cursor.Key, limit int) []Deployment {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	return h.deploymentPageLocked(before, limit, func(d Deployment) bool {
		a, ok := h.store.apps[d.AppID]
		return ok && a.AccountID == accountID && a.Status != AppDeleted && (allowed == nil || allowed[d.AppID])
	})
}

// stampDeploymentHistoryLocked gives every row that was stored without going
// through putDeploymentAtLocked its insertion sequence. Several MemStore
// paths assign m.deployments directly; stamping before each cut and each
// read places such a row inside a cut taken after it existed and past any
// cut taken before. The caller holds m.mu.
func (m *MemStore) stampDeploymentHistoryLocked() {
	for id, d := range m.deployments {
		if d.historySequence == 0 {
			m.deploymentSequence++
			d.historySequence = m.deploymentSequence
			m.deployments[id] = d
		}
	}
}

func (h memDeploymentHistory) deploymentPageLocked(before cursor.Key, limit int, include func(Deployment) bool) []Deployment {
	h.store.stampDeploymentHistoryLocked()
	var all []Deployment
	for _, d := range h.store.deployments {
		if (d.DeletedAt != nil && !h.withCleared) || d.historySequence > h.through || !include(d) {
			continue
		}
		if !before.CreatedAt.IsZero() && (d.CreatedAt.After(before.CreatedAt) || (d.CreatedAt.Equal(before.CreatedAt) && d.ID >= before.ID)) {
			continue
		}
		all = append(all, d)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].CreatedAt.Equal(all[j].CreatedAt) {
			return all[i].ID > all[j].ID
		}
		return all[i].CreatedAt.After(all[j].CreatedAt)
	})
	if limit > 0 && limit < len(all) {
		all = all[:limit]
	}
	return all
}

// ListDeploymentsForAppBefore is the internal history reader and, unlike the
// public pages, includes cleared deployments.
func (s *PgStore) ListDeploymentsForAppBefore(ctx context.Context, appID string, before time.Time, limit int) ([]Deployment, error) {
	return (pgDeploymentHistory{store: s, withCleared: true}).ListAppDeploymentPage(ctx, appID, cursor.Key{CreatedAt: before}, limit)
}

// ListDeploymentsForAccount includes cleared deployments; callers filter.
func (s *PgStore) ListDeploymentsForAccount(ctx context.Context, accountID string, before time.Time, limit int) ([]Deployment, error) {
	return (pgDeploymentHistory{store: s, withCleared: true}).ListAccountDeploymentPage(ctx, accountID, cursor.Key{CreatedAt: before}, limit)
}

type pgDeploymentHistory struct {
	store    *PgStore
	snapshot string
	// withCleared keeps soft-deleted rows for the legacy internal readers;
	// see memDeploymentHistory.
	withCleared bool
}

func (s *PgStore) DeploymentHistorySnapshot(ctx context.Context, token string) (DeploymentHistoryStore, string, error) {
	// A sequence high-water mark would include outstanding inserts that
	// commit later. The snapshot also records in-flight transactions.
	if token == "" {
		if err := s.pool.QueryRow(ctx, "select pg_current_snapshot()::text").Scan(&token); err != nil {
			return nil, "", err
		}
	}
	return pgDeploymentHistory{store: s, snapshot: token}, token, nil
}

func (s *PgStore) ListAppDeploymentPage(ctx context.Context, appID string, before cursor.Key, limit int) ([]Deployment, error) {
	return (pgDeploymentHistory{store: s}).ListAppDeploymentPage(ctx, appID, before, limit)
}

func (s *PgStore) ListAppDeploymentCommitPage(ctx context.Context, appID, commitSHA string, before cursor.Key, limit int) ([]Deployment, error) {
	return (pgDeploymentHistory{store: s}).ListAppDeploymentCommitPage(ctx, appID, commitSHA, before, limit)
}

func (s *PgStore) ListFilteredAppDeploymentPage(ctx context.Context, appID string, f api.DeploymentHistoryFilter, before cursor.Key, limit int) ([]Deployment, error) {
	return (pgDeploymentHistory{store: s}).ListFilteredAppDeploymentPage(ctx, appID, f, before, limit)
}

func (s *PgStore) ListVisibleAccountDeploymentPage(ctx context.Context, accountID string, appIDs []string, before cursor.Key, limit int) ([]Deployment, error) {
	return (pgDeploymentHistory{store: s}).ListVisibleAccountDeploymentPage(ctx, accountID, appIDs, before, limit)
}

func (s *PgStore) ListAccountDeploymentPage(ctx context.Context, accountID string, before cursor.Key, limit int) ([]Deployment, error) {
	return (pgDeploymentHistory{store: s}).ListAccountDeploymentPage(ctx, accountID, before, limit)
}

func (h pgDeploymentHistory) ListAppDeploymentPage(ctx context.Context, appID string, before cursor.Key, limit int) ([]Deployment, error) {
	return h.ListAppDeploymentCommitPage(ctx, appID, "", before, limit)
}

func (h pgDeploymentHistory) ListAppDeploymentCommitPage(ctx context.Context, appID, commitSHA string, before cursor.Key, limit int) ([]Deployment, error) {
	return h.ListFilteredAppDeploymentPage(ctx, appID, api.DeploymentHistoryFilter{CommitSHA: commitSHA}, before, limit)
}

func (h pgDeploymentHistory) ListFilteredAppDeploymentPage(ctx context.Context, appID string, f api.DeploymentHistoryFilter, before cursor.Key, limit int) ([]Deployment, error) {
	const query = `select ` + deploymentSelectColumnsWithRootfs + ` from deployments d where d.app_id = $1`
	// App history has historically allowed an unbounded internal read.
	if limit <= 0 {
		return h.deploymentPage(ctx, query, appID, f, before, nil, nil)
	}
	return h.deploymentPage(ctx, query, appID, f, before, limit, nil)
}

func (h pgDeploymentHistory) ListAccountDeploymentPage(ctx context.Context, accountID string, before cursor.Key, limit int) ([]Deployment, error) {
	return h.accountPage(ctx, accountID, nil, before, limit)
}

func (h pgDeploymentHistory) ListVisibleAccountDeploymentPage(ctx context.Context, accountID string, appIDs []string, before cursor.Key, limit int) ([]Deployment, error) {
	if len(appIDs) == 0 {
		return nil, nil
	}
	return h.accountPage(ctx, accountID, appIDs, before, limit)
}

func (h pgDeploymentHistory) accountPage(ctx context.Context, accountID string, appIDs []string, before cursor.Key, limit int) ([]Deployment, error) {
	const query = `select ` + deploymentSelectColumnsQualified + `
 from deployments d join apps a on a.id = d.app_id
 where a.account_id = $1 and a.status <> 'deleted'`
	return h.deploymentPage(ctx, query, accountID, api.DeploymentHistoryFilter{}, before, limit, appIDs)
}

// PostgreSQL stores whole microseconds. Both >= since and < before
// need the next representable instant when the input falls between ticks.
func deploymentTimeCeil(t time.Time) time.Time {
	floor := t.Truncate(time.Microsecond)
	if floor.Before(t) {
		return floor.Add(time.Microsecond)
	}
	return floor
}

func (h pgDeploymentHistory) deploymentPage(ctx context.Context, query, owner string, f api.DeploymentHistoryFilter, before cursor.Key, limit any, appIDs []string) ([]Deployment, error) {
	// Clearing a deployment takes effect even on a pinned walk. Keep the
	// audit row in storage but exclude it before applying the page limit.
	if !h.withCleared {
		query += " and d.deleted_at is null"
	}
	args := []any{owner, limit}
	if cutoff := deploymentTimeCeil(before.CreatedAt); !cutoff.Equal(before.CreatedAt) {
		// No row can tie the original timestamp. Exclude the entire next
		// microsecond, even when a caller supplied a tuple.
		before = cursor.Key{CreatedAt: cutoff}
	}
	switch {
	case before.ID != "":
		query += " and (d.created_at, d.id) < ($3, $4)"
		args = append(args, before.CreatedAt, before.ID)
	case !before.CreatedAt.IsZero():
		query += " and d.created_at < $3"
		args = append(args, before.CreatedAt)
	}
	add := func(predicate string, value any) {
		args = append(args, value)
		query += " and " + predicate + " $" + strconv.Itoa(len(args))
	}
	if appIDs != nil {
		args = append(args, appIDs)
		query += " and d.app_id = any($" + strconv.Itoa(len(args)) + "::uuid[])"
	}
	if f.CommitSHA != "" {
		add("d.commit_sha =", f.CommitSHA)
	}
	if f.Status != "" {
		add("d.status =", f.Status)
	}
	if f.Environment != "" {
		add("d.scope =", f.Environment)
	}
	// PostgreSQL stores microseconds. Round inward so a sub-microsecond
	// boundary never admits a timestamp outside the requested interval.
	if !f.Since.IsZero() {
		add("d.created_at >=", deploymentTimeCeil(f.Since))
	}
	if !f.Until.IsZero() {
		add("d.created_at <=", f.Until.Truncate(time.Microsecond))
	}
	if h.snapshot != "" {
		args = append(args, h.snapshot)
		snap := "$" + strconv.Itoa(len(args)) + "::text::pg_snapshot"
		// Only transaction IDs this cluster issued can be judged against the
		// snapshot. A dump/restore or logical-replication move keeps the
		// source cluster's IDs, which may lie past this cluster's next ID;
		// such rows predate the move and so predate every snapshot taken
		// here. Likewise, a token whose xmax lies past this cluster's next ID
		// came from another cluster and cannot pin anything here.
		query += " and (d.history_insert_xid is null" +
			" or d.history_insert_xid >= (select pg_snapshot_xmax(pg_current_snapshot()))" +
			" or pg_snapshot_xmax(" + snap + ") > (select pg_snapshot_xmax(pg_current_snapshot()))" +
			" or pg_visible_in_snapshot(d.history_insert_xid, " + snap + "))"
	}
	rows, err := h.store.pool.Query(ctx, query+" order by d.created_at desc, d.id desc limit $2", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanDeployments(rows)
}
