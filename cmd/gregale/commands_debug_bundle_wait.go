package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/mcpmanagement"
)

func runDebugBundleCapture(wait time.Duration, retryAt *time.Time, previous json.RawMessage, capture func(context.Context) (json.RawMessage, error)) (json.RawMessage, bool, error) {
	if wait == 0 {
		bundle, err := capture(context.Background())
		if len(previous) != 0 && api.TransientReadError(err) {
			now := time.Now()
			retryAt := debugTransientReadRetryAt(err, now, debugAutoCaptureNextWindow(api.DebugRouteClientWindowEnd(now)), nil)
			bundle, err = debugAutoCaptureWithRetryAt(previous, retryAt)
		}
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
		latest, err = waitDebugAutoCapture(ctx, capture, progress, previous)
	}
	if errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if len(latest) == 0 {
			if len(previous) != 0 {
				// There is a saved capture to display and no new artifact to write.
				return nil, true, nil
			}
			return nil, false, errors.New("the wait expired before an automatic capture completed")
		}
		return latest, true, nil
	}
	return latest, false, err
}

func waitDebugAutoCapture(ctx context.Context, capture func(context.Context) (json.RawMessage, error), progress io.Writer, previous json.RawMessage) (json.RawMessage, error) {
	var latest json.RawMessage
	var readRetryAt time.Time
	var readErr error
	var serverRetryAt time.Time
	for ctx.Err() == nil {
		bundle, err := capture(ctx)
		if _, stop := debugIncidentPlanStopCode(err); stop {
			return latest, err
		}
		now := time.Now()
		ctxErr := ctx.Err()
		transient := api.TransientReadError(err)
		if debugTerminalReadError(err, ctxErr, transient) {
			return latest, err
		}
		if transient {
			readErr, serverRetryAt = err, api.RetryAfterAt(err, now)
		}
		if ctxErr != nil {
			var replyRetryAt *time.Time
			if err == nil && errors.Is(ctxErr, context.DeadlineExceeded) {
				if selection, decodeErr := debugAutoCaptureSelection(bundle); decodeErr == nil && debugAutoCaptureWaitReason(selection) != "" {
					replyRetryAt = selection.RetryAt
					if replyRetryAt != nil {
						readErr, serverRetryAt = nil, *replyRetryAt
					}
				}
			}
			readRetryAt = debugReadRetryAtDeadline(ctx, err, replyRetryAt, readRetryAt)
			break
		}
		next := debugAutoCaptureNextWindow(api.DebugRouteClientWindowEnd(now))
		var summary string
		if err != nil {
			summary = "A temporary read failure interrupted capture."
			if serverRetryAt.After(next) {
				next = serverRetryAt
			}
			readRetryAt = next
		} else {
			selection, err := debugAutoCaptureSelection(bundle)
			if err != nil {
				return latest, fmt.Errorf("decode automatic capture result: %w", err)
			}
			latest = bundle
			readRetryAt = time.Time{}
			if debugAutoCaptureWaitReason(selection) == "" {
				return latest, nil
			}
			summary = selection.Summary
			if retryAt := selection.RetryAt; retryAt != nil && retryAt.After(next) {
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
	now := time.Now()
	if readRetryAt.After(now) {
		if len(latest) == 0 {
			latest = previous
		}
		if len(latest) != 0 {
			bundle, err := debugAutoCaptureWithRetryAt(latest, readRetryAt)
			if err != nil {
				return latest, err
			}
			latest = bundle
		}
	}
	if len(latest) == 0 && len(previous) == 0 && errors.Is(ctx.Err(), context.DeadlineExceeded) {
		var readProblem *api.APIError
		if serverRetryAt.After(now) {
			if !errors.As(readErr, &readProblem) {
				readProblem = &api.APIError{Problem: *api.NewProblem(http.StatusServiceUnavailable, "temporarily_unavailable",
					"Automatic capture is waiting", "The wait expired before an automatic capture completed. Retry after the server delay.")}
			}
			problem := *readProblem
			problem.Problem.RetryAfterSeconds = new(int64(math.Ceil(serverRetryAt.Sub(now).Seconds())))
			return nil, &problem
		}
		if serverRetryAt.IsZero() && errors.As(readErr, &readProblem) {
			return nil, readProblem
		}
	}
	return latest, ctx.Err()
}

func debugTerminalReadError(err, ctxErr error, transient bool) bool {
	return err != nil && !transient && (ctxErr == nil ||
		errors.Is(ctxErr, context.DeadlineExceeded) && !errors.Is(err, context.Canceled))
}

func debugAutoCaptureSelection(bundle json.RawMessage) (*mcpmanagement.TopRouteSelection, error) {
	var outcome struct {
		Selection *mcpmanagement.TopRouteSelection `json:"route_selection"`
	}
	err := json.Unmarshal(bundle, &outcome)
	return outcome.Selection, err
}

func debugTransientReadRetryAt(err error, now, fallback time.Time, replyRetryAt *time.Time) time.Time {
	if replyRetryAt != nil && replyRetryAt.After(fallback) {
		fallback = *replyRetryAt
	}
	if retryAt := api.RetryAfterAt(err, now); retryAt.After(fallback) {
		return retryAt
	}
	return fallback
}

func debugReadRetryAtDeadline(ctx context.Context, err error, replyRetryAt *time.Time, saved time.Time) time.Time {
	if !errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return saved
	}
	// Keep the retry hint without replacing evidence after the deadline.
	if err == nil || api.TransientReadError(err) {
		return debugTransientReadRetryAt(err, time.Now(), saved, replyRetryAt)
	}
	return saved
}

func debugAutoCaptureWithRetryAt(bundle json.RawMessage, retryAt time.Time) (json.RawMessage, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(bundle, &fields); err != nil {
		return nil, fmt.Errorf("decode pending capture: %w", err)
	}
	var selection map[string]json.RawMessage
	if err := json.Unmarshal(fields["route_selection"], &selection); err != nil {
		return nil, fmt.Errorf("decode pending route selection: %w", err)
	}
	var saved time.Time
	if raw := selection["retry_at"]; len(raw) != 0 {
		if err := json.Unmarshal(raw, &saved); err != nil {
			return nil, fmt.Errorf("decode saved capture retry time: %w", err)
		}
	}
	if !retryAt.After(saved) {
		return bundle, nil
	}
	encoded, err := json.Marshal(retryAt.UTC())
	if err != nil {
		return nil, fmt.Errorf("encode capture retry time: %w", err)
	}
	selection["retry_at"] = encoded
	fields["route_selection"], err = json.Marshal(selection)
	if err != nil {
		return nil, fmt.Errorf("encode pending route selection: %w", err)
	}
	return json.Marshal(fields)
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
			"scoped_health_temporarily_unavailable", "route_capture_temporarily_unavailable", "route_discovery_temporarily_unavailable":
			if pending == "" {
				pending = check.Reason
			}
		}
	}
	return pending
}
