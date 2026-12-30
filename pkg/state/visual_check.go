package state

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ErrVisualCheckPending means the check still runs.
var ErrVisualCheckPending = errors.New("state: the visual check is not finished")

// VisualCheck is what is checked when an app is released
// (ADR-20261229210000). MaxDifference is in hundredths of a percent of a
// page. HoldSince is nil when a changed release is only reported.
type VisualCheck struct {
	AppID, AccountID     string
	Paths                []string
	Width, MaxDifference int
	HoldSince            *time.Time
	UpdatedBy            string
	EnabledAt, UpdatedAt time.Time
}

// ReleaseVisualCheck is one release's check. Attempts identifies the claim:
// an outcome recorded with an older one is refused with ErrNotFound.
type ReleaseVisualCheck struct {
	DeploymentID, AppID, AccountID, BaseDeploymentID string
	Paths                                            []string
	Width, MaxDifference                             int
	State, Detail                                    string
	Pages                                            []api.VisualCheckPage
	Attempts                                         int
	CreatedAt                                        time.Time
	FinishedAt, AcceptedAt, PicturesDeletedAt        *time.Time
	AcceptedBy, AcceptComment                        string
}

// VisualCheckStore checks each production release's pages once.
type VisualCheckStore interface {
	// SetVisualCheck keeps EnabledAt, and HoldSince while hold stays on.
	SetVisualCheck(ctx context.Context, c VisualCheck, hold bool, now time.Time) (VisualCheck, error)
	VisualCheck(ctx context.Context, appID string) (VisualCheck, error)
	DeleteVisualCheck(ctx context.Context, appID string) error

	// RecordReleaseVisualChecks adds the production releases that went live
	// and were created since both since and the app's EnabledAt.
	RecordReleaseVisualChecks(ctx context.Context, now, since time.Time, limit int) (int, error)
	// ClaimReleaseVisualChecks claims at most one check of each account, and
	// none of busyAccounts.
	ClaimReleaseVisualChecks(ctx context.Context, now, leasedUntil time.Time, limit int, busyAccounts []string) ([]ReleaseVisualCheck, error)
	RetryReleaseVisualCheck(ctx context.Context, c ReleaseVisualCheck, at time.Time, detail string) error
	// FinishReleaseVisualCheck records c's State, Detail and Pages.
	FinishReleaseVisualCheck(ctx context.Context, c ReleaseVisualCheck, now time.Time) error
	ReleaseVisualCheck(ctx context.Context, deploymentID string) (ReleaseVisualCheck, error)
	// AcceptReleaseVisualCheck keeps the first acceptance. It is
	// ErrVisualCheckPending while the check runs.
	AcceptReleaseVisualCheck(ctx context.Context, deploymentID, by, comment string, now time.Time) (ReleaseVisualCheck, error)

	// ReleaseVisualChecksWithOldPictures lists checks finished before before
	// whose release no longer serves and whose pictures are still kept.
	ReleaseVisualChecksWithOldPictures(ctx context.Context, before time.Time, limit int) ([]ReleaseVisualCheck, error)
	MarkVisualCheckPicturesDeleted(ctx context.Context, deploymentID string, now time.Time) error
	// OrphanedVisualCheckPictures lists checks whose row was deleted with its
	// release, app or account while pictures were kept. Only DeploymentID,
	// AccountID and Pages are set.
	OrphanedVisualCheckPictures(ctx context.Context, limit int) ([]ReleaseVisualCheck, error)
	ForgetOrphanedVisualCheckPictures(ctx context.Context, deploymentID string) error
}

var (
	_ VisualCheckStore = (*PgStore)(nil)
	_ VisualCheckStore = (*MemStore)(nil)
)

func visualCheckRow(rows int64, err error) error {
	if err != nil {
		return mapErr(err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) SetVisualCheck(ctx context.Context, c VisualCheck, hold bool, now time.Time) (VisualCheck, error) {
	app, err := parsePgUUID(c.AppID)
	if err != nil {
		return VisualCheck{}, ErrNotFound
	}
	account, err := parsePgUUID(c.AccountID)
	if err != nil {
		return VisualCheck{}, ErrNotFound
	}
	row, err := sqlc.New().SetVisualCheck(ctx, s.pool, sqlc.SetVisualCheckParams{AppID: app, AccountID: account, Paths: c.Paths,
		Width: int32(c.Width), MaxDifference: int32(c.MaxDifference), Hold: hold, UpdatedBy: c.UpdatedBy, Now: pgTime(now)})
	if err != nil {
		return VisualCheck{}, fmt.Errorf("state: set visual check: %w", mapErr(err))
	}
	return visualCheck(row), nil
}

func visualCheck(row sqlc.AppVisualCheck) VisualCheck {
	return VisualCheck{AppID: pgUUIDString(row.AppID), AccountID: pgUUIDString(row.AccountID), Paths: row.Paths, Width: int(row.Width),
		MaxDifference: int(row.MaxDifference), HoldSince: optionalTimestamptz(row.HoldSince), UpdatedBy: row.UpdatedBy,
		EnabledAt: row.EnabledAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC()}
}

func (s *PgStore) VisualCheck(ctx context.Context, appID string) (VisualCheck, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return VisualCheck{}, ErrNotFound
	}
	row, err := sqlc.New().GetVisualCheck(ctx, s.pool, app)
	if err != nil {
		return VisualCheck{}, mapErr(err)
	}
	return visualCheck(row), nil
}

func (s *PgStore) DeleteVisualCheck(ctx context.Context, appID string) error {
	app, err := parsePgUUID(appID)
	if err != nil {
		return ErrNotFound
	}
	return visualCheckRow(sqlc.New().DeleteVisualCheck(ctx, s.pool, app))
}

func (s *PgStore) RecordReleaseVisualChecks(ctx context.Context, now, since time.Time, limit int) (int, error) {
	n, err := sqlc.New().RecordReleaseVisualChecks(ctx, s.pool, sqlc.RecordReleaseVisualChecksParams{Now: pgTime(now), Since: pgTime(since), MaxRows: int32(limit)})
	if err != nil {
		return 0, fmt.Errorf("state: record release visual checks: %w", err)
	}
	return int(n), nil
}

func releaseVisualCheck(row sqlc.ReleaseVisualCheck) (ReleaseVisualCheck, error) {
	out := ReleaseVisualCheck{DeploymentID: pgUUIDString(row.DeploymentID), AppID: pgUUIDString(row.AppID), AccountID: pgUUIDString(row.AccountID),
		Paths: row.Paths, Width: int(row.Width), MaxDifference: int(row.MaxDifference), State: row.State, Detail: row.Detail,
		Attempts: int(row.Attempts), CreatedAt: row.CreatedAt.Time.UTC(), FinishedAt: optionalTimestamptz(row.FinishedAt),
		AcceptedAt: optionalTimestamptz(row.AcceptedAt), PicturesDeletedAt: optionalTimestamptz(row.PicturesDeletedAt),
		AcceptedBy: row.AcceptedBy, AcceptComment: row.AcceptComment}
	if row.BaseDeploymentID.Valid {
		out.BaseDeploymentID = pgUUIDString(row.BaseDeploymentID)
	}
	if err := json.Unmarshal(row.Pages, &out.Pages); err != nil {
		return out, fmt.Errorf("state: decode visual check pages: %w", err)
	}
	return out, nil
}

func releaseVisualChecks(rows []sqlc.ReleaseVisualCheck) ([]ReleaseVisualCheck, error) {
	out := make([]ReleaseVisualCheck, 0, len(rows))
	for _, row := range rows {
		c, err := releaseVisualCheck(row)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *PgStore) ClaimReleaseVisualChecks(ctx context.Context, now, leasedUntil time.Time, limit int, busyAccounts []string) ([]ReleaseVisualCheck, error) {
	busy := make([]pgtype.UUID, 0, len(busyAccounts))
	for _, raw := range busyAccounts {
		id, err := parsePgUUID(raw)
		if err != nil {
			return nil, fmt.Errorf("state: claim release visual checks: %w", err)
		}
		busy = append(busy, id)
	}
	rows, err := sqlc.New().ClaimReleaseVisualChecks(ctx, s.pool, sqlc.ClaimReleaseVisualChecksParams{LeasedUntil: pgTime(leasedUntil), Now: pgTime(now),
		BusyAccounts: busy, MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("state: claim release visual checks: %w", err)
	}
	return releaseVisualChecks(rows)
}

func (s *PgStore) RetryReleaseVisualCheck(ctx context.Context, c ReleaseVisualCheck, at time.Time, detail string) error {
	id, err := parsePgUUID(c.DeploymentID)
	if err != nil {
		return ErrNotFound
	}
	return visualCheckRow(sqlc.New().RetryReleaseVisualCheck(ctx, s.pool, sqlc.RetryReleaseVisualCheckParams{NextAttemptAt: pgTime(at), Detail: detail,
		DeploymentID: id, Attempts: int32(c.Attempts)}))
}

func (s *PgStore) FinishReleaseVisualCheck(ctx context.Context, c ReleaseVisualCheck, now time.Time) error {
	id, err := parsePgUUID(c.DeploymentID)
	if err != nil {
		return ErrNotFound
	}
	pages, err := json.Marshal(append([]api.VisualCheckPage{}, c.Pages...))
	if err != nil {
		return fmt.Errorf("state: encode visual check pages: %w", err)
	}
	return visualCheckRow(sqlc.New().FinishReleaseVisualCheck(ctx, s.pool, sqlc.FinishReleaseVisualCheckParams{State: c.State, Detail: c.Detail,
		Pages: pages, Now: pgTime(now), DeploymentID: id, Attempts: int32(c.Attempts)}))
}

func (s *PgStore) ReleaseVisualCheck(ctx context.Context, deploymentID string) (ReleaseVisualCheck, error) {
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return ReleaseVisualCheck{}, ErrNotFound
	}
	row, err := sqlc.New().GetReleaseVisualCheck(ctx, s.pool, id)
	if err != nil {
		return ReleaseVisualCheck{}, mapErr(err)
	}
	return releaseVisualCheck(row)
}

func (s *PgStore) AcceptReleaseVisualCheck(ctx context.Context, deploymentID, by, comment string, now time.Time) (ReleaseVisualCheck, error) {
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return ReleaseVisualCheck{}, ErrNotFound
	}
	row, err := sqlc.New().AcceptReleaseVisualCheck(ctx, s.pool, sqlc.AcceptReleaseVisualCheckParams{Now: pgTime(now), Comment: comment, AcceptedBy: by, DeploymentID: id})
	if err = mapErr(err); errors.Is(err, ErrNotFound) {
		if _, err := s.ReleaseVisualCheck(ctx, deploymentID); err != nil {
			return ReleaseVisualCheck{}, err
		}
		return ReleaseVisualCheck{}, ErrVisualCheckPending
	}
	if err != nil {
		return ReleaseVisualCheck{}, fmt.Errorf("state: accept visual check: %w", err)
	}
	return releaseVisualCheck(row)
}

func (s *PgStore) ReleaseVisualChecksWithOldPictures(ctx context.Context, before time.Time, limit int) ([]ReleaseVisualCheck, error) {
	rows, err := sqlc.New().ReleaseVisualChecksWithOldPictures(ctx, s.pool, sqlc.ReleaseVisualChecksWithOldPicturesParams{Before: pgTime(before), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("state: list old visual check pictures: %w", err)
	}
	return releaseVisualChecks(rows)
}

func (s *PgStore) MarkVisualCheckPicturesDeleted(ctx context.Context, deploymentID string, now time.Time) error {
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return ErrNotFound
	}
	return visualCheckRow(sqlc.New().MarkVisualCheckPicturesDeleted(ctx, s.pool, sqlc.MarkVisualCheckPicturesDeletedParams{Now: pgTime(now), DeploymentID: id}))
}

func (s *PgStore) OrphanedVisualCheckPictures(ctx context.Context, limit int) ([]ReleaseVisualCheck, error) {
	rows, err := sqlc.New().ListOrphanedVisualCheckPictures(ctx, s.pool, int32(limit))
	if err != nil {
		return nil, fmt.Errorf("state: list orphaned visual check pictures: %w", err)
	}
	out := make([]ReleaseVisualCheck, 0, len(rows))
	for _, row := range rows {
		c := ReleaseVisualCheck{DeploymentID: pgUUIDString(row.DeploymentID), AccountID: pgUUIDString(row.AccountID)}
		if err := json.Unmarshal(row.Pages, &c.Pages); err != nil {
			return nil, fmt.Errorf("state: decode orphaned visual check pages: %w", err)
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *PgStore) ForgetOrphanedVisualCheckPictures(ctx context.Context, deploymentID string) error {
	id, err := parsePgUUID(deploymentID)
	if err != nil {
		return ErrNotFound
	}
	return visualCheckRow(sqlc.New().ForgetOrphanedVisualCheckPictures(ctx, s.pool, id))
}

type memReleaseVisualCheck struct {
	ReleaseVisualCheck
	nextAttemptAt time.Time
}

func (c *memReleaseVisualCheck) copied() ReleaseVisualCheck {
	out := c.ReleaseVisualCheck
	out.Pages = slices.Clone(out.Pages)
	return out
}

func (m *MemStore) SetVisualCheck(_ context.Context, c VisualCheck, hold bool, now time.Time) (VisualCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.apps[c.AppID]; !ok {
		return VisualCheck{}, ErrNotFound
	}
	now = now.UTC()
	old, on := m.visualChecks[c.AppID]
	c.Paths, c.EnabledAt, c.UpdatedAt, c.HoldSince = slices.Clone(c.Paths), now, now, nil
	if on {
		c.EnabledAt = old.EnabledAt
	}
	if hold {
		if c.HoldSince = old.HoldSince; c.HoldSince == nil {
			c.HoldSince = &now
		}
	}
	if m.visualChecks == nil {
		m.visualChecks = map[string]VisualCheck{}
	}
	m.visualChecks[c.AppID] = c
	return c, nil
}

func (m *MemStore) VisualCheck(_ context.Context, appID string) (VisualCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.visualChecks[appID]
	if !ok {
		return VisualCheck{}, ErrNotFound
	}
	return c, nil
}

func (m *MemStore) DeleteVisualCheck(_ context.Context, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.visualChecks[appID]; !ok {
		return ErrNotFound
	}
	delete(m.visualChecks, appID)
	return nil
}

func (m *MemStore) RecordReleaseVisualChecks(_ context.Context, now, since time.Time, limit int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	added := 0
	for _, d := range m.deployments {
		config, on := m.visualChecks[d.AppID]
		app := m.apps[d.AppID]
		if !on || m.releaseVisualChecks[d.ID] != nil || app.Status == AppDeleted || app.PreviewOfSlug != "" || !IsProductionScope(d.Scope) ||
			d.Status != DeployLive || d.CreatedAt.Before(config.EnabledAt) || d.CreatedAt.Before(since) || added == limit {
			continue
		}
		if m.releaseVisualChecks == nil {
			m.releaseVisualChecks = map[string]*memReleaseVisualCheck{}
		}
		m.releaseVisualChecks[d.ID] = &memReleaseVisualCheck{nextAttemptAt: now, ReleaseVisualCheck: ReleaseVisualCheck{DeploymentID: d.ID, AppID: d.AppID,
			AccountID: app.AccountID, BaseDeploymentID: m.visualCheckBaseLocked(d), Paths: config.Paths, Width: config.Width,
			MaxDifference: config.MaxDifference, State: api.VisualCheckPending, CreatedAt: now.UTC()}}
		added++
	}
	return added, nil
}

func (m *MemStore) visualCheckBaseLocked(d Deployment) string {
	serves := func(b Deployment) bool { return b.Status == DeployLive && b.TrafficPercent > 0 }
	var best Deployment
	for _, b := range m.deployments {
		checked := m.releaseVisualChecks[b.ID]
		if b.AppID != d.AppID || b.ID == d.ID || !IsProductionScope(b.Scope) || !b.CreatedAt.Before(d.CreatedAt) ||
			(!serves(b) && (b.Status != DeployLive && b.Status != DeploySuperseded || checked == nil || checked.FinishedAt == nil)) {
			continue
		}
		if best.ID == "" || serves(b) && !serves(best) || serves(b) == serves(best) && b.CreatedAt.After(best.CreatedAt) {
			best = b
		}
	}
	return best.ID
}

func (m *MemStore) ClaimReleaseVisualChecks(_ context.Context, now, leasedUntil time.Time, limit int, busyAccounts []string) ([]ReleaseVisualCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	busy := map[string]bool{}
	for _, id := range busyAccounts {
		busy[id] = true
	}
	due := slices.SortedFunc(maps.Values(m.releaseVisualChecks), func(a, b *memReleaseVisualCheck) int {
		return cmp.Or(a.nextAttemptAt.Compare(b.nextAttemptAt), cmp.Compare(a.DeploymentID, b.DeploymentID))
	})
	out := []ReleaseVisualCheck{}
	for _, c := range due {
		if c.State != api.VisualCheckPending || c.nextAttemptAt.After(now) || len(out) == limit || busy[c.AccountID] || m.deployments[c.DeploymentID].ID == "" {
			continue
		}
		busy[c.AccountID] = true
		c.Attempts++
		c.nextAttemptAt = leasedUntil
		out = append(out, c.copied())
	}
	return out, nil
}

// releaseVisualCheckLocked is the pending check that c still holds.
func (m *MemStore) releaseVisualCheckLocked(c ReleaseVisualCheck) (*memReleaseVisualCheck, error) {
	held := m.releaseVisualChecks[c.DeploymentID]
	if held == nil || held.State != api.VisualCheckPending || held.Attempts != c.Attempts {
		return nil, ErrNotFound
	}
	return held, nil
}

func (m *MemStore) RetryReleaseVisualCheck(_ context.Context, c ReleaseVisualCheck, at time.Time, detail string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	held, err := m.releaseVisualCheckLocked(c)
	if err == nil {
		held.nextAttemptAt, held.Detail = at, detail
	}
	return err
}

func (m *MemStore) FinishReleaseVisualCheck(_ context.Context, c ReleaseVisualCheck, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	held, err := m.releaseVisualCheckLocked(c)
	if err == nil {
		at := now.UTC()
		held.State, held.Detail, held.Pages, held.FinishedAt = c.State, c.Detail, slices.Clone(c.Pages), &at
	}
	return err
}

func (m *MemStore) ReleaseVisualCheck(_ context.Context, deploymentID string) (ReleaseVisualCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.releaseVisualChecks[deploymentID]
	if c == nil {
		return ReleaseVisualCheck{}, ErrNotFound
	}
	return c.copied(), nil
}

func (m *MemStore) AcceptReleaseVisualCheck(_ context.Context, deploymentID, by, comment string, now time.Time) (ReleaseVisualCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.releaseVisualChecks[deploymentID]
	switch {
	case c == nil:
		return ReleaseVisualCheck{}, ErrNotFound
	case c.State == api.VisualCheckPending:
		return ReleaseVisualCheck{}, ErrVisualCheckPending
	case c.AcceptedAt == nil:
		at := now.UTC()
		c.AcceptedAt, c.AcceptedBy, c.AcceptComment = &at, by, comment
	}
	return c.copied(), nil
}

func (m *MemStore) ReleaseVisualChecksWithOldPictures(_ context.Context, before time.Time, limit int) ([]ReleaseVisualCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ReleaseVisualCheck{}
	for _, c := range m.releaseVisualChecks {
		if c.FinishedAt != nil && c.FinishedAt.Before(before) && c.PicturesDeletedAt == nil &&
			(m.deployments[c.DeploymentID].Status != DeployLive || m.apps[c.AppID].Status == AppDeleted) {
			out = append(out, c.copied())
		}
	}
	slices.SortFunc(out, func(a, b ReleaseVisualCheck) int {
		return cmp.Or(a.FinishedAt.Compare(*b.FinishedAt), cmp.Compare(a.DeploymentID, b.DeploymentID))
	})
	return out[:min(len(out), limit)], nil
}

func (m *MemStore) MarkVisualCheckPicturesDeleted(_ context.Context, deploymentID string, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c := m.releaseVisualChecks[deploymentID]
	if c == nil || c.PicturesDeletedAt != nil {
		return ErrNotFound
	}
	at := now.UTC()
	c.PicturesDeletedAt = &at
	return nil
}

// OrphanedVisualCheckPictures finds the checks that outlived their release:
// MemStore has no cascade.
func (m *MemStore) OrphanedVisualCheckPictures(_ context.Context, limit int) ([]ReleaseVisualCheck, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ReleaseVisualCheck{}
	for id, c := range m.releaseVisualChecks {
		if _, kept := m.deployments[id]; !kept && len(out) < limit {
			out = append(out, ReleaseVisualCheck{DeploymentID: id, AccountID: c.AccountID, Pages: slices.Clone(c.Pages)})
		}
	}
	return out, nil
}

func (m *MemStore) ForgetOrphanedVisualCheckPictures(_ context.Context, deploymentID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, kept := m.deployments[deploymentID]; kept || m.releaseVisualChecks[deploymentID] == nil {
		return ErrNotFound
	}
	delete(m.releaseVisualChecks, deploymentID)
	return nil
}
