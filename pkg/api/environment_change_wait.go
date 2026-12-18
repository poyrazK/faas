package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// WaitForEnvironmentChange is called with a held change when a call waits
// for its approval (ADR-20261205155648 amendment 6). WaitForApproval turns
// waiting on; this only sets what the client prints.
func (c *Client) WaitForEnvironmentChange(notify func(EnvironmentChange)) *Client {
	c.environmentChangeNotify = notify
	return c
}

// pendingEnvironmentChange returns the held change and its status path
// behind an environment_change_approval_required answer.
func pendingEnvironmentChange(err error) (EnvironmentChange, string, bool) {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Problem.Code != CodeEnvironmentChangeApprovalRequired ||
		apiErr.Problem.EnvironmentChange == nil || apiErr.Problem.EnvironmentChange.ID == "" ||
		!strings.HasPrefix(apiErr.Problem.EnvironmentChangePath, "/v1/") {
		return EnvironmentChange{}, "", false
	}
	return *apiErr.Problem.EnvironmentChange, apiErr.Problem.EnvironmentChangePath, true
}

// awaitEnvironmentChange polls a held change until an owner or admin decides
// it. It returns nil once it is approved, so the caller repeats the request,
// and the error to report otherwise.
func (c *Client) awaitEnvironmentChange(ctx context.Context, change EnvironmentChange, path string, original error) error {
	if c.environmentChangeNotify != nil {
		c.environmentChangeNotify(change)
	}
	if !change.ExpiresAt.IsZero() {
		var cancel context.CancelFunc
		ctx, cancel = context.WithDeadline(ctx, change.ExpiresAt)
		defer cancel()
	}
	interval := c.approvalPoll
	if interval <= 0 {
		interval = defaultApprovalPollInterval
	}
	for {
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return environmentChangeEndedError(change, EnvironmentChangeExpired, "")
			}
			return errors.Join(original, ctx.Err())
		case <-timer.C:
		}
		var got EnvironmentChange
		if err := c.do(ctx, http.MethodGet, path, nil, &got); err != nil {
			var apiErr *APIError
			if errors.As(err, &apiErr) {
				return errors.Join(original, err)
			}
			continue // a network blip; keep waiting until the change expires
		}
		switch got.State {
		case EnvironmentChangeApproved:
			return nil
		case EnvironmentChangePending:
		default:
			return environmentChangeEndedError(got, got.State, got.Comment)
		}
	}
}

func environmentChangeEndedError(change EnvironmentChange, state, comment string) error {
	detail := fmt.Sprintf("the held change %s is %s; nothing changed", change.ID, state)
	if comment != "" {
		detail += ": " + comment
	}
	p := NewProblem(http.StatusConflict, CodeEnvironmentChangeNotPending, "Change was not approved", detail).
		WithHint("Run the command again to ask for approval anew.")
	change.State = state
	p.EnvironmentChange = &change
	return &APIError{Problem: *p}
}
