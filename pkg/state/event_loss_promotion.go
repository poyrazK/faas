package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func eventLossActivationError(report *api.EventLossPromotionReport, err error) error {
	if report != nil && errors.Is(err, ErrEventLossPromotionBlocked) {
		return fmt.Errorf("%w: %s", err, report.Gate.Reason)
	}
	return err
}

func eventLossRolloutHold(d Deployment, params CanaryAdvanceParams, report *api.EventLossPromotionReport, now time.Time) (RolloutHoldParams, error) {
	decision := api.ManualRolloutDecision(api.RolloutRuleHoldEventLoss, report.Gate.Reason, d.CanaryStep, d.TrafficPercent, now)
	decision.EventLossPromotion = report
	encoded, err := json.Marshal(decision)
	actor := params.Audit.Actor
	if actor == "" {
		actor = "gregale"
	}
	return RolloutHoldParams{
		DeploymentID: d.ID, AccountID: params.Audit.AccountID, ExpectedStep: d.CanaryStep,
		Rule: decision.Rule, Decision: encoded, Actor: actor, At: now,
	}, err
}

func stampEventLossAdvance(d Deployment, params *CanaryAdvanceParams, report *api.EventLossPromotionReport, now time.Time) error {
	if report == nil {
		return nil
	}
	decision := api.ManualRolloutDecision(api.RolloutRuleAdvanceEventLoss, "Retained-event check passed", d.CanaryStep, d.TrafficPercent, now)
	if len(params.Decision) != 0 {
		if err := json.Unmarshal(params.Decision, &decision); err != nil {
			return err
		}
	}
	decision.EventLossPromotion = report
	encoded, err := json.Marshal(decision)
	if err != nil {
		return err
	}
	params.Decision = encoded
	params.Audit.Data = withAuditDecision(params.Audit.Data, encoded)
	return nil
}

var (
	ErrEventLossPromotionBlocked     = errors.New("event loss gate blocked promotion")
	ErrEventLossPromotionUnavailable = errors.New("event loss gate requires a production cutover with a stored subscription declaration")
	ErrEventLossPromotionTimeout     = errors.New("retained-event loss check timed out")
)

type eventLossPromotionKey struct{}

type eventLossPromotion struct {
	accountID string
	policy    *api.EventLossPromotionPolicy
	report    *api.EventLossPromotionReport
}

// WithEventLossPromotion associates an explicit policy and receipt with one
// traffic write. The store also enforces any policy saved with that release.
func WithEventLossPromotion(ctx context.Context, accountID, deploymentID string, policy api.EventLossPromotionPolicy) (context.Context, *api.EventLossPromotionReport) {
	return withEventLossPromotionReport(ctx, accountID, deploymentID, &policy)
}

// WithStoredEventLossPromotion captures the receipt, if the release has a
// saved policy. Enforcement does not depend on calling this function.
func WithStoredEventLossPromotion(ctx context.Context, accountID, deploymentID string) (context.Context, *api.EventLossPromotionReport) {
	return withEventLossPromotionReport(ctx, accountID, deploymentID, nil)
}

func withEventLossPromotionReport(ctx context.Context, accountID, deploymentID string, policy *api.EventLossPromotionPolicy) (context.Context, *api.EventLossPromotionReport) {
	report := &api.EventLossPromotionReport{DeploymentID: deploymentID}
	return context.WithValue(ctx, eventLossPromotionKey{}, eventLossPromotion{accountID, policy, report}), report
}

func (p eventLossPromotion) checkTarget(accountID, deploymentID string, percent int) error {
	if p.policy == nil {
		return nil
	}
	if percent != 100 || !sameDeploymentID(p.report.DeploymentID, deploymentID) || !sameDeploymentID(p.accountID, accountID) {
		return ErrEventLossPromotionUnavailable
	}
	if err := p.policy.Validate(); err != nil {
		return errors.Join(ErrEventRoutingImpactQuery, err)
	}
	return nil
}

type eventLossCutoverKind uint8

const (
	weightedEventLossCutover eventLossCutoverKind = iota
	canaryEventLossCutover
	graphEventLossCutover
)

// The traffic transaction has locked the app and live deployments. Its app
// lock excludes subscription inserts through the app foreign key. Lock every
// existing subscription too, including disabled rows that could be enabled.
func checkEventLossPromotionTx(ctx context.Context, tx pgx.Tx, accountID, appID, deploymentID string, percent int, kind eventLossCutoverKind, predecessor *string) (_ *api.EventLossPromotionReport, resultErr error) {
	p, _ := ctx.Value(eventLossPromotionKey{}).(eventLossPromotion)
	if err := p.checkTarget(accountID, deploymentID, percent); err != nil || percent != 100 {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	defer func() { resultErr = eventLossPromotionTimeout(ctx, resultErr) }()
	q := sqlc.New()
	finalCanary := kind == canaryEventLossCutover
	release, err := q.LockEventLossPromotionRelease(ctx, tx, sqlc.LockEventLossPromotionReleaseParams{
		DeploymentID: mustPgUUID(deploymentID), AccountID: mustPgUUID(accountID),
		FinalCanary: finalCanary, ProjectGraph: kind == graphEventLossCutover, ExplicitPolicy: p.policy != nil,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if p.policy != nil {
			return nil, ErrEventLossPromotionUnavailable
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !release.Eligible {
		return nil, ErrEventLossPromotionUnavailable
	}
	var config DeploymentEventSubscriptionConfig
	if err := json.Unmarshal(release.ReleaseConfig, &config); err != nil {
		return nil, err
	}
	rows, err := q.LockEventLossPromotionSubscriptions(ctx, tx, mustPgUUID(appID))
	if err != nil {
		return nil, err
	}
	active := pgEventRoutingMatchers(rows)
	if config.EventLossPolicy != nil && config.EventLossPolicy.Mode == api.EventLossModeCumulative {
		if !finalCanary {
			return nil, cumulativeEventLossNeedsCanary()
		}
		if err := q.LockCanaryEventLossAcceptances(ctx, tx, mustPgUUID(accountID)); err != nil {
			return nil, err
		}
		report, err := pgSampleCanaryEventLoss(ctx, tx, deploymentID, active, true, predecessor)
		if err = p.recordObservationResult(report, err); err != nil || p.policy == nil {
			return report, err
		}
		config.EventLossPolicy = nil // Run any additional explicit acceptance-time check.
	}
	return p.evaluate(ctx, accountID, appID, deploymentID, config, release.ReleaseConfig,
		func(req api.EventRoutingImpactRequest, cutoff time.Time) ([]eventcontract.Subscription, []retainedEventCandidate, error) {
			candidates, err := pgEventRoutingImpactCandidates(ctx, tx, accountID, appID, req, cutoff)
			return active, candidates, err
		})
}

func (m *MemStore) checkEventLossPromotionLocked(ctx context.Context, d Deployment, percent int, finalCanary bool, predecessor *string) (_ *api.EventLossPromotionReport, resultErr error) {
	p, _ := ctx.Value(eventLossPromotionKey{}).(eventLossPromotion)
	intent := m.eventSubscriptionIntents[d.ID]
	if p.policy == nil && (percent != 100 || intent.Config == nil || intent.Config.EventLossPolicy == nil) {
		return nil, nil
	}
	app, ok := m.eventSubscriptionAppLocked(d.AppID)
	if !ok || app.Status == AppDeleted {
		return nil, ErrEventLossPromotionUnavailable
	}
	if err := p.checkTarget(app.AccountID, d.ID, percent); err != nil {
		return nil, err
	}
	if !IsProductionScope(d.Scope) || (!finalCanary && d.CanaryTotalSteps > 0 && d.RolloutState != "complete") ||
		intent.Config == nil || (intent.Status != "staged" && intent.Status != "activated") {
		return nil, ErrEventLossPromotionUnavailable
	}
	if d.Scope != "production" {
		for _, other := range m.deployments {
			if other.AppID == d.AppID && other.Scope == "production" && other.Status == DeployLive && other.TrafficPercent > 0 {
				return nil, ErrEventLossPromotionUnavailable
			}
		}
	}
	raw, err := json.Marshal(intent.Config)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	defer func() { resultErr = eventLossPromotionTimeout(ctx, resultErr) }()
	config := *intent.Config
	if config.EventLossPolicy != nil && config.EventLossPolicy.Mode == api.EventLossModeCumulative {
		if !finalCanary {
			return nil, cumulativeEventLossNeedsCanary()
		}
		active := m.eventRoutingImpactMatchersLocked(app.AccountID, canonicalMemUUID(d.AppID))
		report, err := m.sampleCanaryEventLossLocked(ctx, d.ID, active, raw, true, predecessor)
		if err = p.recordObservationResult(report, err); err != nil || p.policy == nil {
			return report, err
		}
		config.EventLossPolicy = nil
	}
	return p.evaluate(ctx, app.AccountID, d.AppID, d.ID, config, raw,
		func(req api.EventRoutingImpactRequest, cutoff time.Time) ([]eventcontract.Subscription, []retainedEventCandidate, error) {
			return m.eventRoutingImpactInputsLocked(ctx, app.AccountID, canonicalMemUUID(d.AppID), req, cutoff)
		})
}

func (p eventLossPromotion) recordObservationResult(report *api.EventLossPromotionReport, err error) error {
	if err != nil {
		return err
	}
	if p.report != nil {
		*p.report = *report
	}
	if report.Gate.Status != "passed" {
		return ErrEventLossPromotionBlocked
	}
	return nil
}

func eventLossPromotionTimeout(ctx context.Context, err error) error {
	if err != nil && (errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return errors.Join(ErrEventLossPromotionTimeout, err)
	}
	return err
}

func hasExplicitEventLossPromotion(ctx context.Context) bool {
	p, _ := ctx.Value(eventLossPromotionKey{}).(eventLossPromotion)
	return p.policy != nil
}

func (p eventLossPromotion) evaluate(ctx context.Context, accountID, appID, deploymentID string, config DeploymentEventSubscriptionConfig, raw []byte,
	inputs func(api.EventRoutingImpactRequest, time.Time) ([]eventcontract.Subscription, []retainedEventCandidate, error),
) (*api.EventLossPromotionReport, error) {
	var policies []api.EventLossPromotionPolicy
	if config.EventLossPolicy != nil {
		policy, err := config.EventLossPolicy.At(time.Now().UTC())
		if err != nil {
			return nil, errors.Join(ErrEventLossPromotionUnavailable, err)
		}
		policies = append(policies, policy)
	}
	if p.policy != nil {
		policies = append(policies, *p.policy)
	}
	var report *api.EventLossPromotionReport
	for _, policy := range policies {
		req := api.EventRoutingImpactRequest{From: policy.From, Until: policy.Until, Limit: policy.Limit, EventSubscriptions: config.Subscriptions}
		proposed, cutoff, err := validateEventRoutingImpact(accountID, appID, &req)
		if err != nil {
			return nil, err
		}
		active, candidates, err := inputs(req, cutoff)
		if err != nil {
			return nil, err
		}
		impact, err := evaluateEventRoutingImpact(ctx, uuid.MustParse(accountID).String(), req, cutoff, active, proposed, candidates)
		if err != nil {
			return nil, err
		}
		report = &api.EventLossPromotionReport{DeploymentID: deploymentID}
		err = fillEventLossPromotionReport(report, impact, active, raw, policy.MaxEventLoss)
		if p.report != nil {
			*p.report = *report
		}
		if err != nil {
			return report, err
		}
	}
	return report, nil
}

func fillEventLossPromotionReport(report *api.EventLossPromotionReport, impact api.EventRoutingImpactResponse, active []eventcontract.Subscription, rawProposal []byte, budget int) error {
	var err error
	report.ActiveSHA256, report.ProposedSHA256, err = eventLossDigests(active, rawProposal)
	if err != nil {
		return err
	}
	for i := range impact.Examples {
		example := &impact.Examples[i]
		example.ReceiptURL = api.EventReceiptURL(example.EventSource, example.EventID)
	}
	report.History = impact
	report.Gate = api.EvaluateEventLossGate(impact, budget)
	if report.Gate.Status != "passed" {
		return ErrEventLossPromotionBlocked
	}
	return nil
}

func eventLossDigests(active []eventcontract.Subscription, rawProposal []byte) (string, string, error) {
	// A deterministic fingerprint of the inputs to the active matcher. Row
	// ordering is irrelevant to routing and differs across stores.
	rows := make([]string, 0, len(active))
	for _, sub := range active {
		row, err := json.Marshal(sub)
		if err != nil {
			return "", "", err
		}
		rows = append(rows, string(row))
	}
	slices.Sort(rows)
	encoded, err := json.Marshal(rows)
	if err != nil {
		return "", "", err
	}
	activeDigest, proposedDigest := sha256.Sum256(encoded), sha256.Sum256(rawProposal)
	return hex.EncodeToString(activeDigest[:]), hex.EncodeToString(proposedDigest[:]), nil
}
