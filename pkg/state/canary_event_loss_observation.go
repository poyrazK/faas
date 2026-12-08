package state

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type CanaryEventLossStore interface {
	SampleCanaryEventLoss(context.Context, string) error
	CanaryEventLossReport(context.Context, string) (*api.EventLossPromotionReport, error)
}

const (
	canaryEventLossMatchersChanged = "subscriptions_changed"
	canaryEventLossHistoryExpired  = "history_expired"
)

type canaryEventLossObservation struct {
	active      []eventcontract.Subscription
	report      api.EventLossPromotionReport
	staleReason string
}

func newCanaryEventLossObservation(id string, policy api.EventLossCanaryPolicy, proposal []byte, active []eventcontract.Subscription, now time.Time) (canaryEventLossObservation, error) {
	if err := policy.Validate(); err != nil {
		return canaryEventLossObservation{}, err
	}
	activeHash, proposedHash, err := eventLossDigests(active, proposal)
	if err != nil {
		return canaryEventLossObservation{}, err
	}
	o := canaryEventLossObservation{
		active: active,
		report: api.EventLossPromotionReport{
			DeploymentID: id, ActiveSHA256: activeHash, ProposedSHA256: proposedHash, MinEvents: policy.MinEvents,
			Gate: api.EventLossGate{MaxEventLoss: policy.MaxEventLoss},
			History: api.EventRoutingImpactResponse{
				From: now, Until: now, CutoffAt: now,
				GainReasons: map[string]int{}, LossReasons: map[string]int{}, Examples: []api.EventRoutingImpactExample{},
			},
		},
	}
	o.report.Gate = eventLossObservationGate(o.report, "")
	return o, nil
}

func eventLossObservationGate(report api.EventLossPromotionReport, stale string) api.EventLossGate {
	gate := api.EvaluateEventLossGate(report.History, report.Gate.MaxEventLoss)
	switch {
	case stale != "":
		gate.Status, gate.Code = "inconclusive", api.CodeEventLossObservationStale
		gate.Reason = "Active subscription matchers changed during the canary. Start a new canary to collect fresh evidence."
		if stale == canaryEventLossHistoryExpired {
			gate.Reason = "An unchecked event receipt expired during the canary. Start a new canary to collect complete evidence."
		}
	case gate.Status == "failed":
	case report.History.Truncated:
		gate.Status, gate.Code = "inconclusive", api.CodeEventLossScanTruncated
		gate.Reason = "Accepted events are still waiting to be checked. Gregale will continue with the next batch."
	case report.History.ExaminedCount < report.MinEvents:
		gate.Status, gate.Code = "inconclusive", api.CodeEventLossMinimumSamples
		gate.Reason = fmt.Sprintf("The canary has examined %d of the %d required events.", report.History.ExaminedCount, report.MinEvents)
	}
	return gate
}

func updateEventLossCanaryHold(report *api.EventLossPromotionReport, delay time.Duration, predecessor *string, now time.Time) bool {
	if report.Gate.Status == "passed" && report.Hold != nil {
		report.Hold = nil
		return true
	}
	if report.Gate.Status == "passed" || report.Hold != nil || predecessor == nil || delay <= 0 {
		return false
	}
	report.Hold = &api.EventLossCanaryHold{
		StartedAt: now, DeadlineAt: now.Add(delay), PredecessorDeploymentID: *predecessor,
	}
	return true
}

func (m *MemStore) invalidateCanaryEventLossLocked(appID string) {
	for _, o := range m.canaryEventLoss {
		if o.appID == canonicalMemUUID(appID) && o.staleReason == "" {
			o.staleReason = canaryEventLossMatchersChanged
		}
	}
}

func (m *MemStore) putEventSubscriptionLocked(key string, sub EventSubscription) {
	prior := m.eventSubscriptions[key]
	m.eventSubscriptions[key] = sub
	if sub.DeploymentScope == "" && (sub.Enabled != prior.Enabled || (sub.Enabled &&
		(!bytes.Equal(sub.Filter, prior.Filter) || !slices.Equal(sub.SchemaVersions, prior.SchemaVersions)))) {
		m.invalidateCanaryEventLossLocked(sub.AppID)
	}
}

func accumulateCanaryEventLoss(ctx context.Context, o *canaryEventLossObservation, accountID string, cfg DeploymentEventSubscriptionConfig, rows []retainedEventCandidate, more bool) error {
	history := &o.report.History
	history.Until = time.Now().UTC()
	history.CutoffAt = history.Until
	history.Truncated = more
	if o.staleReason == "" && len(rows) > 0 {
		proposed, err := eventRoutingImpactProposed(accountID, cfg.Subscriptions)
		if err != nil {
			return err
		}
		groups := groupEventRoutingImpact(o.active, proposed)
		for _, row := range rows {
			if len(row.payload) == 0 {
				o.staleReason = canaryEventLossHistoryExpired
				break
			}
			event, err := decodeRetainedEvent(row, accountID)
			if err != nil {
				return err
			}
			if err := addEventRoutingImpact(ctx, history, event, row.acceptedAt, groups); err != nil {
				return err
			}
		}
		for i := range history.Examples {
			ex := &history.Examples[i]
			ex.ReceiptURL = api.EventReceiptURL(ex.EventSource, ex.EventID)
		}
	}
	o.report.Gate = eventLossObservationGate(o.report, o.staleReason)
	return ctx.Err()
}

func canaryEventLossBatchLimit(cfg DeploymentEventSubscriptionConfig) int {
	if cfg.EventLossPolicy.Limit != 0 {
		return cfg.EventLossPolicy.Limit
	}
	return api.EventReplayPreviewPageDefault
}

func (o *canaryEventLossObservation) checkInputs(active []eventcontract.Subscription, raw []byte) error {
	activeHash, proposedHash, err := eventLossDigests(active, raw)
	if err != nil {
		return err
	}
	if o.staleReason == "" && (o.report.ActiveSHA256 != activeHash || o.report.ProposedSHA256 != proposedHash) {
		o.staleReason = canaryEventLossMatchersChanged
	}
	return nil
}

func pgStartCanaryEventLoss(ctx context.Context, tx pgx.Tx, accountID string, d Deployment) error {
	q := sqlc.New()
	depID := mustPgUUID(d.ID)
	raw, err := q.LockCumulativeEventLossRelease(ctx, tx, depID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var cfg DeploymentEventSubscriptionConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return err
	}
	appID, ownerID := mustPgUUID(d.AppID), mustPgUUID(accountID)
	rows, err := q.LockEventLossPromotionSubscriptions(ctx, tx, appID)
	if err != nil {
		return err
	}
	if err := q.LockCanaryEventLossAcceptances(ctx, tx, ownerID); err != nil {
		return err
	}
	active := pgEventRoutingMatchers(rows)
	o, err := newCanaryEventLossObservation(d.ID, *cfg.EventLossPolicy, raw, active, time.Now().UTC())
	if err != nil {
		return err
	}
	matchers, err := json.Marshal(active)
	if err != nil {
		return err
	}
	progress, err := json.Marshal(o.report)
	if err != nil {
		return err
	}
	return q.StartCanaryEventLossObservation(ctx, tx, sqlc.StartCanaryEventLossObservationParams{
		DeploymentID: depID, AccountID: ownerID, AppID: appID, ActiveMatchers: matchers, Progress: progress,
	})
}

func pgSampleCanaryEventLoss(ctx context.Context, tx pgx.Tx, id string, active []eventcontract.Subscription, final bool, predecessor *string) (*api.EventLossPromotionReport, error) {
	q := sqlc.New()
	depID := mustPgUUID(id)
	row, err := q.LockCanaryEventLossObservation(ctx, tx, depID)
	if errors.Is(err, pgx.ErrNoRows) {
		if final {
			return nil, cumulativeEventLossNeedsCanary()
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	o := canaryEventLossObservation{staleReason: row.StaleReason}
	var cfg DeploymentEventSubscriptionConfig
	if err := json.Unmarshal(row.ReleaseConfig, &cfg); err != nil {
		return nil, err
	}
	if cfg.EventLossPolicy == nil || cfg.EventLossPolicy.Mode != api.EventLossModeCumulative {
		return nil, cumulativeEventLossNeedsCanary()
	}
	if err := cfg.EventLossPolicy.Validate(); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(row.Progress, &o.report); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(row.ActiveMatchers, &o.active); err != nil {
		return nil, err
	}
	if final {
		if err := o.checkInputs(active, row.ReleaseConfig); err != nil {
			return nil, err
		}
	}
	limit := canaryEventLossBatchLimit(cfg)
	receipts, err := q.CanaryEventLossPendingReceipts(ctx, tx, sqlc.CanaryEventLossPendingReceiptsParams{
		DeploymentID: depID, PageLimit: int32(limit + 1),
	})
	if err != nil {
		return nil, err
	}
	batch := make([]retainedEventCandidate, 0, min(len(receipts), limit))
	ids := make([]int64, 0, cap(batch))
	for _, receipt := range receipts[:min(len(receipts), limit)] {
		batch = append(batch, retainedEventCandidate{id: receipt.OutboxID, acceptedAt: timeFromPgtype(receipt.CreatedAt), payload: receipt.Payload})
		ids = append(ids, receipt.OutboxID)
	}
	if err := accumulateCanaryEventLoss(ctx, &o, uuidFromPgtype(row.AccountID).String(), cfg, batch, len(receipts) > limit); err != nil {
		return nil, err
	}
	if o.staleReason == "" && len(ids) > 0 {
		if err := q.DeleteCanaryEventLossSampledReceipts(ctx, tx, sqlc.DeleteCanaryEventLossSampledReceiptsParams{DeploymentID: depID, OutboxIds: ids}); err != nil {
			return nil, err
		}
	}
	holdChanged := false
	if final {
		delay, err := cfg.EventLossPolicy.RollbackDelay()
		if err != nil {
			return nil, err
		}
		var now time.Time
		if delay > 0 && predecessor != nil && o.report.Hold == nil && o.report.Gate.Status != "passed" {
			clock, err := q.RouteHealthClock(ctx, tx)
			if err != nil {
				return nil, err
			}
			now = clock.Time.UTC()
		}
		holdChanged = updateEventLossCanaryHold(&o.report, delay, predecessor, now)
	}
	if len(ids) > 0 || o.staleReason != row.StaleReason || holdChanged {
		progress, err := json.Marshal(o.report)
		if err != nil {
			return nil, err
		}
		if err := q.SaveCanaryEventLossObservation(ctx, tx, sqlc.SaveCanaryEventLossObservationParams{DeploymentID: depID, Progress: progress, StaleReason: o.staleReason}); err != nil {
			return nil, err
		}
	}
	return &o.report, nil
}

func (s *PgStore) SampleCanaryEventLoss(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := pgSampleCanaryEventLoss(ctx, tx, id, nil, false, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s *PgStore) CanaryEventLossReport(ctx context.Context, id string) (*api.EventLossPromotionReport, error) {
	return pgCanaryEventLossReport(ctx, s.pool, id)
}

func pgCanaryEventLossReport(ctx context.Context, db sqlc.DBTX, id string) (*api.EventLossPromotionReport, error) {
	row, err := sqlc.New().ReadCanaryEventLossObservation(ctx, db, mustPgUUID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var report api.EventLossPromotionReport
	if err := json.Unmarshal(row.Progress, &report); err != nil {
		return nil, err
	}
	report.History.Truncated = row.Pending
	report.Gate = eventLossObservationGate(report, row.StaleReason)
	return &report, nil
}

type memCanaryEventLossObservation struct {
	canaryEventLossObservation
	accountID string
	appID     string
	pending   map[int64]string
}

func (m *MemStore) startCanaryEventLossLocked(d Deployment, now time.Time) error {
	cfg := m.eventSubscriptionIntents[d.ID].Config
	if cfg == nil || cfg.EventLossPolicy == nil || cfg.EventLossPolicy.Mode != api.EventLossModeCumulative || m.canaryEventLoss[d.ID] != nil {
		return nil
	}
	app, ok := m.eventSubscriptionAppLocked(d.AppID)
	if !ok {
		return ErrNotFound
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	accountID, appID := canonicalMemUUID(app.AccountID), canonicalMemUUID(d.AppID)
	o, err := newCanaryEventLossObservation(d.ID, *cfg.EventLossPolicy, raw, m.eventRoutingImpactMatchersLocked(accountID, appID), now)
	if err != nil {
		return err
	}
	if m.canaryEventLoss == nil {
		m.canaryEventLoss = make(map[string]*memCanaryEventLossObservation)
	}
	m.canaryEventLoss[d.ID] = &memCanaryEventLossObservation{o, accountID, appID, map[int64]string{}}
	return nil
}

func (m *MemStore) captureCanaryEventLossLocked(accountID, key string, id int64, payload []byte) {
	if len(m.canaryEventLoss) == 0 || !memEventInEnvironment(payload, "") {
		return
	}
	for _, o := range m.canaryEventLoss {
		if o.accountID == accountID && o.staleReason == "" && m.eventAppInProducerReachLocked(accountID, payload, o.appID) {
			o.pending[id] = key
		}
	}
}

func (m *MemStore) sampleCanaryEventLossLocked(ctx context.Context, id string, active []eventcontract.Subscription, raw []byte, final bool, predecessor *string) (*api.EventLossPromotionReport, error) {
	stored := m.canaryEventLoss[id]
	if stored == nil {
		if final {
			return nil, cumulativeEventLossNeedsCanary()
		}
		return nil, nil
	}
	// Evaluate a detached copy so a timeout leaves the previous counts intact.
	encoded, err := json.Marshal(stored.report)
	if err != nil {
		return nil, err
	}
	o := canaryEventLossObservation{active: stored.active, staleReason: stored.staleReason}
	if err := json.Unmarshal(encoded, &o.report); err != nil {
		return nil, err
	}
	if final {
		if err := o.checkInputs(active, raw); err != nil {
			return nil, err
		}
	}
	cfg := m.eventSubscriptionIntents[id].Config
	if cfg == nil || cfg.EventLossPolicy == nil || cfg.EventLossPolicy.Mode != api.EventLossModeCumulative {
		return nil, cumulativeEventLossNeedsCanary()
	}
	limit := canaryEventLossBatchLimit(*cfg)
	ids := make([]int64, 0, len(stored.pending))
	for outboxID := range stored.pending {
		ids = append(ids, outboxID)
	}
	slices.Sort(ids)
	batch := make([]retainedEventCandidate, 0, min(limit, len(ids)))
	for _, outboxID := range ids[:min(limit, len(ids))] {
		work := m.eventFanout[stored.pending[outboxID]]
		row := retainedEventCandidate{id: outboxID}
		if work != nil && work.ID == outboxID {
			row.acceptedAt, row.payload = work.CreatedAt, work.Payload
		}
		batch = append(batch, row)
	}
	if err := accumulateCanaryEventLoss(ctx, &o, stored.accountID, *cfg, batch, len(ids) > limit); err != nil {
		return nil, err
	}
	if final {
		delay, err := cfg.EventLossPolicy.RollbackDelay()
		if err != nil {
			return nil, err
		}
		updateEventLossCanaryHold(&o.report, delay, predecessor, time.Now().UTC())
	}
	if o.staleReason == "" {
		for _, row := range batch {
			delete(stored.pending, row.id)
		}
	}
	stored.canaryEventLossObservation = o
	return &o.report, nil
}

func (m *MemStore) SampleCanaryEventLoss(ctx context.Context, id string) error {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	_, err := m.sampleCanaryEventLossLocked(ctx, id, nil, nil, false, nil)
	return err
}

func (m *MemStore) CanaryEventLossReport(_ context.Context, id string) (*api.EventLossPromotionReport, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	o := m.canaryEventLoss[id]
	if o == nil {
		return nil, nil
	}
	// Subsequent samples replace the history, leaving this snapshot immutable.
	report := o.report
	report.History.Truncated = len(o.pending) > 0
	report.Gate = eventLossObservationGate(report, o.staleReason)
	return &report, nil
}

func cumulativeEventLossNeedsCanary() error {
	return fmt.Errorf("%w: cumulative event loss requires an in-flight canary with a serving predecessor", ErrEventLossPromotionUnavailable)
}
