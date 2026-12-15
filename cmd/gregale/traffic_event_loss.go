package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func trafficEventLossPolicy(fs *flag.FlagSet, from, until string, limit, budget int) (*api.EventLossPromotionPolicy, error) {
	var requested, budgetSet bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "max-event-loss":
			budgetSet = true
			requested = true
		case "event-history-from", "event-history-until", "event-history-limit":
			requested = true
		}
	})
	if !requested {
		return nil, nil
	}
	if !budgetSet || budget < 0 {
		return nil, errors.New("event history at promotion requires a non-negative --max-event-loss")
	}
	window, err := parseDeployEventHistory(from, until, limit)
	if err != nil {
		return nil, err
	}
	return &api.EventLossPromotionPolicy{From: window.From, Until: window.Until, Limit: window.Limit, MaxEventLoss: budget}, nil
}

func confirmEventLossPromotion(d api.DeploymentResponse, targetID string, policy *api.EventLossPromotionPolicy) error {
	if policy == nil {
		return nil
	}
	report := d.EventLossPromotion
	if report == nil || report.Gate.Status != "passed" || report.Gate.MaxEventLoss != policy.MaxEventLoss ||
		!sameBindingDeployment(report.DeploymentID, targetID) || !sameBindingDeployment(d.ID, targetID) ||
		!report.History.From.Equal(policy.From) || !report.History.Until.Equal(policy.Until) ||
		api.EvaluateEventLossGate(report.History, policy.MaxEventLoss) != report.Gate {
		return errors.New("server did not confirm a passing event loss check for this release and window. Inspect traffic before retrying")
	}
	return nil
}

func renderTrafficEventLoss(w io.Writer, report *api.EventLossPromotionReport) {
	if report == nil {
		return
	}
	history := report.History
	if report.MinEvents > 0 {
		history.Truncated = false
	}
	renderDeployEventHistory(w, &history)
	gate := report.Gate
	_, _ = fmt.Fprintf(w, "Event loss gate %s (%d lost, budget %d)\n", gate.Status, gate.LostEventCount, gate.MaxEventLoss)
	if report.Hold != nil {
		_, _ = fmt.Fprintf(w, "  Event loss hold deadline %s\n", report.Hold.DeadlineAt.Format(time.RFC3339Nano))
	}
	if report.MinEvents > 0 {
		_, _ = fmt.Fprintf(w, "  Cumulative sample minimum is %d events\n", report.MinEvents)
		if gate.Reason != "" {
			_, _ = fmt.Fprintf(w, "  %s\n", gate.Reason)
		}
	}
}

func printTrafficPromotionError(err error) int {
	return printEventLossError("Traffic promote failed", err)
}

func printEventLossError(title string, err error) int {
	var apiErr *api.APIError
	if !jsonOutput && errors.As(err, &apiErr) {
		renderTrafficEventLoss(osStderr, apiErr.Problem.EventLossPromotion)
	}
	return printErr(title, err)
}
