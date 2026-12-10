package state

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AlertWebhookStandDown holds the destination and outcome of a closed episode.
type AlertWebhookStandDown struct {
	ID       string
	Rule     AlertRule
	QueuedAt time.Time
	Attempts int
	Observed *float64
	Reason   string
}

type AlertWebhookStandDownStore interface {
	DueAlertWebhookStandDowns(ctx context.Context, now time.Time, maxRows int) ([]AlertWebhookStandDown, error)
	DeleteAlertWebhookStandDown(ctx context.Context, id string) error
	RetryAlertWebhookStandDown(ctx context.Context, id string, next time.Time) error
	LeaseAlertWebhookStandDown(ctx context.Context, id string, now, until time.Time) ([]byte, bool, error)
	FinishAlertWebhookStandDown(ctx context.Context, id string, lease, next time.Time, sent bool) error
}

func (s *PgStore) DueAlertWebhookStandDowns(ctx context.Context, now time.Time, maxRows int) ([]AlertWebhookStandDown, error) {
	rows, err := sqlc.New().DueAlertWebhookStandDowns(ctx, s.pool, sqlc.DueAlertWebhookStandDownsParams{
		Now: pgtype.Timestamptz{Time: now.UTC(), Valid: true}, MaxRows: int32(maxRows),
	})
	if err != nil {
		return nil, err
	}
	notices := make([]AlertWebhookStandDown, 0, len(rows))
	for _, row := range rows {
		rule := AlertRule{
			ID: uuid.UUID(row.RuleID.Bytes).String(), Name: row.RuleName,
			Metric: AlertMetric(row.Metric), Comparison: AlertComparison(row.Comparison), Threshold: row.Threshold,
			WindowSpec: AlertWindowSpec(row.WindowSpec), EnvironmentScope: row.EnvironmentScope,
			WebhookURL: row.WebhookUrl, WebhookSecretSealed: row.WebhookSecretSealed,
		}
		if row.AppID.Valid {
			rule.AppID = uuid.UUID(row.AppID.Bytes).String()
		}
		if row.EnvironmentID.Valid {
			rule.EnvironmentID = uuid.UUID(row.EnvironmentID.Bytes).String()
		}
		var observed *float64
		if row.Observed.Valid {
			observed = &row.Observed.Float64
		}
		notices = append(notices, AlertWebhookStandDown{
			Observed: observed, Reason: row.Reason,
			ID: uuid.UUID(row.ID.Bytes).String(), Rule: rule, QueuedAt: row.QueuedAt.Time.UTC(), Attempts: int(row.Attempts),
		})
	}
	return notices, nil
}

func (s *PgStore) DeleteAlertWebhookStandDown(ctx context.Context, id string) error {
	key, err := alertPgUUID(id)
	if err != nil {
		return err
	}
	return sqlc.New().DeleteAlertWebhookStandDown(ctx, s.pool, key)
}

func (s *PgStore) RetryAlertWebhookStandDown(ctx context.Context, id string, next time.Time) error {
	key, err := alertPgUUID(id)
	if err != nil {
		return err
	}
	return sqlc.New().RetryAlertWebhookStandDown(ctx, s.pool, sqlc.RetryAlertWebhookStandDownParams{
		ID: key, NextAttemptAt: pgtype.Timestamptz{Time: next.UTC(), Valid: true},
	})
}

func queueAlertWebhookNotice(ctx context.Context, db sqlc.DBTX, rule AlertRule, at time.Time, observed *float64, reason string) (*AlertWebhookStandDown, error) {
	if !rule.NotifyResolved || rule.WebhookURL == "" {
		return nil, nil
	}
	value := pgtype.Float8{}
	if observed != nil {
		value = pgtype.Float8{Float64: *observed, Valid: true}
	}
	id, err := sqlc.New().QueueAlertWebhookStandDown(ctx, db, sqlc.QueueAlertWebhookStandDownParams{
		RuleID: mustPgUUID(rule.ID), At: pgtype.Timestamptz{Time: at, Valid: true}, Observed: value, Reason: reason,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &AlertWebhookStandDown{ID: uuid.UUID(id.Bytes).String(), Rule: rule, QueuedAt: at, Observed: observed, Reason: reason}, nil
}

func (s *PgStore) LeaseAlertWebhookStandDown(ctx context.Context, id string, now, until time.Time) ([]byte, bool, error) {
	key, err := alertPgUUID(id)
	if err != nil {
		return nil, false, err
	}
	secret, err := sqlc.New().LeaseAlertWebhookStandDown(ctx, s.pool, sqlc.LeaseAlertWebhookStandDownParams{
		ID: key, Now: pgtype.Timestamptz{Time: now, Valid: true}, LeaseUntil: pgtype.Timestamptz{Time: until, Valid: true},
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	return secret, err == nil, err
}

func (s *PgStore) FinishAlertWebhookStandDown(ctx context.Context, id string, lease, next time.Time, sent bool) error {
	key, err := alertPgUUID(id)
	if err != nil {
		return err
	}
	q := sqlc.New()
	params := sqlc.FinishAlertWebhookStandDownParams{
		ID: key, LeaseUntil: pgtype.Timestamptz{Time: lease, Valid: true},
		NextAttemptAt: pgtype.Timestamptz{Time: next, Valid: !next.IsZero()},
		Sent:          sent,
	}
	if !sent {
		return q.FinishAlertWebhookStandDown(ctx, s.pool, params)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := q.LockAlertWebhookStandDownRule(ctx, tx, key); err != nil {
			return err
		}
		return q.FinishAlertWebhookStandDown(ctx, tx, params)
	})
}

type memWebhookStandDown struct {
	AlertWebhookStandDown
	next, leasedUntil, episodeOpenedAt time.Time
	recipientAccepted                  bool
	pendingFireDeliveryIDs             []string
}

func (m *MemStore) queueAlertWebhookNoticeLocked(rule AlertRule, at time.Time, observed *float64, reason string) *AlertWebhookStandDown {
	if !rule.NotifyResolved || rule.WebhookURL == "" {
		return nil
	}
	var openedAt time.Time
	for _, episode := range m.alertEpisodes {
		if episode.RuleID == rule.ID && (episode.ResolvedAt == nil || observed != nil && !episode.ResolvedAt.Before(at)) &&
			episode.OpenedAt.After(openedAt) {
			openedAt = episode.OpenedAt
		}
	}
	if openedAt.IsZero() {
		return nil
	}
	if m.alertWebhookStandDowns == nil {
		m.alertWebhookStandDowns = make(map[string]memWebhookStandDown)
	}
	id := uuid.NewString()
	snapshot := AlertRule{
		ID: rule.ID, AccountID: rule.AccountID, AppID: rule.AppID, Name: rule.Name,
		Metric: rule.Metric, Comparison: rule.Comparison, Threshold: rule.Threshold,
		WindowSpec: rule.WindowSpec, EnvironmentScope: rule.EnvironmentScope, EnvironmentID: rule.EnvironmentID,
		WebhookURL: rule.WebhookURL, WebhookSecretSealed: bytes.Clone(rule.WebhookSecretSealed),
	}
	notice := AlertWebhookStandDown{ID: id, Rule: snapshot, QueuedAt: at, Observed: observed, Reason: reason}
	m.alertWebhookStandDowns[id] = memWebhookStandDown{AlertWebhookStandDown: notice, next: at, episodeOpenedAt: openedAt}
	return &notice
}

func (m *MemStore) DueAlertWebhookStandDowns(_ context.Context, now time.Time, maxRows int) ([]AlertWebhookStandDown, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []memWebhookStandDown
	for _, notice := range m.alertWebhookStandDowns {
		if !notice.next.After(now) && !notice.leasedUntil.After(now) && !m.earlierWebhookStandDownLocked(notice) &&
			!m.alertFireLeasedLocked(notice.Rule.ID, "", notice.Rule.WebhookURL, now) {
			due = append(due, notice)
		}
	}
	sort.Slice(due, func(i, j int) bool {
		if due[i].next.Equal(due[j].next) {
			return due[i].ID < due[j].ID
		}
		return due[i].next.Before(due[j].next)
	})
	out := make([]AlertWebhookStandDown, 0, min(len(due), maxRows))
	for _, notice := range due[:min(len(due), maxRows)] {
		notice.Rule.WebhookSecretSealed = bytes.Clone(notice.Rule.WebhookSecretSealed)
		out = append(out, notice.AlertWebhookStandDown)
	}
	return out, nil
}

func (m *MemStore) DeleteAlertWebhookStandDown(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.alertWebhookStandDowns, id)
	return nil
}

func (m *MemStore) RetryAlertWebhookStandDown(_ context.Context, id string, next time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	notice, ok := m.alertWebhookStandDowns[id]
	if ok {
		notice.Attempts++
		notice.next = next
		m.alertWebhookStandDowns[id] = notice
	}
	return nil
}

func (m *MemStore) alertEpisodeForFireLocked(ruleID string, firedAt time.Time) AlertEpisode {
	var latest AlertEpisode
	for _, episode := range m.alertEpisodes {
		if episode.RuleID == ruleID && !episode.OpenedAt.After(firedAt) &&
			(episode.ResolvedAt == nil || !episode.ResolvedAt.Before(firedAt)) && episode.OpenedAt.After(latest.OpenedAt) {
			latest = episode
		}
	}
	return latest
}

func (m *MemStore) recordAlertWebhookReceiptLocked(ruleID string, firedAt time.Time, url string) {
	latest := m.alertEpisodeForFireLocked(ruleID, firedAt)
	if latest.ID == "" || !firedAt.After(latest.webhookFireReceipts[url]) {
		return
	}
	if latest.webhookFireReceipts == nil {
		latest.webhookFireReceipts = make(map[string]time.Time)
	}
	latest.webhookFireReceipts[url] = firedAt
	m.putAlertEpisodeLocked(latest.ID, latest)
}

func (m *MemStore) earlierWebhookStandDownLocked(notice memWebhookStandDown) bool {
	for _, earlier := range m.alertWebhookStandDowns {
		if earlier.Rule.ID == notice.Rule.ID && earlier.Rule.WebhookURL == notice.Rule.WebhookURL &&
			(earlier.QueuedAt.Before(notice.QueuedAt) || earlier.QueuedAt.Equal(notice.QueuedAt) && earlier.ID < notice.ID) {
			return true
		}
	}
	return false
}

func (m *MemStore) LeaseAlertWebhookStandDown(_ context.Context, id string, now, until time.Time) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	notice, exists := m.alertWebhookStandDowns[id]
	if !exists || notice.next.After(now) || notice.leasedUntil.After(now) || m.earlierWebhookStandDownLocked(notice) ||
		m.alertFireLeasedLocked(notice.Rule.ID, "", notice.Rule.WebhookURL, now) {
		return nil, false, nil
	}
	notice.leasedUntil = until
	m.alertWebhookStandDowns[id] = notice
	if m.alertWebhookRecipientAcceptedLocked(notice) {
		return bytes.Clone(notice.Rule.WebhookSecretSealed), true, nil
	}
	return nil, true, nil
}

func (m *MemStore) alertWebhookRecipientAcceptedLocked(notice memWebhookStandDown) bool {
	if notice.recipientAccepted {
		return true
	}
	if notice.episodeOpenedAt.IsZero() {
		return false
	}
	for _, episode := range m.alertEpisodes {
		if firedAt, ok := episode.webhookFireReceipts[notice.Rule.WebhookURL]; ok &&
			episode.RuleID == notice.Rule.ID && episode.OpenedAt.Equal(notice.episodeOpenedAt) && !firedAt.After(notice.QueuedAt) {
			return true
		}
	}
	for _, delivery := range m.alertDeliveries {
		if delivery.RuleID == notice.Rule.ID && delivery.Status == AlertDeliveryDelivered && !delivery.IsTest && !delivery.webhookRecovered &&
			!delivery.FiredAt.Before(notice.episodeOpenedAt) && !delivery.FiredAt.After(notice.QueuedAt) &&
			delivery.webhookURL != nil && *delivery.webhookURL == notice.Rule.WebhookURL {
			return true
		}
	}
	return false
}

func (m *MemStore) FinishAlertWebhookStandDown(_ context.Context, id string, lease, next time.Time, sent bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	notice, exists := m.alertWebhookStandDowns[id]
	if !exists || !notice.leasedUntil.Equal(lease) {
		return nil
	}
	if next.IsZero() {
		delete(m.alertWebhookStandDowns, id)
		if sent {
			m.consumeWebhookFireReceiptsLocked(notice)
		}
		return nil
	}
	notice.Attempts++
	notice.next, notice.leasedUntil = next, time.Time{}
	m.alertWebhookStandDowns[id] = notice
	return nil
}

func (m *MemStore) consumeWebhookFireReceiptsLocked(notice memWebhookStandDown) {
	ruleID, url := notice.Rule.ID, notice.Rule.WebhookURL
	for _, episode := range m.alertEpisodes {
		if firedAt, ok := episode.webhookFireReceipts[url]; ok && episode.RuleID == ruleID &&
			episode.OpenedAt.Equal(notice.episodeOpenedAt) && !firedAt.After(notice.QueuedAt) {
			delete(episode.webhookFireReceipts, url)
		}
	}
	for key, delivery := range m.alertDeliveries {
		if delivery.RuleID == ruleID && !delivery.IsTest && delivery.webhookURL != nil && *delivery.webhookURL == url &&
			!delivery.FiredAt.Before(notice.episodeOpenedAt) && !delivery.FiredAt.After(notice.QueuedAt) {
			delivery.webhookRecovered = true
			m.alertDeliveries[key] = delivery
		}
	}
	for key, later := range m.alertWebhookStandDowns {
		if later.Rule.ID == ruleID && later.Rule.WebhookURL == url && later.episodeOpenedAt.Equal(notice.episodeOpenedAt) && later.recipientAccepted {
			later.recipientAccepted = false
			m.alertWebhookStandDowns[key] = later
		}
	}
}

var (
	_ AlertWebhookStandDownStore = (*PgStore)(nil)
	_ AlertWebhookStandDownStore = (*MemStore)(nil)
)
