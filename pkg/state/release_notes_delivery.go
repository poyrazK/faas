package state

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// States of a release's announcement (ADR-20261229180000).
const (
	ReleaseNotesSendPending = "pending"
	ReleaseNotesSendSent    = "sent"
	ReleaseNotesSendSkipped = "skipped"
)

// ReleaseNotesDelivery is an app whose release notes are sent to ChannelIDs
// and to the webhooks that name release.notes.ready.
type ReleaseNotesDelivery struct {
	AppID, AccountID     string
	ChannelIDs           []string
	UpdatedBy            string
	EnabledAt, UpdatedAt time.Time
}

// ReleaseNotesSend is one release to announce. Attempts identifies the claim:
// an outcome recorded with an older one is refused with ErrNotFound.
type ReleaseNotesSend struct {
	DeploymentID, AppID, State string
	Attempts                   int
	FinishedAt                 *time.Time
}

// ReleaseNotesSendStatus is the app's newest announcement. ChannelState is
// empty when no channel was told.
type ReleaseNotesSendStatus struct {
	ReleaseNotesSend
	Revision                   int
	ChannelState, ChannelError string
}

// ReleaseNotesDeliveryStore sends each production release's notes once.
type ReleaseNotesDeliveryStore interface {
	SetReleaseNotesDelivery(ctx context.Context, d ReleaseNotesDelivery, now time.Time) (ReleaseNotesDelivery, error)
	ReleaseNotesDelivery(ctx context.Context, appID string) (ReleaseNotesDelivery, error)
	DeleteReleaseNotesDelivery(ctx context.Context, appID string) error
	// CountReleaseNotesWebhooks counts the enabled app and account webhooks
	// that name release.notes.ready and would hear about the app.
	CountReleaseNotesWebhooks(ctx context.Context, appID string) (int, error)
	LatestReleaseNotesSend(ctx context.Context, appID string) (ReleaseNotesSendStatus, error)

	// RecordReleaseNotesSends adds the releases that took over production
	// since both since and the app's EnabledAt.
	RecordReleaseNotesSends(ctx context.Context, now, since time.Time, limit int) (int, error)
	ClaimReleaseNotesSends(ctx context.Context, now, leasedUntil time.Time, limit int) ([]ReleaseNotesSend, error)
	RetryReleaseNotesSend(ctx context.Context, send ReleaseNotesSend, at time.Time) error
	SkipReleaseNotesSend(ctx context.Context, send ReleaseNotesSend, now time.Time) error
	// FinishReleaseNotesSend queues the notice for the app's channels and the
	// payload for its webhooks, and marks the release sent, all or nothing.
	FinishReleaseNotesSend(ctx context.Context, send ReleaseNotesSend, notice, webhook json.RawMessage, now time.Time) error
}

var (
	_ ReleaseNotesDeliveryStore = (*PgStore)(nil)
	_ ReleaseNotesDeliveryStore = (*MemStore)(nil)
)

func (s *PgStore) SetReleaseNotesDelivery(ctx context.Context, d ReleaseNotesDelivery, now time.Time) (ReleaseNotesDelivery, error) {
	app, err := parsePgUUID(d.AppID)
	if err != nil {
		return ReleaseNotesDelivery{}, ErrNotFound
	}
	account, err := parsePgUUID(d.AccountID)
	if err != nil {
		return ReleaseNotesDelivery{}, ErrNotFound
	}
	channels := make([]pgtype.UUID, 0, len(d.ChannelIDs))
	for _, raw := range d.ChannelIDs {
		id, err := parsePgUUID(raw)
		if err != nil {
			return ReleaseNotesDelivery{}, ErrNotFound
		}
		channels = append(channels, id)
	}
	row, err := sqlc.New().SetReleaseNotesDelivery(ctx, s.pool, sqlc.SetReleaseNotesDeliveryParams{AppID: app, AccountID: account,
		ChannelIds: channels, UpdatedBy: d.UpdatedBy, Now: pgTime(now)})
	if err != nil {
		return ReleaseNotesDelivery{}, fmt.Errorf("state: set release notes delivery: %w", mapErr(err))
	}
	return releaseNotesDelivery(row), nil
}

func releaseNotesDelivery(row sqlc.AppReleaseNotesDelivery) ReleaseNotesDelivery {
	out := ReleaseNotesDelivery{AppID: pgUUIDString(row.AppID), AccountID: pgUUIDString(row.AccountID), ChannelIDs: []string{},
		UpdatedBy: row.UpdatedBy, EnabledAt: row.EnabledAt.Time.UTC(), UpdatedAt: row.UpdatedAt.Time.UTC()}
	for _, id := range row.ChannelIds {
		out.ChannelIDs = append(out.ChannelIDs, pgUUIDString(id))
	}
	return out
}

func (s *PgStore) ReleaseNotesDelivery(ctx context.Context, appID string) (ReleaseNotesDelivery, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return ReleaseNotesDelivery{}, ErrNotFound
	}
	row, err := sqlc.New().GetReleaseNotesDelivery(ctx, s.pool, app)
	if err != nil {
		return ReleaseNotesDelivery{}, mapErr(err)
	}
	return releaseNotesDelivery(row), nil
}

func (s *PgStore) DeleteReleaseNotesDelivery(ctx context.Context, appID string) error {
	app, err := parsePgUUID(appID)
	if err != nil {
		return ErrNotFound
	}
	return oneRow(sqlc.New().DeleteReleaseNotesDelivery(ctx, s.pool, app))
}

// oneRow turns a statement that changed nothing into ErrNotFound.
func oneRow(rows int64, err error) error {
	if err != nil {
		return mapErr(err)
	}
	if rows == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) CountReleaseNotesWebhooks(ctx context.Context, appID string) (int, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return 0, ErrNotFound
	}
	n, err := sqlc.New().CountReleaseNotesWebhooks(ctx, s.pool, app)
	if err != nil {
		return 0, fmt.Errorf("state: count release notes webhooks: %w", err)
	}
	return int(n), nil
}

func (s *PgStore) LatestReleaseNotesSend(ctx context.Context, appID string) (ReleaseNotesSendStatus, error) {
	app, err := parsePgUUID(appID)
	if err != nil {
		return ReleaseNotesSendStatus{}, ErrNotFound
	}
	row, err := sqlc.New().LatestReleaseNotesSend(ctx, s.pool, app)
	if err != nil {
		return ReleaseNotesSendStatus{}, mapErr(err)
	}
	out := ReleaseNotesSendStatus{Revision: int(row.Revision), ChannelState: row.ChannelState, ChannelError: row.ChannelError,
		ReleaseNotesSend: ReleaseNotesSend{DeploymentID: pgUUIDString(row.DeploymentID), AppID: appID, State: row.State}}
	if row.FinishedAt.Valid {
		at := row.FinishedAt.Time.UTC()
		out.FinishedAt = &at
	}
	return out, nil
}

func (s *PgStore) RecordReleaseNotesSends(ctx context.Context, now, since time.Time, limit int) (int, error) {
	n, err := sqlc.New().RecordReleaseNotesSends(ctx, s.pool, sqlc.RecordReleaseNotesSendsParams{Now: pgTime(now), Since: pgTime(since), MaxRows: int32(limit)})
	if err != nil {
		return 0, fmt.Errorf("state: record release notes sends: %w", err)
	}
	return int(n), nil
}

func (s *PgStore) ClaimReleaseNotesSends(ctx context.Context, now, leasedUntil time.Time, limit int) ([]ReleaseNotesSend, error) {
	rows, err := sqlc.New().ClaimReleaseNotesSends(ctx, s.pool, sqlc.ClaimReleaseNotesSendsParams{Now: pgTime(now), LeasedUntil: pgTime(leasedUntil), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("state: claim release notes sends: %w", err)
	}
	out := make([]ReleaseNotesSend, 0, len(rows))
	for _, row := range rows {
		out = append(out, ReleaseNotesSend{DeploymentID: pgUUIDString(row.DeploymentID), AppID: pgUUIDString(row.AppID), State: row.State, Attempts: int(row.Attempts)})
	}
	return out, nil
}

func (s *PgStore) RetryReleaseNotesSend(ctx context.Context, send ReleaseNotesSend, at time.Time) error {
	id, err := parsePgUUID(send.DeploymentID)
	if err != nil {
		return ErrNotFound
	}
	return oneRow(sqlc.New().RetryReleaseNotesSend(ctx, s.pool, sqlc.RetryReleaseNotesSendParams{DeploymentID: id, Attempts: int32(send.Attempts), NextAttemptAt: pgTime(at)}))
}

func (s *PgStore) SkipReleaseNotesSend(ctx context.Context, send ReleaseNotesSend, now time.Time) error {
	id, err := parsePgUUID(send.DeploymentID)
	if err != nil {
		return ErrNotFound
	}
	return oneRow(sqlc.New().SkipReleaseNotesSend(ctx, s.pool, sqlc.SkipReleaseNotesSendParams{DeploymentID: id, Attempts: int32(send.Attempts), Now: pgTime(now)}))
}

func (s *PgStore) FinishReleaseNotesSend(ctx context.Context, send ReleaseNotesSend, notice, webhook json.RawMessage, now time.Time) error {
	id, err := parsePgUUID(send.DeploymentID)
	if err != nil {
		return ErrNotFound
	}
	row, err := sqlc.New().FinishReleaseNotesSend(ctx, s.pool, sqlc.FinishReleaseNotesSendParams{DeploymentID: id, Attempts: int32(send.Attempts),
		Notice: notice, Webhook: webhook, Now: pgTime(now)})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("state: finish release notes send: %w", err)
	}
	return oneRow(row.Finished, nil)
}

// memReleaseNotesSend adds the times MemStore needs.
type memReleaseNotesSend struct {
	ReleaseNotesSend
	createdAt, nextAttemptAt time.Time
}

func (m *MemStore) SetReleaseNotesDelivery(_ context.Context, d ReleaseNotesDelivery, now time.Time) (ReleaseNotesDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d.ChannelIDs = append([]string{}, d.ChannelIDs...)
	d.EnabledAt, d.UpdatedAt = now.UTC(), now.UTC()
	if old, ok := m.releaseNotesDeliveries[d.AppID]; ok {
		d.EnabledAt = old.EnabledAt
	}
	if m.releaseNotesDeliveries == nil {
		m.releaseNotesDeliveries = map[string]ReleaseNotesDelivery{}
	}
	m.releaseNotesDeliveries[d.AppID] = d
	return d, nil
}

func (m *MemStore) ReleaseNotesDelivery(_ context.Context, appID string) (ReleaseNotesDelivery, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d, ok := m.releaseNotesDeliveries[appID]
	if !ok {
		return ReleaseNotesDelivery{}, ErrNotFound
	}
	d.ChannelIDs = slices.Clone(d.ChannelIDs)
	return d, nil
}

func (m *MemStore) DeleteReleaseNotesDelivery(_ context.Context, appID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.releaseNotesDeliveries[appID]; !ok {
		return ErrNotFound
	}
	delete(m.releaseNotesDeliveries, appID)
	return nil
}

func (m *MemStore) releaseNotesWebhooksLocked(app App) []AppWebhook {
	var out []AppWebhook
	for _, hook := range m.appWebhooks {
		if releaseWebhookMatchesSource(hook, app, AppWebhookEventReleaseNotesReady) &&
			(hook.Scope != AppWebhookScopeAccount || m.accountMaySeeOrgLocked(hook.AccountID, app.OrgID)) {
			out = append(out, hook)
		}
	}
	return out
}

func (m *MemStore) CountReleaseNotesWebhooks(_ context.Context, appID string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.releaseNotesWebhooksLocked(m.apps[appID])), nil
}

func (m *MemStore) LatestReleaseNotesSend(_ context.Context, appID string) (ReleaseNotesSendStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var latest *memReleaseNotesSend
	for _, s := range m.releaseNotesSends {
		if s.AppID == appID && (latest == nil || cmp.Or(s.createdAt.Compare(latest.createdAt),
			cmp.Compare(m.deployments[s.DeploymentID].Revision, m.deployments[latest.DeploymentID].Revision)) > 0) {
			latest = s
		}
	}
	if latest == nil {
		return ReleaseNotesSendStatus{}, ErrNotFound
	}
	out := ReleaseNotesSendStatus{ReleaseNotesSend: latest.ReleaseNotesSend, Revision: m.deployments[latest.DeploymentID].Revision}
	for _, e := range m.releaseApprovalEvents {
		if e.DeploymentID == latest.DeploymentID && e.Event == ReleaseApprovalEventReleaseNotes {
			out.ChannelState, out.ChannelError = e.State, e.LastError
		}
	}
	return out, nil
}

func (m *MemStore) RecordReleaseNotesSends(_ context.Context, now, since time.Time, limit int) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	added := 0
	for _, d := range m.deployments {
		config, on := m.releaseNotesDeliveries[d.AppID]
		app := m.apps[d.AppID]
		if !on || m.releaseNotesSends[d.ID] != nil || app.Status == AppDeleted || app.PreviewOfSlug != "" || !IsProductionScope(d.Scope) ||
			added == limit || !m.releaseTookOverLocked(d, config.EnabledAt, since) {
			continue
		}
		if m.releaseNotesSends == nil {
			m.releaseNotesSends = map[string]*memReleaseNotesSend{}
		}
		m.releaseNotesSends[d.ID] = &memReleaseNotesSend{ReleaseNotesSend: ReleaseNotesSend{DeploymentID: d.ID, AppID: d.AppID, State: ReleaseNotesSendPending},
			createdAt: now, nextAttemptAt: now}
		added++
	}
	return added, nil
}

func (m *MemStore) releaseTookOverLocked(d Deployment, enabledAt, since time.Time) bool {
	recent := func(at time.Time) bool { return !at.IsZero() && !at.Before(enabledAt) && !at.Before(since) }
	if first, served := m.deploymentFirstTraffic[d.ID]; served && d.RolloutState == "complete" && (d.Status == DeployLive || d.Status == DeploySuperseded) &&
		(d.CanaryTotalSteps > 0 || d.TrafficPercent == 100 || first.baseline.EnteredAtFullTraffic || d.PromotedAt != nil) {
		if recent(first.recordedAt) || d.CanaryTotalSteps > 0 && d.RolloutCompletedAt != nil && recent(*d.RolloutCompletedAt) ||
			d.PromotedAt != nil && recent(*d.PromotedAt) && !m.newerReleaseServedLocked(d) {
			return true
		}
	}
	return slices.ContainsFunc(m.projectReleaseActivations[d.ID], func(r deploymentReleaseReceipt) bool {
		a := r.baseline.ProjectActivation
		return IsProductionScope(a.Environment) && m.projectReleaseSets[a.ReleaseID].RollbackSourceReleaseID == "" && recent(r.recordedAt)
	})
}

// newerReleaseServedLocked tells a rollback to d from d's own takeover.
func (m *MemStore) newerReleaseServedLocked(d Deployment) bool {
	for _, other := range m.deployments {
		if _, served := m.deploymentFirstTraffic[other.ID]; served && other.AppID == d.AppID && IsProductionScope(other.Scope) && other.CreatedAt.After(d.CreatedAt) {
			return true
		}
	}
	return false
}

func (m *MemStore) ClaimReleaseNotesSends(_ context.Context, now, leasedUntil time.Time, limit int) ([]ReleaseNotesSend, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []ReleaseNotesSend{}
	for _, s := range m.releaseNotesSends {
		if s.State != ReleaseNotesSendPending || s.nextAttemptAt.After(now) || len(out) == limit {
			continue
		}
		s.Attempts++
		s.nextAttemptAt = leasedUntil
		out = append(out, s.ReleaseNotesSend)
	}
	return out, nil
}

// releaseNotesSendLocked is the pending send that send still holds.
func (m *MemStore) releaseNotesSendLocked(send ReleaseNotesSend) (*memReleaseNotesSend, error) {
	s := m.releaseNotesSends[send.DeploymentID]
	if s == nil || s.State != ReleaseNotesSendPending || s.Attempts != send.Attempts {
		return nil, ErrNotFound
	}
	return s, nil
}

func (m *MemStore) RetryReleaseNotesSend(_ context.Context, send ReleaseNotesSend, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.releaseNotesSendLocked(send)
	if err == nil {
		s.nextAttemptAt = at
	}
	return err
}

func (m *MemStore) SkipReleaseNotesSend(_ context.Context, send ReleaseNotesSend, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.releaseNotesSendLocked(send)
	if err == nil {
		at := now.UTC()
		s.State, s.FinishedAt = ReleaseNotesSendSkipped, &at
	}
	return err
}

func (m *MemStore) FinishReleaseNotesSend(_ context.Context, send ReleaseNotesSend, notice, webhook json.RawMessage, now time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, err := m.releaseNotesSendLocked(send)
	if err != nil {
		return err
	}
	at := now.UTC()
	s.State, s.FinishedAt = ReleaseNotesSendSent, &at
	config, on := m.releaseNotesDeliveries[s.AppID]
	if !on {
		return nil
	}
	app := m.apps[s.AppID]
	if len(config.ChannelIDs) > 0 {
		if m.releaseApprovalEvents == nil {
			m.releaseApprovalEvents = map[string]ReleaseApprovalEvent{}
		}
		id := uuid.NewString()
		m.releaseApprovalEvents[id] = ReleaseApprovalEvent{ID: id, AccountID: app.AccountID, AppID: app.ID, DeploymentID: s.DeploymentID,
			Event: ReleaseApprovalEventReleaseNotes, ChannelIDs: slices.Clone(config.ChannelIDs), Payload: slices.Clone(notice),
			State: ReleaseApprovalEventPending, NextAttemptAt: at, CreatedAt: at}
	}
	for _, hook := range m.releaseNotesWebhooksLocked(app) {
		id := newID()
		m.appWebhookDeliveries[id] = AppWebhookDelivery{ID: id, WebhookID: hook.ID, AppID: app.ID, AccountID: app.AccountID,
			Event: AppWebhookEventReleaseNotesReady, Payload: slices.Clone(webhook), Status: AppWebhookDeliveryPending,
			NextAttemptAt: at, CreatedAt: at, UpdatedAt: at}
	}
	return nil
}
