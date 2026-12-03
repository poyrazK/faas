package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func runDebugBundleCapture(wait time.Duration, retryAt *time.Time, capture func(context.Context) (json.RawMessage, error)) (json.RawMessage, bool, error) {
	if wait == 0 {
		bundle, err := capture(context.Background())
		return bundle, false, err
	}
	signalCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signalCtx, wait)
	defer cancel()
	progress := osStderr
	if jsonOutput {
		progress = io.Discard
	}
	var latest json.RawMessage
	err := waitForDebugRetry(ctx, retryAt, progress)
	if err == nil {
		latest, err = waitDebugAutoCapture(ctx, capture, progress)
	}
	if errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if len(latest) == 0 {
			return nil, false, errors.New("the wait expired before an automatic capture completed")
		}
		return latest, true, nil
	}
	return latest, false, err
}

func waitDebugAutoCapture(ctx context.Context, capture func(context.Context) (json.RawMessage, error), progress io.Writer) (json.RawMessage, error) {
	var latest json.RawMessage
	for ctx.Err() == nil {
		bundle, err := capture(ctx)
		if _, stop := debugIncidentPlanStopCode(err); stop {
			return latest, err
		}
		if ctx.Err() != nil {
			break
		}
		now := time.Now()
		next := debugAutoCaptureNextWindow(api.DebugRouteClientWindowEnd(now))
		var summary string
		if err != nil {
			if !api.TransientReadError(err) {
				return latest, err
			}
			summary = "A temporary read failure interrupted capture."
			if retryAt := api.RetryAfterAt(err, now); retryAt.After(next) {
				next = retryAt
			}
		} else {
			var outcome struct {
				Selection *mcpmanagement.TopRouteSelection `json:"route_selection"`
			}
			if err := json.Unmarshal(bundle, &outcome); err != nil {
				return latest, fmt.Errorf("decode automatic capture result: %w", err)
			}
			latest = bundle
			if debugAutoCaptureWaitReason(outcome.Selection) == "" {
				return latest, nil
			}
			summary = outcome.Selection.Summary
			if retryAt := outcome.Selection.RetryAt; retryAt != nil && retryAt.After(next) {
				next = *retryAt
			}
		}
		if _, err := fmt.Fprintf(progress, "Waiting — %s Next check at %s.\n", summary, next.Format(time.RFC3339)); err != nil {
			return latest, err
		}
		if !waitDebugWatch(ctx, time.Until(next)) {
			break
		}
	}
	return latest, ctx.Err()
}

func debugAutoCaptureNextWindow(windowEnd time.Time) time.Time {
	return windowEnd.Add(time.Minute + api.DebugRouteClientWindowDelay)
}

func debugAutoCaptureSavedRetryAt(review debugBundleReview) *time.Time {
	var next time.Time
	windowEnd := review.selection.WindowEnd
	if windowEnd != nil && !windowEnd.IsZero() && windowEnd.Equal(windowEnd.Truncate(time.Minute)) &&
		!windowEnd.After(api.DebugRouteRecoveryWindowEnd(review.CapturedAt)) {
		next = debugAutoCaptureNextWindow(*windowEnd)
	}
	if retryAt := review.selection.RetryAt; retryAt != nil && retryAt.After(next) {
		next = *retryAt
	}
	if next.IsZero() {
		return nil
	}
	return &next
}

func waitForDebugRetry(ctx context.Context, retryAt *time.Time, progress io.Writer) error {
	if retryAt != nil {
		if delay := time.Until(*retryAt); delay > 0 {
			if _, err := fmt.Fprintf(progress, "Waiting until the saved retry time %s.\n", retryAt.Format(time.RFC3339Nano)); err != nil {
				return err
			}
			waitDebugWatch(ctx, delay)
		}
	}
	return ctx.Err()
}

func debugAutoCaptureWaitReason(selection *mcpmanagement.TopRouteSelection) string {
	if selection == nil || selection.RequestedSignal != "auto" || selection.Status != "insufficient_evidence" {
		return ""
	}
	pending := ""
	for _, check := range selection.Checks {
		switch check.Reason {
		case "route_access_denied", "route_scope_unconfirmed":
			return ""
		case "post_rollout_window_pending", "no_observed_routes", "route_samples_insufficient", "latency_samples_insufficient",
			"route_telemetry_incomplete", "route_attribution_incomplete", "split_traffic", "serving_period_unconfirmed", "serving_releases_changed",
			"scoped_health_temporarily_unavailable", "route_capture_temporarily_unavailable":
			if pending == "" {
				pending = check.Reason
			}
		}
	}
	return pending
}
