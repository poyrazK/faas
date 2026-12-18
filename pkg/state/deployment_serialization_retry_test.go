package state

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestRetryDeploymentSerialization(t *testing.T) {
	serialization := fmt.Errorf("branch workload %q: %w", "storefront", &pgconn.PgError{Code: pgerrcode.SerializationFailure})
	other := errors.New("boom")
	tests := []struct {
		name      string
		failures  []error
		wantCalls int
		wantErr   error
	}{
		{name: "succeeds first time", wantCalls: 1},
		{name: "retries a serialization failure", failures: []error{serialization}, wantCalls: 2},
		{name: "retries until the bound", failures: []error{serialization, serialization, serialization}, wantCalls: 4},
		{name: "gives up at the bound", failures: []error{serialization, serialization, serialization, serialization, serialization}, wantCalls: deploymentSerializationAttempts, wantErr: serialization},
		{name: "does not retry other errors", failures: []error{other}, wantCalls: 1, wantErr: other},
		{name: "does not retry a deadlock", failures: []error{&pgconn.PgError{Code: pgerrcode.DeadlockDetected}}, wantCalls: 1, wantErr: &pgconn.PgError{Code: pgerrcode.DeadlockDetected}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := retryDeploymentSerialization(context.Background(), func() error {
				calls++
				if calls <= len(tc.failures) {
					return tc.failures[calls-1]
				}
				return nil
			})
			if calls != tc.wantCalls {
				t.Fatalf("calls = %d, want %d", calls, tc.wantCalls)
			}
			if (err == nil) != (tc.wantErr == nil) || err != nil && err.Error() != tc.wantErr.Error() {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestRetryDeploymentSerializationStopsWhenCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	calls := 0
	err := retryDeploymentSerialization(ctx, func() error {
		calls++
		return &pgconn.PgError{Code: pgerrcode.SerializationFailure}
	})
	if calls != 1 || err == nil {
		t.Fatalf("calls = %d err = %v, want one attempt and its error", calls, err)
	}
}
