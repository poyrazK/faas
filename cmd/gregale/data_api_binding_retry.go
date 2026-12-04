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
// reserved binding, and apid's background retry issues the credential once
// the compute is up (about 50 s later on prod). Repeating the create cannot
// wait for that: until the binding's retry_at passes the repeat answers 409,
// and apid replays that 409 for the idempotency key. So the CLI waits for the
// reserved binding itself to become ready.
var (
	dataAPIBindingRetryBudget = 120 * time.Second
	dataAPIBindingRetryDelay  = 5 * time.Second
)

// createDataAPIBinding creates a Data API binding and, while the database is
// still starting, waits for the reserved binding to be provisioned.
func createDataAPIBinding(ctx context.Context, client *api.Client, database, key string, req api.CreateManagedPostgresBindingRequest) (api.ManagedPostgresBinding, error) {
	binding, err := client.CreateManagedPostgresBinding(api.ContextWithIdempotencyKey(ctx, key), database, req)
	if err == nil || !databaseStarting(err) {
		return binding, err
	}
	if !jsonOutput {
		fmt.Fprintln(os.Stderr, "The database is starting; waiting for its credential...")
	}
	createErr := err
	deadline := time.Now().Add(dataAPIBindingRetryBudget)
	for time.Now().Add(dataAPIBindingRetryDelay).Before(deadline) {
		timer := time.NewTimer(dataAPIBindingRetryDelay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return api.ManagedPostgresBinding{}, ctx.Err()
		case <-timer.C:
		}
		list, err := client.ListManagedPostgresBindings(ctx, database)
		if err != nil {
			continue
		}
		reserved, ok := reservedDataAPIBinding(list.Items, req)
		if !ok {
			// The reservation is gone (deleted meanwhile): report the
			// original failure rather than recreating behind the caller.
			return api.ManagedPostgresBinding{}, createErr
		}
		if reserved.State == "ready" {
			return reserved, nil
		}
	}
	return api.ManagedPostgresBinding{}, createErr
}

// reservedDataAPIBinding finds the live binding the create reserved.
func reservedDataAPIBinding(items []api.ManagedPostgresBinding, req api.CreateManagedPostgresBindingRequest) (api.ManagedPostgresBinding, bool) {
	for _, b := range items {
		if b.AppID != req.AppID || b.Access != req.Access ||
			(req.Scope != "" && b.Scope != req.Scope) ||
			(req.EnvironmentKey != "" && b.EnvironmentKey != req.EnvironmentKey) {
			continue
		}
		switch b.State {
		case "deleting", "deleted", "retiring":
			continue
		}
		return b, true
	}
	return api.ManagedPostgresBinding{}, false
}

func databaseStarting(err error) bool {
	var ae *api.APIError
	return errors.As(err, &ae) && ae.Problem.Status == http.StatusServiceUnavailable && ae.Problem.Code == "managed_postgres_unavailable"
}
