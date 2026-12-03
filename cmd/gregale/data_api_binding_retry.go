package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// A database that was just created, or that scaled to zero, takes several
// seconds to accept its first owner connection. Its first credential issue
// then answers 503 managed_postgres_unavailable while the server keeps the
// reserved binding. apid never replays a 503 for an idempotency key, so the
// same create returns that binding once it is ready. Until apid's background
// retry has issued the credential (the binding's retry_at has to pass before
// anyone may claim it), a repeated create answers 409 managed_postgres_conflict;
// after a 503 that conflict means "still starting", so it is retried too. A
// conflict on the first attempt is a real one and is returned at once.
var (
	dataAPIBindingRetryBudget = 90 * time.Second
	dataAPIBindingRetryDelay  = 5 * time.Second
)

// createDataAPIBinding creates a Data API binding, retrying with the same
// idempotency key while the database is still starting.
func createDataAPIBinding(ctx context.Context, client *api.Client, database, key string, req api.CreateManagedPostgresBindingRequest) (api.ManagedPostgresBinding, error) {
	deadline := time.Now().Add(dataAPIBindingRetryBudget)
	for attempt := 1; ; attempt++ {
		binding, err := client.CreateManagedPostgresBinding(api.ContextWithIdempotencyKey(ctx, key), database, req)
		if err == nil || !retryableDataAPIBindingCreate(err, attempt > 1) || time.Now().Add(dataAPIBindingRetryDelay).After(deadline) {
			return binding, err
		}
		if attempt == 1 && !jsonOutput {
			fmt.Fprintln(os.Stderr, "The database is starting; retrying its credential...")
		}
		timer := time.NewTimer(dataAPIBindingRetryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return binding, ctx.Err()
		case <-timer.C:
		}
	}
}

// retryableDataAPIBindingCreate reports whether a failed create should be
// repeated. starting is true once an earlier attempt answered 503.
func retryableDataAPIBindingCreate(err error, starting bool) bool {
	var ae *api.APIError
	if !errors.As(err, &ae) {
		return false
	}
	switch {
	case ae.Problem.Status == http.StatusServiceUnavailable && ae.Problem.Code == "managed_postgres_unavailable":
		return true
	case starting && ae.Problem.Status == http.StatusConflict && ae.Problem.Code == "managed_postgres_conflict":
		return true
	}
	return false
}
