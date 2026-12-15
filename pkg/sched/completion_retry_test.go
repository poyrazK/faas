package sched_test

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// Production 2026-12-05: a completion chosen as a deadlock victim was only
// logged, the row stayed dispatching, and the webhook reached its handler a
// second time when the 60 s lease lapsed.
func TestCompleteWithRetry(t *testing.T) {
	deadlock := fmt.Errorf("state: invocations complete: %w", &pgconn.PgError{Code: "40P01", Message: "deadlock detected"})
	cases := []struct {
		name      string
		failures  []error
		ctx       func() (context.Context, context.CancelFunc)
		wantCalls int
		wantErr   error
		wantRetry int
	}{
		{name: "first write succeeds", wantCalls: 1},
		{name: "deadlock victim then success", failures: []error{deadlock, deadlock}, wantCalls: 3, wantRetry: 2},
		{name: "serialization failure then success", failures: []error{&pgconn.PgError{Code: "40001"}}, wantCalls: 2, wantRetry: 1},
		{name: "pool acquire timeout then success", failures: []error{fmt.Errorf("begin: %w", context.DeadlineExceeded)}, wantCalls: 2, wantRetry: 1},
		{name: "gives up after the last delay", failures: []error{deadlock, deadlock, deadlock, deadlock, deadlock}, wantCalls: 4, wantErr: deadlock, wantRetry: 3},
		{name: "row already settled is not retried", failures: []error{state.ErrNotFound}, wantCalls: 1, wantErr: state.ErrNotFound},
		{name: "conflict is not retried", failures: []error{state.ErrConflict}, wantCalls: 1, wantErr: state.ErrConflict},
		{name: "other database error is not retried", failures: []error{&pgconn.PgError{Code: "23514"}}, wantCalls: 1, wantErr: &pgconn.PgError{Code: "23514"}},
		{
			name: "cancelled caller does not retry", failures: []error{context.DeadlineExceeded}, wantCalls: 1, wantErr: context.DeadlineExceeded,
			ctx: func() (context.Context, context.CancelFunc) {
				ctx, cancel := context.WithCancel(context.Background())
				cancel()
				return ctx, cancel
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sched.SetCompletionRetryDelays(t, time.Millisecond, time.Millisecond, time.Millisecond)
			ctx, cancel := context.WithCancel(context.Background())
			if tc.ctx != nil {
				ctx, cancel = tc.ctx()
			}
			defer cancel()
			calls, retries := 0, 0
			err := sched.CompleteWithRetry(ctx, func(context.Context) error {
				defer func() { calls++ }()
				if calls < len(tc.failures) {
					return tc.failures[calls]
				}
				return nil
			}, func(attempt int, _ error) {
				retries++
				if attempt != retries {
					t.Fatalf("retry callback attempt = %d, want %d", attempt, retries)
				}
			})
			if calls != tc.wantCalls || retries != tc.wantRetry {
				t.Fatalf("calls=%d retries=%d, want calls=%d retries=%d", calls, retries, tc.wantCalls, tc.wantRetry)
			}
			switch {
			case tc.wantErr == nil && err != nil:
				t.Fatalf("unexpected error: %v", err)
			case tc.wantErr != nil && err == nil:
				t.Fatalf("error = nil, want %v", tc.wantErr)
			case tc.wantErr != nil && !sameFailure(err, tc.wantErr):
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func sameFailure(got, want error) bool {
	var gotPg, wantPg *pgconn.PgError
	if errors.As(want, &wantPg) {
		return errors.As(got, &gotPg) && gotPg.Code == wantPg.Code
	}
	return errors.Is(got, want)
}

// The wait between repeats ends with the caller's context.
func TestCompleteWithRetryStopsWhenCallerIsCancelled(t *testing.T) {
	sched.SetCompletionRetryDelays(t, time.Hour)
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := sched.CompleteWithRetry(ctx, func(context.Context) error {
		calls++
		cancel()
		return &pgconn.PgError{Code: "40P01"}
	}, nil)
	if calls != 1 || err == nil {
		t.Fatalf("calls=%d err=%v, want one call and the deadlock error", calls, err)
	}
}
