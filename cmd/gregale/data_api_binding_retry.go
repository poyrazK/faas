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
// same create runs the issue again on that binding once the compute is up.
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
		if err == nil || !retryableDataAPIBindingCreate(err) || time.Now().Add(dataAPIBindingRetryDelay).After(deadline) {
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

func retryableDataAPIBindingCreate(err error) bool {
	var ae *api.APIError
	return errors.As(err, &ae) && ae.Problem.Status == http.StatusServiceUnavailable && ae.Problem.Code == "managed_postgres_unavailable"
}
