package state

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AlertFireRecipients is the binding snapshot and handoff decisions committed
// with a live fire claim.
type AlertFireRecipients struct {
	Channels []NotificationChannel
	Durable  bool
	Ready    []AlertDeferredFire
	Held     AlertDeferredRecipients
}

func claimAlertFireRecipients(ctx context.Context, tx sqlc.DBTX, ruleID, deliveryID string) (AlertFireRecipients, error) {
	var recipients AlertFireRecipients
	q := sqlc.New()
	rows, err := q.ListAlertRuleChannelsForFire(ctx, tx, mustPgUUID(ruleID))
	if err != nil {
		return recipients, fmt.Errorf("state: read claimed alert channels: %w", err)
	}
	ids := make([]pgtype.UUID, 0, len(rows))
	regions := make([]string, 0, len(rows))
	for _, row := range rows {
		recipients.Channels = append(recipients.Channels, channelFromRow(row))
		ids = append(ids, row.ID)
		regions = append(regions, row.PagerdutyRegion.String)
	}
	evaluation, durable := fireEvaluationFromContext(ctx)
	queued, err := q.QueueDeferredAlertFires(ctx, tx, sqlc.QueueDeferredAlertFiresParams{
		DeliveryID: mustPgUUID(deliveryID), ChannelIds: ids, PagerdutyRegions: regions,
		Durable: durable, IncludeChannels: !durable || evaluation.includeChannels,
		LeaseUntil: pgtype.Timestamptz{Time: evaluation.leaseUntil.UTC(), Valid: !evaluation.leaseUntil.IsZero()},
	})
	if err != nil {
		return AlertFireRecipients{}, fmt.Errorf("state: queue claimed deferred alert fires: %w", err)
	}
	recipients.Durable = durable && len(queued) > 0
	for _, row := range queued {
		if !row.Ordinary {
			recipients.Held.add(row.ChannelID, row.WebhookUrl)
		} else if !evaluation.leaseUntil.IsZero() {
			recipients.Ready = append(recipients.Ready, AlertDeferredFire{
				ID: row.ID, RuleID: ruleID, DeliveryID: deliveryID,
				ChannelID: row.ChannelID, WebhookURL: row.WebhookUrl, ChannelOnly: row.ChannelOnly,
				Ordinary: true, LeaseUntil: evaluation.leaseUntil,
			})
		}
	}
	return recipients, nil
}

type AlertDeferredRecipients struct {
	ChannelIDs map[string]bool
	WebhookURL string
}

func (r *AlertDeferredRecipients) add(channelID, webhookURL string) {
	if channelID == "" {
		r.WebhookURL = webhookURL
		return
	}
	if r.ChannelIDs == nil {
		r.ChannelIDs = make(map[string]bool)
	}
	r.ChannelIDs[channelID] = true
}

// AlertDeferredFire is a pending recipient of a claimed delivery.
type AlertDeferredFire struct {
	ID, DeliveryID, RuleID, AccountID, ChannelID, WebhookURL string
	ChannelOnly, Blocked, Ordinary, Superseded               bool
	Status                                                   AlertDeliveryStatus
	FiredAt                                                  time.Time
	Observed                                                 float64
	Payload                                                  []byte
	LeaseUntil                                               time.Time
}

type AlertDeferredFireStore interface {
	AlertDeferredFireRecipients(ctx context.Context, ruleID string, firedAt time.Time) (AlertDeferredRecipients, error)
	DueDeferredAlertFires(ctx context.Context, now time.Time, maxRows int, ordinaryOnly bool) ([]AlertDeferredFire, error)
	StartDeferredAlertFire(ctx context.Context, id string, now, leaseUntil time.Time) (bool, error)
	BeginDeferredPagerDutyFire(ctx context.Context, id string, leaseUntil time.Time, destination NotificationChannel) (bool, error)
	FinishDeferredAlertFire(ctx context.Context, id string, now, leaseUntil time.Time, failure string, deliveredTo *NotificationChannel) (AlertDeliveryStatus, error)
	RetryDeferredAlertFire(ctx context.Context, id string, now, leaseUntil, next time.Time) error
}

func (s *PgStore) AlertDeferredFireRecipients(ctx context.Context, ruleID string, firedAt time.Time) (AlertDeferredRecipients, error) {
	var recipients AlertDeferredRecipients
	rule, err := alertPgUUID(ruleID)
	if err != nil {
		return recipients, err
	}
	rows, err := sqlc.New().AlertDeferredFireRecipients(ctx, s.pool, sqlc.AlertDeferredFireRecipientsParams{
		RuleID: rule, FiredAt: pgtype.Timestamptz{Time: firedAt.UTC().Truncate(time.Microsecond), Valid: true},
	})
	if err != nil {
		return recipients, err
	}
	for _, row := range rows {
		recipients.add(row.ChannelID, row.WebhookUrl)
	}
	return recipients, nil
}

func (s *PgStore) DueDeferredAlertFires(ctx context.Context, now time.Time, maxRows int, ordinaryOnly bool) ([]AlertDeferredFire, error) {
	rows, err := sqlc.New().DueDeferredAlertFires(ctx, s.pool, sqlc.DueDeferredAlertFiresParams{
		Now: pgtype.Timestamptz{Time: now.UTC(), Valid: true}, MaxRows: int32(maxRows), OrdinaryOnly: ordinaryOnly,
	})
	if err != nil {
		return nil, err
	}
	fires := make([]AlertDeferredFire, 0, len(rows))
	for _, row := range rows {
		fires = append(fires, AlertDeferredFire{
			ID: row.ID, DeliveryID: row.DeliveryID, RuleID: row.RuleID, AccountID: row.AccountID,
			ChannelID: row.ChannelID, WebhookURL: row.WebhookUrl, ChannelOnly: row.ChannelOnly,
			Blocked: row.Blocked, Ordinary: row.Ordinary, Superseded: row.Superseded, Status: AlertDeliveryStatus(row.Status), FiredAt: row.FiredAt.Time.UTC(),
			Observed: row.ObservedValue, Payload: row.Payload,
		})
	}
	return fires, nil
}

func (s *PgStore) StartDeferredAlertFire(ctx context.Context, id string, now, leaseUntil time.Time) (bool, error) {
	key, err := alertPgUUID(id)
	if err != nil {
		return false, err
	}
	count, err := sqlc.New().StartDeferredAlertFire(ctx, s.pool, sqlc.StartDeferredAlertFireParams{
		ID: key, Now: pgtype.Timestamptz{Time: now.UTC(), Valid: true}, LeaseUntil: pgtype.Timestamptz{Time: leaseUntil.UTC(), Valid: true},
	})
	return count == 1, err
}

func (s *PgStore) BeginDeferredPagerDutyFire(ctx context.Context, id string, leaseUntil time.Time, destination NotificationChannel) (bool, error) {
	key, err := alertPgUUID(id)
	if err != nil {
		return false, err
	}
	return sqlc.New().BeginDeferredPagerDutyFire(ctx, s.pool, sqlc.BeginDeferredPagerDutyFireParams{
		ID: key, ChannelID: mustPgUUID(destination.ID),
		LeaseUntil:      pgtype.Timestamptz{Time: leaseUntil.UTC(), Valid: true},
		RouteGeneration: destination.pagerDutyRouteGeneration,
	})
}

func (s *PgStore) FinishDeferredAlertFire(ctx context.Context, id string, now, leaseUntil time.Time, failure string, deliveredTo *NotificationChannel) (AlertDeliveryStatus, error) {
	key, err := alertPgUUID(id)
	if err != nil {
		return "", err
	}
	var status AlertDeliveryStatus
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var pagerDutyRouteCurrent bool
		var deliveredChannelID pgtype.UUID
		if deliveredTo != nil {
			deliveredChannelID = mustPgUUID(deliveredTo.ID)
		}
		if deliveredTo != nil && deliveredTo.Kind == "pagerduty" {
			// Keep the accepted route stable until its receipt is recorded.
			var generation int64
			err := tx.QueryRow(ctx, `
				SELECT c.pagerduty_route_generation FROM alert_deferred_fires f
				JOIN notification_channels c ON c.id = f.channel_id
				WHERE f.id = $1 AND c.id = $2 AND c.kind = 'pagerduty' FOR SHARE OF c`, key, deliveredTo.ID).Scan(&generation)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			pagerDutyRouteCurrent = err == nil && generation == deliveredTo.pagerDutyRouteGeneration
		}
		// Serialize completion for siblings so exactly one last recipient
		// settles the delivery when every recipient fails.
		var delivery pgtype.UUID
		err := tx.QueryRow(ctx, `
            SELECT d.id FROM alert_deliveries d JOIN alert_deferred_fires f ON f.delivery_id = d.id
             WHERE f.id = $1 FOR UPDATE OF d`, key).Scan(&delivery)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		result, err := sqlc.New().FinishDeferredAlertFire(ctx, tx, sqlc.FinishDeferredAlertFireParams{
			ID: key, Now: pgtype.Timestamptz{Time: now.UTC(), Valid: true},
			LeaseUntil:            pgtype.Timestamptz{Time: leaseUntil.UTC(), Valid: !leaseUntil.IsZero()},
			Failure:               failure,
			PagerdutyRouteCurrent: pagerDutyRouteCurrent,
			DeliveredChannelID:    deliveredChannelID,
		})
		status = AlertDeliveryStatus(result)
		return err
	})
	if err != nil {
		return "", err
	}
	return status, nil
}

func (s *PgStore) RetryDeferredAlertFire(ctx context.Context, id string, now, leaseUntil, next time.Time) error {
	key, err := alertPgUUID(id)
	if err != nil {
		return err
	}
	return sqlc.New().RetryDeferredAlertFire(ctx, s.pool, sqlc.RetryDeferredAlertFireParams{
		ID: key, Now: pgtype.Timestamptz{Time: now.UTC(), Valid: true},
		LeaseUntil: pgtype.Timestamptz{Time: leaseUntil.UTC(), Valid: !leaseUntil.IsZero()}, NextAttemptAt: pgtype.Timestamptz{Time: next.UTC(), Valid: true},
	})
}

type memDeferredAlertFire struct {
	AlertDeferredFire
	next        time.Time
	deliveryKey string
	started     bool
}

func (m *MemStore) queueDeferredAlertFiresLocked(ctx context.Context, rule AlertRule, delivery AlertDelivery) AlertFireRecipients {
	var recipients AlertFireRecipients
	if m.alertDeferredFires == nil {
		m.alertDeferredFires = make(map[string]memDeferredAlertFire)
	}
	evaluation, durable := fireEvaluationFromContext(ctx)
	add := func(channelID, webhookURL string, held bool) {
		if !durable && !held {
			return
		}
		recipients.Durable = durable
		if held {
			recipients.Held.add(channelID, webhookURL)
		}
		fire := AlertDeferredFire{
			ID: uuid.NewString(), DeliveryID: delivery.ID, RuleID: rule.ID, AccountID: rule.AccountID, FiredAt: delivery.FiredAt,
			ChannelID: channelID, WebhookURL: webhookURL, ChannelOnly: rule.WebhookURL == "", Ordinary: !held,
		}
		if !held && !evaluation.leaseUntil.IsZero() {
			fire.LeaseUntil = evaluation.leaseUntil
			recipients.Ready = append(recipients.Ready, fire)
		}
		m.alertDeferredFires[fire.ID] = memDeferredAlertFire{
			AlertDeferredFire: fire, started: !fire.LeaseUntil.IsZero(),
			next: delivery.FiredAt, deliveryKey: delivery.IdempotencyKey,
		}
	}
	standDowns := m.pagerDutyObservationStandDownChannelsLocked(rule)
	recipients.Channels = m.listAlertRuleChannelsLocked(rule)
	for _, ch := range recipients.Channels {
		alias := ch.Kind == "pagerduty" && slices.ContainsFunc(standDowns, func(older NotificationChannel) bool {
			return older.PagerDutyRegion == ch.PagerDutyRegion
		})
		if !durable || evaluation.includeChannels {
			key := alertChannelRetryKey{rule.ID, ch.ID}
			add(ch.ID, "", alias || m.alertChannelStandDowns[key].observationTransition ||
				m.alertChannelResolveLeasedLocked(rule.ID, ch.ID, delivery.FiredAt))
		}
	}
	if rule.WebhookURL != "" {
		add("", rule.WebhookURL, m.alertWebhookStandDownPendingLocked(rule.ID, rule.WebhookURL))
	}
	return recipients
}

func (m *MemStore) alertFireLeasedLocked(ruleID, channelID, webhookURL string, now time.Time) bool {
	for _, fire := range m.alertDeferredFires {
		if fire.RuleID == ruleID && fire.ChannelID == channelID && fire.WebhookURL == webhookURL && fire.LeaseUntil.After(now) {
			return true
		}
	}
	return false
}

func (m *MemStore) alertWebhookStandDownPendingLocked(ruleID, url string) bool {
	for _, notice := range m.alertWebhookStandDowns {
		if notice.Rule.ID == ruleID && notice.Rule.WebhookURL == url {
			return true
		}
	}
	return false
}

func (m *MemStore) AlertDeferredFireRecipients(_ context.Context, ruleID string, firedAt time.Time) (AlertDeferredRecipients, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var recipients AlertDeferredRecipients
	for _, fire := range m.alertDeferredFires {
		if fire.RuleID == ruleID && fire.FiredAt.Equal(firedAt) && !fire.Superseded && (!fire.Ordinary || !fire.started) {
			if fire.ChannelID != "" || !fire.started && m.alertDeliveries[fire.deliveryKey].Status == AlertDeliveryPending {
				recipients.add(fire.ChannelID, fire.WebhookURL)
			}
		}
	}
	return recipients, nil
}

func (m *MemStore) DueDeferredAlertFires(_ context.Context, now time.Time, maxRows int, ordinaryOnly bool) ([]AlertDeferredFire, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var due []memDeferredAlertFire
	for id, fire := range m.alertDeferredFires {
		delivery, ok := m.alertDeliveries[fire.deliveryKey]
		if !ok {
			delete(m.alertDeferredFires, id)
			continue
		}
		if fire.next.After(now) || fire.LeaseUntil.After(now) || ordinaryOnly && !fire.Ordinary {
			continue
		}
		if fire.ChannelID == "" {
			fire.Blocked = m.alertWebhookStandDownPendingLocked(fire.RuleID, fire.WebhookURL)
		} else {
			key := alertChannelRetryKey{fire.RuleID, fire.ChannelID}
			fire.Blocked = m.alertChannelStandDowns[key].observationTransition || m.alertChannelResolveLeasedLocked(fire.RuleID, fire.ChannelID, now)
		}
		fire.Status, fire.Observed, fire.Payload = delivery.Status, delivery.ObservedValue, bytes.Clone(delivery.Payload)
		due = append(due, fire)
	}
	sort.Slice(due, func(i, j int) bool {
		if due[i].next.Equal(due[j].next) {
			return due[i].ID < due[j].ID
		}
		return due[i].next.Before(due[j].next)
	})
	result := make([]AlertDeferredFire, 0, min(maxRows, len(due)))
	for _, fire := range due[:min(maxRows, len(due))] {
		result = append(result, fire.AlertDeferredFire)
	}
	return result, nil
}

func (m *MemStore) StartDeferredAlertFire(_ context.Context, id string, now, leaseUntil time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fire, ok := m.alertDeferredFires[id]
	if !ok || fire.Superseded || fire.next.After(now) || fire.LeaseUntil.After(now) {
		return false, nil
	}
	rule := m.alertRules[fire.RuleID]
	if !leaseUntil.After(now) || m.apps[rule.AppID].Status == AppDeleted ||
		!rule.Enabled || rule.ObserveOnly || rule.State == AlertStateOk || !fire.Ordinary && rule.State != AlertStateFiring ||
		!rule.LastFiredAt.Equal(fire.FiredAt) {
		return false, nil
	}
	if fire.WebhookURL != "" {
		if rule.WebhookURL != fire.WebhookURL || m.alertDeliveries[fire.deliveryKey].Status != AlertDeliveryPending ||
			m.alertWebhookStandDownPendingLocked(rule.ID, fire.WebhookURL) {
			return false, nil
		}
	} else if !slices.Contains(m.alertRuleChannels[rule.ID], fire.ChannelID) ||
		m.alertChannelStandDowns[alertChannelRetryKey{rule.ID, fire.ChannelID}].observationTransition ||
		m.alertChannelResolveLeasedLocked(rule.ID, fire.ChannelID, now) {
		return false, nil
	}
	fire.started = true
	fire.LeaseUntil = leaseUntil
	m.alertDeferredFires[id] = fire
	return true, nil
}

func (m *MemStore) BeginDeferredPagerDutyFire(_ context.Context, id string, leaseUntil time.Time, destination NotificationChannel) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fire, ok := m.alertDeferredFires[id]
	if !ok || !fire.LeaseUntil.Equal(leaseUntil) || fire.ChannelID != destination.ID ||
		!m.pagerDutyFireRouteCurrentLocked(fire.AccountID, destination) {
		return false, nil
	}
	episode := m.alertEpisodeForFireLocked(fire.RuleID, fire.FiredAt)
	if episode.ID == "" {
		return false, nil
	}
	if episode.unsettledPagerDutyFires == nil {
		episode.unsettledPagerDutyFires = make(map[string]time.Time)
	}
	if episode.unsettledPagerDutyFires[fire.ChannelID].IsZero() {
		episode.unsettledPagerDutyFires[fire.ChannelID] = leaseUntil
		m.putAlertEpisodeLocked(episode.ID, episode)
	}
	return true, nil
}

func (m *MemStore) FinishDeferredAlertFire(_ context.Context, id string, now, leaseUntil time.Time, failure string, deliveredTo *NotificationChannel) (AlertDeliveryStatus, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	fire, ok := m.alertDeferredFires[id]
	if !ok || fire.LeaseUntil.After(now) && !fire.LeaseUntil.Equal(leaseUntil) {
		return "", nil
	}
	delete(m.alertDeferredFires, id)
	delivery, ok := m.alertDeliveries[fire.deliveryKey]
	accepted := failure == "" && ok && !leaseUntil.IsZero() && fire.LeaseUntil.Equal(leaseUntil) &&
		deliveredTo != nil && deliveredTo.ID == fire.ChannelID
	if accepted && deliveredTo.Kind == "pagerduty" &&
		m.pagerDutyFireRouteCurrentLocked(fire.AccountID, *deliveredTo) {
		key := alertChannelRetryKey{fire.RuleID, fire.ChannelID}
		if retry, pending := m.alertChannelResolveRetries[key]; pending &&
			retry.ResolvedAt.Before(delivery.FiredAt) && !retry.LeaseUntil.After(now) {
			delete(m.alertChannelResolveRetries, key)
		}
		episode := m.alertEpisodeForFireLocked(fire.RuleID, delivery.FiredAt)
		if episode.ID != "" {
			if !slices.Contains(episode.deliveredPagerDutyChannelIDs, fire.ChannelID) {
				episode.deliveredPagerDutyChannelIDs = append(episode.deliveredPagerDutyChannelIDs, fire.ChannelID)
			}
			delete(episode.unsettledPagerDutyFires, fire.ChannelID)
			m.putAlertEpisodeLocked(episode.ID, episode)
		}
	}
	if accepted && fire.ChannelOnly && delivery.Status == AlertDeliveryPending {
		delivery.Status, delivery.AttemptCount, delivery.LastStatusCode = AlertDeliveryDelivered, 1, 200
		delivery.LastError, delivery.DeliveredAt = "", now.UTC()
		m.alertDeliveries[fire.deliveryKey] = delivery
		return AlertDeliveryDelivered, nil
	}
	if failure == "" || !ok || delivery.Status != AlertDeliveryPending {
		return "", nil
	}
	if fire.WebhookURL == "" {
		if !fire.ChannelOnly {
			return "", nil
		}
		for _, other := range m.alertDeferredFires {
			if other.DeliveryID == fire.DeliveryID {
				return "", nil
			}
		}
	}
	delivery.Status, delivery.LastError = AlertDeliveryFailed, failure
	delivery.AttemptCount, delivery.LastStatusCode = 0, 0
	m.alertDeliveries[fire.deliveryKey] = delivery
	return AlertDeliveryFailed, nil
}

func (m *MemStore) pagerDutyFireRouteCurrentLocked(accountID string, sentTo NotificationChannel) bool {
	for _, channel := range m.notificationChannels[accountID] {
		if channel.ID == sentTo.ID {
			return channel.Kind == "pagerduty" && channel.pagerDutyRouteGeneration == sentTo.pagerDutyRouteGeneration
		}
	}
	return false
}

func (m *MemStore) RetryDeferredAlertFire(_ context.Context, id string, now, leaseUntil, next time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fire, ok := m.alertDeferredFires[id]; ok && (!fire.LeaseUntil.After(now) || fire.LeaseUntil.Equal(leaseUntil)) {
		if !leaseUntil.IsZero() && fire.LeaseUntil.Equal(leaseUntil) {
			episode := m.alertEpisodeForFireLocked(fire.RuleID, fire.FiredAt)
			if episode.unsettledPagerDutyFires[fire.ChannelID].Equal(leaseUntil) {
				delete(episode.unsettledPagerDutyFires, fire.ChannelID)
				m.putAlertEpisodeLocked(episode.ID, episode)
			}
		}
		fire.next = next
		fire.LeaseUntil = time.Time{}
		m.alertDeferredFires[id] = fire
	}
	return nil
}

var (
	_ AlertDeferredFireStore = (*PgStore)(nil)
	_ AlertDeferredFireStore = (*MemStore)(nil)
)
