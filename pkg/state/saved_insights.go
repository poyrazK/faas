package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Saved insights (ADR-20261122190000): an environment's named analytics
// queries, run again on demand, and by meterd for digests and threshold
// alerts.

// ErrSavedInsightLimit is returned when an environment already holds the
// maximum number of saved insights.
var ErrSavedInsightLimit = errors.New("state: saved insight limit reached")

// ErrSavedInsightChanged is returned when a guarded update no longer matches.
var ErrSavedInsightChanged = errors.New("state: saved insight changed")

// Saved insight alert states.
const (
	SavedInsightOK     = "ok"
	SavedInsightFiring = "firing"
)

// SavedInsight is one saved analytics query, its schedule and its last run.
type SavedInsight struct {
	ID, AccountID, EnvironmentID, Key, Name, Kind string
	// Query is the kind's request without its range.
	Query                json.RawMessage
	RangeDays            int
	Digest               string
	AlertComparison      string
	AlertThreshold       float64
	AlertMinEntrants     int
	AlertSegmentProperty string
	ChannelIDs           []string
	AlertState           string
	LastValue            *float64
	LastRunAt            *time.Time
	LastError            string
	NextDigestAt         *time.Time
	NextCheckAt          *time.Time
	CreatedBy            string
	CreatedAt            time.Time
	UpdatedAt            time.Time
	// ExpectedUpdatedAt is an optional precondition for UpdateSavedInsight.
	ExpectedUpdatedAt *time.Time
	// Plan, ProjectID and EnvironmentSlug are set on claimed rows.
	Plan, ProjectID, EnvironmentSlug string
}

// SavedInsightSettle is the outcome of one scheduled run.
type SavedInsightSettle struct {
	ID                      string
	ClaimedUpdatedAt        time.Time
	ClaimedLeaseUntil       *time.Time
	Now                     time.Time
	LastValue               *float64
	LastError               string
	AlertState              string
	NextDigestAt            *time.Time
	NextCheckAt             *time.Time
	FunnelAlert             *api.FunnelAlertSnapshot
	RetentionAlert          *api.RetentionAlertSnapshot
	RetentionMissedAccounts []SavedRetentionMissedAccount
}

// SavedInsightStore keeps saved insights and leases the due ones.
type SavedInsightStore interface {
	CreateSavedInsight(ctx context.Context, in SavedInsight, maxInsights int) (SavedInsight, error)
	// UpdateSavedInsight replaces the definition and schedule of the saved
	// insight with in.EnvironmentID and in.Key.
	UpdateSavedInsight(ctx context.Context, in SavedInsight) (SavedInsight, error)
	GetSavedInsight(ctx context.Context, environmentID, key string) (SavedInsight, error)
	ListSavedInsights(ctx context.Context, environmentID string) ([]SavedInsight, error)
	DeleteSavedInsight(ctx context.Context, environmentID, key string) (bool, error)
	// ClaimDueSavedInsights leases up to limit saved insights whose next
	// check is due until leaseUntil.
	ClaimDueSavedInsights(ctx context.Context, now, leaseUntil time.Time, limit int) ([]SavedInsight, error)
	// SettleSavedInsight records a run and releases its lease. A saved
	// insight changed since its claim keeps its new schedule, and applied
	// is false.
	SettleSavedInsight(ctx context.Context, s SavedInsightSettle) (applied bool, err error)
	// ReleaseSavedInsight drops a claim's lease without recording a run.
	ReleaseSavedInsight(ctx context.Context, id string, claimedLeaseUntil time.Time) error
	// SavedInsightChannels returns the account's channels among ids.
	SavedInsightChannels(ctx context.Context, accountID string, ids []string) ([]NotificationChannel, error)
}

func pgFloat8(v *float64) pgtype.Float8 {
	if v == nil {
		return pgtype.Float8{}
	}
	return pgtype.Float8{Float64: *v, Valid: true}
}

func pgOptionalTimestamptz(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgTimestamptzUTC(*t)
}

func savedInsightFromRow(r sqlc.SavedInsight) SavedInsight {
	s := SavedInsight{
		ID: pgUUIDString(r.ID), AccountID: pgUUIDString(r.AccountID), EnvironmentID: pgUUIDString(r.EnvironmentID),
		Key: r.Key, Name: r.Name, Kind: r.Kind, Query: json.RawMessage(r.Query), RangeDays: int(r.RangeDays),
		Digest: r.Digest, AlertComparison: r.AlertComparison, AlertThreshold: r.AlertThreshold,
		AlertMinEntrants: int(r.AlertMinEntrants), AlertSegmentProperty: r.AlertSegmentProperty,
		ChannelIDs: pgUUIDStrings(r.ChannelIds), AlertState: r.AlertState, LastError: r.LastError,
		LastRunAt: optionalTimestamptz(r.LastRunAt), NextDigestAt: optionalTimestamptz(r.NextDigestAt),
		NextCheckAt: optionalTimestamptz(r.NextCheckAt), CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt.Time.UTC(),
		UpdatedAt: r.UpdatedAt.Time.UTC(),
	}
	if r.LastValue.Valid {
		v := r.LastValue.Float64
		s.LastValue = &v
	}
	switch s.AlertState {
	case "retention_ok":
		s.AlertState = SavedInsightOK
	case "retention_firing":
		s.AlertState = SavedInsightFiring
	}
	return s
}

func savedInsightErr(op string, err error) error {
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return ErrNotFound
	case isUniqueViolation(err):
		return ErrConflict
	default:
		return fmt.Errorf("saved insight %s: %w", op, err)
	}
}

// CreateSavedInsight implements SavedInsightStore.
func (s *PgStore) CreateSavedInsight(ctx context.Context, in SavedInsight, maxInsights int) (SavedInsight, error) {
	var row sqlc.SavedInsight
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		// Concurrent creates would each see room under the cap; the
		// environment row lock makes them take turns.
		if err := q.LockSavedInsightEnvironment(ctx, tx, uuidToPgtype(in.EnvironmentID)); err != nil {
			return err
		}
		var err error
		row, err = q.CreateSavedInsight(ctx, tx, sqlc.CreateSavedInsightParams{
			AccountID: uuidToPgtype(in.AccountID), EnvironmentID: uuidToPgtype(in.EnvironmentID), Key: in.Key, Name: in.Name,
			Kind: in.Kind, Query: []byte(in.Query), RangeDays: int32(in.RangeDays), Digest: in.Digest,
			AlertComparison: in.AlertComparison, AlertThreshold: in.AlertThreshold, AlertMinEntrants: int32(in.AlertMinEntrants),
			AlertSegmentProperty: in.AlertSegmentProperty,
			ChannelIds:           pgUUIDList(in.ChannelIDs),
			NextDigestAt:         pgOptionalTimestamptz(in.NextDigestAt), NextCheckAt: pgOptionalTimestamptz(in.NextCheckAt),
			CreatedBy: in.CreatedBy, MaxInsights: int64(maxInsights)})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return SavedInsight{}, ErrSavedInsightLimit
	}
	if err != nil {
		return SavedInsight{}, savedInsightErr("create", err)
	}
	return savedInsightFromRow(row), nil
}

// UpdateSavedInsight implements SavedInsightStore.
func (s *PgStore) UpdateSavedInsight(ctx context.Context, in SavedInsight) (SavedInsight, error) {
	row, err := sqlc.New().UpdateSavedInsight(ctx, s.pool, sqlc.UpdateSavedInsightParams{
		EnvironmentID: uuidToPgtype(in.EnvironmentID), Key: in.Key, Name: in.Name, Kind: in.Kind, Query: []byte(in.Query),
		RangeDays: int32(in.RangeDays), Digest: in.Digest, AlertComparison: in.AlertComparison,
		AlertThreshold: in.AlertThreshold, AlertMinEntrants: int32(in.AlertMinEntrants), AlertSegmentProperty: in.AlertSegmentProperty,
		ChannelIds:   pgUUIDList(in.ChannelIDs),
		NextDigestAt: pgOptionalTimestamptz(in.NextDigestAt), NextCheckAt: pgOptionalTimestamptz(in.NextCheckAt),
		ExpectedUpdatedAt: pgOptionalTimestamptz(in.ExpectedUpdatedAt)})
	if errors.Is(err, pgx.ErrNoRows) && in.ExpectedUpdatedAt != nil {
		return SavedInsight{}, ErrSavedInsightChanged
	}
	if err != nil {
		return SavedInsight{}, savedInsightErr("update", err)
	}
	return savedInsightFromRow(row), nil
}

// GetSavedInsight implements SavedInsightStore.
func (s *PgStore) GetSavedInsight(ctx context.Context, environmentID, key string) (SavedInsight, error) {
	row, err := sqlc.New().GetSavedInsight(ctx, s.pool, sqlc.GetSavedInsightParams{EnvironmentID: uuidToPgtype(environmentID), Key: key})
	if err != nil {
		return SavedInsight{}, savedInsightErr("get", err)
	}
	return savedInsightFromRow(row), nil
}

// ListSavedInsights implements SavedInsightStore.
func (s *PgStore) ListSavedInsights(ctx context.Context, environmentID string) ([]SavedInsight, error) {
	rows, err := sqlc.New().ListSavedInsights(ctx, s.pool, uuidToPgtype(environmentID))
	if err != nil {
		return nil, savedInsightErr("list", err)
	}
	out := make([]SavedInsight, 0, len(rows))
	for _, r := range rows {
		out = append(out, savedInsightFromRow(r))
	}
	return out, nil
}

// DeleteSavedInsight implements SavedInsightStore.
func (s *PgStore) DeleteSavedInsight(ctx context.Context, environmentID, key string) (bool, error) {
	n, err := sqlc.New().DeleteSavedInsight(ctx, s.pool, sqlc.DeleteSavedInsightParams{EnvironmentID: uuidToPgtype(environmentID), Key: key})
	if err != nil {
		return false, savedInsightErr("delete", err)
	}
	return n > 0, nil
}

// ClaimDueSavedInsights implements SavedInsightStore.
func (s *PgStore) ClaimDueSavedInsights(ctx context.Context, now, leaseUntil time.Time, limit int) ([]SavedInsight, error) {
	rows, err := sqlc.New().ClaimDueSavedInsights(ctx, s.pool, sqlc.ClaimDueSavedInsightsParams{
		Now: pgTimestamptzUTC(now), LeaseUntil: pgTimestamptzUTC(leaseUntil), MaxRows: int32(limit)})
	if err != nil {
		return nil, savedInsightErr("claim", err)
	}
	out := make([]SavedInsight, 0, len(rows))
	for _, r := range rows {
		si := savedInsightFromRow(sqlc.SavedInsight{
			ID: r.ID, AccountID: r.AccountID, EnvironmentID: r.EnvironmentID, Key: r.Key, Name: r.Name, Kind: r.Kind,
			Query: r.Query, RangeDays: r.RangeDays, Digest: r.Digest, AlertComparison: r.AlertComparison,
			AlertThreshold: r.AlertThreshold, AlertMinEntrants: r.AlertMinEntrants, AlertSegmentProperty: r.AlertSegmentProperty,
			ChannelIds: r.ChannelIds, AlertState: r.AlertState, LastValue: r.LastValue,
			LastRunAt: r.LastRunAt, LastError: r.LastError, NextDigestAt: r.NextDigestAt, NextCheckAt: r.NextCheckAt,
			LeaseUntil: r.LeaseUntil, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt})
		si.Plan, si.ProjectID, si.EnvironmentSlug = r.Plan, pgUUIDString(r.ProjectID), r.EnvironmentSlug
		out = append(out, si)
	}
	return out, nil
}

// SettleSavedInsight implements SavedInsightStore.
func (s *PgStore) SettleSavedInsight(ctx context.Context, st SavedInsightSettle) (bool, error) {
	q := sqlc.New()
	args := sqlc.SettleSavedInsightParams{
		LastValue: pgFloat8(st.LastValue), Now: pgTimestamptzUTC(st.Now), LastError: truncateUTF8(st.LastError, 512),
		AlertState: st.AlertState, NextDigestAt: pgOptionalTimestamptz(st.NextDigestAt),
		NextCheckAt: pgOptionalTimestamptz(st.NextCheckAt), ID: uuidToPgtype(st.ID),
		ClaimedUpdatedAt:  pgTimestamptzUTC(st.ClaimedUpdatedAt),
		ClaimedLeaseUntil: pgOptionalTimestamptz(st.ClaimedLeaseUntil),
	}
	var n int64
	var err error
	if st.FunnelAlert == nil && st.RetentionAlert == nil {
		n, err = q.SettleSavedInsight(ctx, s.pool, args)
	} else {
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			count, err := q.SettleSavedInsight(ctx, tx, args)
			n = count
			if err != nil || count == 0 {
				return err
			}
			if alert := st.RetentionAlert; alert != nil {
				snapshot, err := json.Marshal(alert)
				if err != nil {
					return fmt.Errorf("encode saved retention alert: %w", err)
				}
				alertID := uuidToPgtype(alert.ID)
				if err := q.InsertSavedRetentionAlert(ctx, tx, sqlc.InsertSavedRetentionAlertParams{
					SavedInsightID: args.ID, ID: alertID, Snapshot: snapshot,
				}); err != nil {
					return err
				}
				return insertSavedRetentionMissedAccounts(ctx, tx, args.ID, alertID, st.RetentionMissedAccounts)
			}
			alert := st.FunnelAlert
			snapshot, err := json.Marshal(alert)
			if err != nil {
				return fmt.Errorf("encode saved funnel alert: %w", err)
			}
			return q.InsertSavedFunnelAlert(ctx, tx, sqlc.InsertSavedFunnelAlertParams{
				ID: uuidToPgtype(alert.ID), SavedInsightID: args.ID,
				OccurredAt: pgTimestamptzUTC(alert.OccurredAt), Transition: alert.Transition,
				DropFraction: alert.Drop, Snapshot: snapshot,
			})
		})
	}
	if err != nil {
		return false, savedInsightErr("settle", err)
	}
	if n > 0 {
		return true, nil
	}
	// An edit keeps its schedule, and another claim keeps its lease.
	return false, s.releaseSavedInsight(ctx, st.ID, st.ClaimedLeaseUntil)
}

// ReleaseSavedInsight implements SavedInsightStore.
func (s *PgStore) ReleaseSavedInsight(ctx context.Context, id string, claimedLeaseUntil time.Time) error {
	return s.releaseSavedInsight(ctx, id, &claimedLeaseUntil)
}

func (s *PgStore) releaseSavedInsight(ctx context.Context, id string, claimedLeaseUntil *time.Time) error {
	if err := sqlc.New().ReleaseSavedInsightLease(ctx, s.pool, sqlc.ReleaseSavedInsightLeaseParams{
		ID: uuidToPgtype(id), ClaimedLeaseUntil: pgOptionalTimestamptz(claimedLeaseUntil),
	}); err != nil {
		return savedInsightErr("release", err)
	}
	return nil
}

// SavedInsightChannels implements SavedInsightStore.
func (s *PgStore) SavedInsightChannels(ctx context.Context, accountID string, ids []string) ([]NotificationChannel, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := sqlc.New().SavedInsightChannels(ctx, s.pool, sqlc.SavedInsightChannelsParams{
		AccountID: uuidToPgtype(accountID), ChannelIds: pgUUIDList(ids)})
	if err != nil {
		return nil, savedInsightErr("channels", err)
	}
	out := make([]NotificationChannel, 0, len(rows))
	for _, r := range rows {
		out = append(out, channelFromRow(r))
	}
	return out, nil
}

// MemStore.

func cloneSavedInsight(s SavedInsight) SavedInsight {
	s.Query = slices.Clone(s.Query)
	s.ChannelIDs = slices.Clone(s.ChannelIDs)
	for _, p := range []**time.Time{&s.LastRunAt, &s.NextDigestAt, &s.NextCheckAt} {
		if *p != nil {
			t := **p
			*p = &t
		}
	}
	if s.LastValue != nil {
		v := *s.LastValue
		s.LastValue = &v
	}
	return s
}

func (m *MemStore) memSavedInsight(environmentID, key string) *memSavedInsightRow {
	for _, s := range m.savedInsights {
		if s.EnvironmentID == environmentID && s.Key == key {
			return s
		}
	}
	return nil
}

type memSavedInsightRow struct {
	SavedInsight
	leaseUntil time.Time
}

// CreateSavedInsight implements SavedInsightStore.
func (m *MemStore) CreateSavedInsight(_ context.Context, in SavedInsight, maxInsights int) (SavedInsight, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.memSavedInsight(in.EnvironmentID, in.Key) != nil {
		return SavedInsight{}, ErrConflict
	}
	n := 0
	for _, s := range m.savedInsights {
		if s.EnvironmentID == in.EnvironmentID {
			n++
		}
	}
	if n >= maxInsights {
		return SavedInsight{}, ErrSavedInsightLimit
	}
	if m.savedInsights == nil {
		m.savedInsights = map[string]*memSavedInsightRow{}
	}
	now := time.Now().UTC()
	in.ID, in.AlertState, in.CreatedAt, in.UpdatedAt = uuid.NewString(), SavedInsightOK, now, now
	in.LastValue, in.LastRunAt, in.LastError = nil, nil, ""
	m.savedInsights[in.ID] = &memSavedInsightRow{SavedInsight: cloneSavedInsight(in)}
	return cloneSavedInsight(in), nil
}

// UpdateSavedInsight implements SavedInsightStore.
func (m *MemStore) UpdateSavedInsight(_ context.Context, in SavedInsight) (SavedInsight, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.memSavedInsight(in.EnvironmentID, in.Key)
	if in.ExpectedUpdatedAt != nil && (s == nil || !s.UpdatedAt.Equal(*in.ExpectedUpdatedAt)) {
		return SavedInsight{}, ErrSavedInsightChanged
	}
	if s == nil {
		return SavedInsight{}, ErrNotFound
	}
	if s.AlertComparison != in.AlertComparison || s.AlertThreshold != in.AlertThreshold || s.AlertMinEntrants != in.AlertMinEntrants ||
		string(s.Query) != string(in.Query) || s.RangeDays != in.RangeDays {
		s.AlertState = SavedInsightOK
	}
	if s.AlertComparison != in.AlertComparison &&
		(s.AlertMinEntrants > 0 || in.AlertMinEntrants > 0) {
		s.LastValue = nil
	}
	s.Name, s.Kind, s.Query, s.RangeDays, s.Digest = in.Name, in.Kind, slices.Clone(in.Query), in.RangeDays, in.Digest
	s.AlertComparison, s.AlertThreshold, s.ChannelIDs = in.AlertComparison, in.AlertThreshold, slices.Clone(in.ChannelIDs)
	s.AlertMinEntrants = in.AlertMinEntrants
	s.AlertSegmentProperty = in.AlertSegmentProperty
	s.NextDigestAt, s.NextCheckAt = in.NextDigestAt, in.NextCheckAt
	s.UpdatedAt = time.Now().UTC()
	return cloneSavedInsight(s.SavedInsight), nil
}

// GetSavedInsight implements SavedInsightStore.
func (m *MemStore) GetSavedInsight(_ context.Context, environmentID, key string) (SavedInsight, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.memSavedInsight(environmentID, key)
	if s == nil {
		return SavedInsight{}, ErrNotFound
	}
	return cloneSavedInsight(s.SavedInsight), nil
}

// ListSavedInsights implements SavedInsightStore.
func (m *MemStore) ListSavedInsights(_ context.Context, environmentID string) ([]SavedInsight, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SavedInsight{}
	for _, s := range m.savedInsights {
		if s.EnvironmentID == environmentID {
			out = append(out, cloneSavedInsight(s.SavedInsight))
		}
	}
	slices.SortFunc(out, func(a, b SavedInsight) int { return compareStrings(a.Key, b.Key) })
	return out, nil
}

// DeleteSavedInsight implements SavedInsightStore.
func (m *MemStore) DeleteSavedInsight(_ context.Context, environmentID, key string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.memSavedInsight(environmentID, key)
	if s == nil {
		return false, nil
	}
	delete(m.savedInsights, s.ID)
	delete(m.savedFunnelAlerts, s.ID)
	delete(m.savedRetentionAlerts, s.ID)
	if monitor := m.funnelReleaseMonitors[environmentID]; monitor != nil && monitor.reportID == s.ID {
		delete(m.funnelReleaseMonitors, environmentID)
	}
	return true, nil
}

// ClaimDueSavedInsights implements SavedInsightStore.
func (m *MemStore) ClaimDueSavedInsights(_ context.Context, now, leaseUntil time.Time, limit int) ([]SavedInsight, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []*memSavedInsightRow
	for _, s := range m.savedInsights {
		if s.NextCheckAt != nil && !s.NextCheckAt.After(now) && s.leaseUntil.Before(now) {
			due = append(due, s)
		}
	}
	slices.SortFunc(due, func(a, b *memSavedInsightRow) int {
		if c := a.NextCheckAt.Compare(*b.NextCheckAt); c != 0 {
			return c
		}
		return compareStrings(a.ID, b.ID)
	})
	out := []SavedInsight{}
	for _, s := range due[:min(limit, len(due))] {
		s.leaseUntil = leaseUntil
		si := cloneSavedInsight(s.SavedInsight)
		if a, ok := m.accounts[s.AccountID]; ok {
			si.Plan = string(a.Plan)
		}
		for _, env := range m.projectEnvironments {
			if env.ID == s.EnvironmentID {
				si.ProjectID, si.EnvironmentSlug = env.ProjectID, env.Slug
			}
		}
		out = append(out, si)
	}
	return out, nil
}

// SettleSavedInsight implements SavedInsightStore.
func (m *MemStore) SettleSavedInsight(_ context.Context, st SavedInsightSettle) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.savedInsights[st.ID]
	if !ok || (st.ClaimedLeaseUntil != nil && !s.leaseUntil.Equal(*st.ClaimedLeaseUntil)) {
		return false, nil
	}
	if !s.UpdatedAt.Equal(st.ClaimedUpdatedAt) {
		s.leaseUntil = time.Time{}
		return false, nil
	}
	if st.FunnelAlert != nil {
		if err := m.recordSavedFunnelAlert(st.ID, *st.FunnelAlert); err != nil {
			return false, err
		}
	}
	if st.RetentionAlert != nil {
		if err := m.recordSavedRetentionAlert(st.ID, *st.RetentionAlert, st.RetentionMissedAccounts); err != nil {
			return false, err
		}
	}
	s.leaseUntil = time.Time{}
	now := st.Now.UTC()
	s.LastValue, s.LastRunAt, s.LastError, s.AlertState = st.LastValue, &now, st.LastError, st.AlertState
	s.NextDigestAt, s.NextCheckAt = st.NextDigestAt, st.NextCheckAt
	return true, nil
}

// ReleaseSavedInsight implements SavedInsightStore.
func (m *MemStore) ReleaseSavedInsight(_ context.Context, id string, claimedLeaseUntil time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.savedInsights[id]; ok && s.leaseUntil.Equal(claimedLeaseUntil) {
		s.leaseUntil = time.Time{}
	}
	return nil
}

// SavedInsightChannels implements SavedInsightStore.
func (m *MemStore) SavedInsightChannels(_ context.Context, accountID string, ids []string) ([]NotificationChannel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []NotificationChannel
	for _, c := range m.notificationChannels[accountID] {
		if slices.Contains(ids, c.ID) {
			out = append(out, c)
		}
	}
	slices.SortFunc(out, func(a, b NotificationChannel) int { return compareStrings(a.ID, b.ID) })
	return out, nil
}
