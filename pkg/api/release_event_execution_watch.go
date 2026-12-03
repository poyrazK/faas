package api

import (
	"errors"
	"math"
	"time"
)

const (
	ReleaseEventExecutionFailureWebhook  = "deployment.event_execution_failed"
	ReleaseEventExecutionRollbackTrigger = "event_execution_watch"
)

// ReleaseEventExecutionWatchPolicy observes original event handlers after production cutover.
type ReleaseEventExecutionWatchPolicy struct {
	OnBreach                string `json:"on_breach,omitempty" yaml:"on_breach,omitempty" toml:"on_breach"`
	MaxTerminalFailedEvents *int   `json:"max_terminal_failed_events,omitempty" yaml:"max_terminal_failed_events,omitempty" toml:"max_terminal_failed_events"`
	WindowSeconds           int    `json:"window_seconds,omitempty" yaml:"window_seconds,omitempty" toml:"window_seconds"`
	MinEvents               int    `json:"min_events" yaml:"min_events" toml:"min_events"`
	MaxFailedEvents         int    `json:"max_failed_events" yaml:"max_failed_events" toml:"max_failed_events"`
}

func (p ReleaseEventExecutionWatchPolicy) Validate() error {
	if p.OnBreach != "" && p.OnBreach != ReleaseEventLossOnBreachAlert && p.OnBreach != ReleaseEventLossOnBreachRollback {
		return errors.New("on_breach must be alert or rollback")
	}
	if p.OnBreach == ReleaseEventLossOnBreachRollback && p.MaxTerminalFailedEvents == nil {
		return errors.New("on_breach: rollback requires max_terminal_failed_events")
	}
	if p.MaxTerminalFailedEvents != nil {
		if p.OnBreach != ReleaseEventLossOnBreachRollback {
			return errors.New("max_terminal_failed_events requires on_breach: rollback")
		}
		if *p.MaxTerminalFailedEvents < 0 || *p.MaxTerminalFailedEvents > math.MaxInt32 {
			return errors.New("max_terminal_failed_events must be a non-negative 32-bit integer")
		}
	}
	if p.WindowSeconds < 0 || p.WindowSeconds > int(ReleaseEventLossWatchWindowMax/time.Second) {
		return errors.New("window_seconds must be between 1 and 1800 when set")
	}
	if err := validateReleaseEventWatchWindow(p.OnBreach, p.WindowSeconds); err != nil {
		return err
	}
	if p.MinEvents < 1 || p.MinEvents > ReleaseEventExecutionWatchMaxDeliveries {
		return errors.New("min_events must be between 1 and 1000")
	}
	if p.MaxFailedEvents < 0 || p.MaxFailedEvents > math.MaxInt32 {
		return errors.New("max_failed_events must be a non-negative 32-bit integer")
	}
	return nil
}

type ReleaseEventExecutionWatch struct {
	PredecessorID           string                        `json:"predecessor_deployment_id,omitempty"`
	OnBreach                string                        `json:"on_breach,omitempty"`
	MaxTerminalFailedEvents *int                          `json:"max_terminal_failed_events,omitempty"`
	ConfirmedTerminalEvents int                           `json:"confirmed_terminal_events"`
	TerminalFailedEvents    int                           `json:"terminal_failed_events"`
	Rollback                *ReleaseEventLossRollback     `json:"rollback,omitempty"`
	DeploymentID            string                        `json:"deployment_id"`
	Status                  string                        `json:"status"`
	Reason                  string                        `json:"reason"`
	StartedAt               time.Time                     `json:"started_at"`
	DeadlineAt              time.Time                     `json:"deadline_at"`
	ObservedAt              *time.Time                    `json:"observed_at,omitempty"`
	FinishedAt              *time.Time                    `json:"finished_at,omitempty"`
	AlertedAt               *time.Time                    `json:"alerted_at,omitempty"`
	MinEvents               int                           `json:"min_events"`
	MaxFailedEvents         int                           `json:"max_failed_events"`
	ConfirmedEvents         int                           `json:"confirmed_events"`
	FailedEvents            int                           `json:"failed_events"`
	Succeeded               int                           `json:"succeeded"`
	Retried                 int                           `json:"retried"`
	Failed                  int                           `json:"failed"`
	DeadLettered            int                           `json:"dead_lettered"`
	Pending                 int                           `json:"pending"`
	Unknown                 int                           `json:"unknown"`
	Truncated               bool                          `json:"truncated"`
	Examples                []ReleaseEventRecoveryReceipt `json:"examples"`
}
