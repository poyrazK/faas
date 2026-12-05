package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// EventRoutingImpactRequest compares an explicit replacement subscription set
// with the current enabled set over a bounded platform acceptance-time window.
type EventRoutingImpactRequest struct {
	From               time.Time               `json:"from"`
	Until              time.Time               `json:"until"`
	Limit              int                     `json:"limit,omitempty"`
	EventSubscriptions []EventSubscriptionSpec `json:"event_subscriptions"`
}

func (r EventRoutingImpactRequest) Validate() error {
	if err := (EventReplayPreviewOptions{From: r.From, Until: r.Until, Limit: r.Limit}).Validate(); err != nil {
		return err
	}
	if r.EventSubscriptions == nil {
		return errors.New("event_subscriptions must be an array")
	}
	if maxSubscriptions := MustLimitsFor(PlanScale).EventSubscriptionsPerApp; len(r.EventSubscriptions) > maxSubscriptions {
		return fmt.Errorf("event_subscriptions must contain at most %d subscriptions", maxSubscriptions)
	}
	return nil
}

type EventRoutingImpactResponse struct {
	From               time.Time                   `json:"from"`
	Until              time.Time                   `json:"until"`
	CutoffAt           time.Time                   `json:"cutoff_at"`
	ExaminedCount      int                         `json:"examined_count"`
	ActiveMatchCount   int                         `json:"active_match_count"`
	ProposedMatchCount int                         `json:"proposed_match_count"`
	GainedEventCount   int                         `json:"gained_event_count"`
	LostEventCount     int                         `json:"lost_event_count"`
	GainReasons        map[string]int              `json:"gain_reasons"`
	LossReasons        map[string]int              `json:"loss_reasons"`
	Examples           []EventRoutingImpactExample `json:"examples"`
	Truncated          bool                        `json:"truncated"`
}

type EventRoutingImpactExample struct {
	EventID     string                     `json:"event_id"`
	EventSource string                     `json:"event_source"`
	EventType   string                     `json:"event_type"`
	AcceptedAt  time.Time                  `json:"accepted_at"`
	ReceiptURL  string                     `json:"receipt_url"`
	Changes     []EventRoutingImpactChange `json:"changes"`
}

type EventRoutingImpactChange struct {
	Source          string   `json:"source"`
	Type            string   `json:"type"`
	ActiveMatches   int      `json:"active_matches"`
	ProposedMatches int      `json:"proposed_matches"`
	Reasons         []string `json:"reasons"`
}

// EventLossGate evaluates a bounded retained-event comparison for CI or cutover.
type EventLossGate struct {
	Status         string `json:"status"`
	MaxEventLoss   int    `json:"max_event_loss"`
	LostEventCount int    `json:"lost_event_count"`
	Code           string `json:"code,omitempty"`
	Reason         string `json:"reason,omitempty"`
}

const (
	CodeEventLossBudgetExceeded   = "event_loss_budget_exceeded"
	CodeEventLossScanEmpty        = "event_loss_scan_empty"
	CodeEventLossScanTruncated    = "event_loss_scan_truncated"
	CodeEventLossMinimumSamples   = "event_loss_minimum_samples"
	CodeEventLossObservationStale = "event_loss_observation_stale"
)

func EvaluateEventLossGate(report EventRoutingImpactResponse, budget int) EventLossGate {
	gate := EventLossGate{Status: "passed", MaxEventLoss: budget, LostEventCount: report.LostEventCount}
	switch {
	case report.LostEventCount > budget:
		gate.Status, gate.Code = "failed", CodeEventLossBudgetExceeded
		gate.Reason = fmt.Sprintf("Lost matches for %d examined events exceeded the budget of %d", report.LostEventCount, budget)
	case report.ExaminedCount == 0:
		gate.Status, gate.Code = "inconclusive", CodeEventLossScanEmpty
		gate.Reason = "The history window contained no retained events. Choose a window with retained events."
	case report.Truncated:
		gate.Status, gate.Code = "inconclusive", CodeEventLossScanTruncated
		gate.Reason = "More retained events remain in the window. Narrow the window or increase the scan limit."
	}
	return gate
}

// EventLossPromotionPolicy selects the retained window for a guarded cutover.
// Proposed subscriptions come from the deployment's stored declaration.
type EventLossPromotionPolicy struct {
	From         time.Time `json:"from"`
	Until        time.Time `json:"until"`
	Limit        int       `json:"limit,omitempty"`
	MaxEventLoss int       `json:"max_event_loss"`
}

// EventLossCanaryPolicy configures the evidence required at production cutover.
type EventLossCanaryPolicy struct {
	Mode         string `json:"mode,omitempty" yaml:"mode,omitempty" toml:"mode"`
	Lookback     string `json:"lookback,omitempty" yaml:"lookback,omitempty" toml:"lookback"`
	HoldTimeout  string `json:"hold_timeout,omitempty" yaml:"hold_timeout,omitempty" toml:"hold_timeout"`
	MinEvents    int    `json:"min_events,omitempty" yaml:"min_events,omitempty" toml:"min_events"`
	Limit        int    `json:"limit,omitempty" yaml:"limit,omitempty" toml:"limit"`
	MaxEventLoss int    `json:"max_event_loss" yaml:"max_event_loss" toml:"max_event_loss"`
}

const EventLossModeCumulative = "cumulative"

func (p EventLossCanaryPolicy) Validate() error {
	if _, err := p.RollbackDelay(); err != nil {
		return err
	}
	switch p.Mode {
	case EventLossModeCumulative:
		if p.Lookback != "" || p.MinEvents < 1 {
			return errors.New("cumulative event loss requires positive min_events and an omitted lookback")
		}
		now := time.Now().UTC()
		return (EventLossPromotionPolicy{From: now.Add(-time.Second), Until: now, Limit: p.Limit, MaxEventLoss: p.MaxEventLoss}).Validate()
	case "", "lookback":
		if p.MinEvents != 0 {
			return errors.New("min_events requires cumulative mode")
		}
		_, err := p.At(time.Now().UTC())
		return err
	default:
		return errors.New("event loss mode must be lookback or cumulative")
	}
}

// RollbackDelay returns the opt-in deadline interval for an event loss hold.
func (p EventLossCanaryPolicy) RollbackDelay() (time.Duration, error) {
	if p.HoldTimeout == "" {
		return 0, nil
	}
	if p.Mode != EventLossModeCumulative {
		return 0, errors.New("hold_timeout requires cumulative mode")
	}
	delay, err := time.ParseDuration(p.HoldTimeout)
	if err != nil || delay <= 0 {
		return 0, errors.New("hold_timeout must be a positive duration such as 10m")
	}
	return delay, nil
}

func (p EventLossCanaryPolicy) At(now time.Time) (EventLossPromotionPolicy, error) {
	lookback, err := time.ParseDuration(p.Lookback)
	if err != nil || lookback <= 0 {
		return EventLossPromotionPolicy{}, errors.New("lookback must be a positive duration such as 15m")
	}
	policy := EventLossPromotionPolicy{From: now.Add(-lookback), Until: now, Limit: p.Limit, MaxEventLoss: p.MaxEventLoss}
	return policy, policy.Validate()
}

func (p EventLossPromotionPolicy) Validate() error {
	if p.MaxEventLoss < 0 {
		return errors.New("max_event_loss must be non-negative")
	}
	return (EventReplayPreviewOptions{From: p.From, Until: p.Until, Limit: p.Limit}).Validate()
}

type EventLossPromotionReport struct {
	DeploymentID   string                     `json:"deployment_id"`
	ActiveSHA256   string                     `json:"active_sha256"`
	ProposedSHA256 string                     `json:"proposed_sha256"`
	Gate           EventLossGate              `json:"gate"`
	History        EventRoutingImpactResponse `json:"history"`
	MinEvents      int                        `json:"min_events,omitempty"`
	Hold           *EventLossCanaryHold       `json:"hold,omitempty"`
}

// EventLossCanaryHold identifies the first block and its exact rollback target.
type EventLossCanaryHold struct {
	StartedAt               time.Time `json:"started_at"`
	DeadlineAt              time.Time `json:"deadline_at"`
	PredecessorDeploymentID string    `json:"predecessor_deployment_id,omitempty"`
}

type CanaryEventLossRecoveryRequest struct {
	ExpectedStep int `json:"expected_step"`
}

type CanaryEventLossRecoveryResponse struct {
	Aborted bool   `json:"aborted"`
	AuditID string `json:"audit_id,omitempty"`
}

// EventReceiptURL identifies the receipt for an event within its account.
func EventReceiptURL(source, id string) string {
	return "/v1/events/receipt?" + url.Values{"source": {source}, "id": {id}}.Encode()
}

// PreviewEventRoutingImpact evaluates a proposed set without creating deliveries.
func (c *Client) PreviewEventRoutingImpact(ctx context.Context, appSlug string, req EventRoutingImpactRequest) (EventRoutingImpactResponse, error) {
	var out EventRoutingImpactResponse
	err := c.do(ctx, http.MethodPost, "/v1/apps/"+url.PathEscape(appSlug)+"/event-subscriptions/impact-preview", req, &out)
	return out, err
}
