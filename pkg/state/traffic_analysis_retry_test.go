package state

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRetryDeploymentCreation(t *testing.T) {
	aborted := fmt.Errorf("commit: %w", &pgconn.PgError{Code: pgerrcode.SerializationFailure})
	timeout := &TrafficPolicyAnalysisError{Scope: "database_time"}
	unknownCommit := errors.New("connection closed during commit")
	for _, tc := range []struct {
		name     string
		attempts []error
		want     error
	}{
		{"new transaction succeeds", []error{aborted, nil}, nil},
		{"bounded", []error{aborted, aborted, aborted}, aborted},
		{"shared budget", []error{aborted, timeout, aborted}, aborted},
		{"conflict", []error{ErrConflict}, ErrConflict},
		{"ambiguous commit", []error{unknownCommit}, unknownCommit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := retryDeploymentCreation(t.Context(), func() error {
				calls++
				if calls > len(tc.attempts) {
					t.Fatal("unexpected retry")
				}
				return tc.attempts[calls-1]
			})
			if calls != len(tc.attempts) || !errors.Is(err, tc.want) {
				t.Fatalf("attempts=%d error=%v", calls, err)
			}
		})
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	err := retryDeploymentCreation(ctx, func() error {
		calls++
		cancel()
		return aborted
	})
	if calls != 1 || !errors.Is(err, aborted) {
		t.Fatalf("canceled create attempts=%d error=%v", calls, err)
	}
}

// An app delete failed outright when its traffic policy analysis ran past
// its 2 s budget during a database stall (prod 2026-11-09). Only the time
// budgets are retried, and only a bounded number of times.
func TestRetryTrafficAnalysisTimeout(t *testing.T) {
	timeout := &TrafficPolicyAnalysisError{Scope: "time", Unit: "milliseconds", Limit: 2000, Observed: 2001}
	for _, tc := range []struct {
		name      string
		errs      []error
		wantCalls int
		wantErr   error
	}{
		{"succeeds after a timeout", []error{timeout, nil}, 2, nil},
		{"database time also retries", []error{&TrafficPolicyAnalysisError{Scope: "database_time"}, nil}, 2, nil},
		{"bounded", []error{timeout, timeout, timeout, nil}, trafficAnalysisTimeoutAttempts, timeout},
		{"policy rejection is final", []error{&TrafficPolicyAnalysisError{Scope: "states"}}, 1, nil},
		{"other errors are final", []error{ErrConflict}, 1, ErrConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := retryTrafficAnalysisTimeout(context.Background(), func() error {
				err := tc.errs[calls]
				calls++
				return err
			})
			if calls != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls, tc.wantCalls)
			}
			if tc.wantErr != nil && !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if tc.name == "policy rejection is final" && err == nil {
				t.Fatal("a rejected policy was swallowed")
			}
		})
	}
}
