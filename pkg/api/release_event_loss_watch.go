package api

import (
	"errors"
	"fmt"
	"math"
	"time"
)

const (
	ReleaseEventLossWatchWindowMax = 30 * time.Minute

	ReleaseEventLossWatchObserving    = "observing"
	ReleaseEventLossWatchPassed       = "passed"
	ReleaseEventLossWatchExceeded     = "exceeded"
	ReleaseEventLossWatchInconclusive = "inconclusive"

	ReleaseEventLossWebhookEvent = "deployment.event_loss_detected"

	ReleaseEventLossOnBreachAlert    = "alert"
	ReleaseEventLossOnBreachRollback = "rollback"
	ReleaseEventLossRollbackTrigger  = "event_loss_watch"

	ReleaseEventLossRollbackPending   = "pending"
	ReleaseEventLossRollbackRequested = "requested"
	ReleaseEventLossRollbackVerified  = "verified"
	ReleaseEventLossRollbackBlocked   = "blocked"
	ReleaseEventLossRollbackFailed    = "failed"
)

// ReleaseEventRollbackMinWindowSeconds allows two watch polling intervals
// for observing a breach before a checked rollback can expire.
const ReleaseEventRollbackMinWindowSeconds = 2 * PostReleaseWatchCheckIntervalSeconds

// ReleaseEventLossWatchPolicy is an opt-in production manifest policy.
type ReleaseEventLossWatchPolicy struct {
	WindowSeconds int    `json:"window_seconds,omitempty" yaml:"window_seconds,omitempty" toml:"window_seconds"`
	MinEvents     int    `json:"min_events" yaml:"min_events" toml:"min_events"`
	MaxEventLoss  int    `json:"max_event_loss" yaml:"max_event_loss" toml:"max_event_loss"`
	OnBreach      string `json:"on_breach,omitempty" yaml:"on_breach,omitempty" toml:"on_breach"`
}

func (p ReleaseEventLossWatchPolicy) Validate() error {
	if p.OnBreach != "" && p.OnBreach != ReleaseEventLossOnBreachAlert && p.OnBreach != ReleaseEventLossOnBreachRollback {
		return errors.New("on_breach must be alert or rollback")
	}
	if p.WindowSeconds < 0 || p.WindowSeconds > int(ReleaseEventLossWatchWindowMax/time.Second) {
		return errors.New("window_seconds must be between 1 and 1800 when set")
	}
	if err := validateReleaseEventWatchWindow(p.OnBreach, p.WindowSeconds); err != nil {
		return err
	}
	if p.MinEvents < 1 || p.MinEvents > math.MaxInt32 {
		return errors.New("min_events must be a positive 32-bit integer")
	}
	if p.MaxEventLoss < 0 || p.MaxEventLoss > math.MaxInt32 {
		return errors.New("max_event_loss must be a non-negative 32-bit integer")
	}
	return nil
}

// ReleaseEventLossWatch reports routing evidence for receipts after production cutover.
type ReleaseEventLossWatch struct {
	DeploymentID   string                        `json:"deployment_id"`
	PredecessorID  string                        `json:"predecessor_deployment_id,omitempty"`
	Status         string                        `json:"status"`
	Reason         string                        `json:"reason"`
	StartedAt      time.Time                     `json:"started_at"`
	DeadlineAt     time.Time                     `json:"deadline_at"`
	ObservedAt     *time.Time                    `json:"observed_at,omitempty"`
	FinishedAt     *time.Time                    `json:"finished_at,omitempty"`
	AlertedAt      *time.Time                    `json:"alerted_at,omitempty"`
	MinEvents      int                           `json:"min_events"`
	MaxEventLoss   int                           `json:"max_event_loss"`
	ExaminedCount  int                           `json:"examined_count"`
	MatchedCount   int                           `json:"matched_count"`
	LostEventCount int                           `json:"lost_event_count"`
	UnknownCount   int                           `json:"unknown_count"`
	Incomplete     bool                          `json:"incomplete"`
	Examples       []ReleaseEventRecoveryReceipt `json:"examples"`
	RecoveryURL    string                        `json:"recovery_url,omitempty"`
	OnBreach       string                        `json:"on_breach,omitempty"`
	Rollback       *ReleaseEventLossRollback     `json:"rollback,omitempty"`
}

// ReleaseEventLossRollback is the outcome of a checked rollback requested by an event watch.
type ReleaseEventLossRollback struct {
	Trigger     string     `json:"trigger,omitempty"`
	Status      string     `json:"status"`
	TargetID    string     `json:"target_deployment_id,omitempty"`
	OperationID string     `json:"operation_id,omitempty"`
	Code        string     `json:"code,omitempty"`
	RequestedAt *time.Time `json:"requested_at,omitempty"`
	ResolvedAt  *time.Time `json:"resolved_at,omitempty"`
}

func validateReleaseEventWatchWindow(action string, seconds int) error {
	if action == ReleaseEventLossOnBreachRollback && seconds > 0 && seconds < ReleaseEventRollbackMinWindowSeconds {
		return fmt.Errorf("window_seconds must be at least %d when on_breach is rollback", ReleaseEventRollbackMinWindowSeconds)
	}
	return nil
}
