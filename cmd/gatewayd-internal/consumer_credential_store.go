package main

import (
	"context"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

// consumerCredentialStore adapts the Postgres store to the gateway's
// consumer credential gate (ADR-20261206150000). It reads declarations and
// names of set fields only; sealed values never leave Postgres here.
type consumerCredentialStore struct{ store *state.PgStore }

func newConsumerCredentialStore(store *state.PgStore) gateway.ConsumerCredentialSource {
	if store == nil {
		return nil
	}
	return consumerCredentialStore{store: store}
}

func (a consumerCredentialStore) ConsumerCredentialFields(ctx context.Context, accountID, appID string) ([]gateway.ConsumerCredentialField, error) {
	fields, err := a.store.ListConsumerCredentialFields(ctx, accountID, appID)
	if err != nil {
		return nil, err
	}
	out := make([]gateway.ConsumerCredentialField, 0, len(fields))
	for _, f := range fields {
		out = append(out, gateway.ConsumerCredentialField{Name: f.Name, Label: f.Label, Required: f.Required, Delivery: f.Delivery})
	}
	return out, nil
}

func (a consumerCredentialStore) ConsumerCredentialsSet(ctx context.Context, accountID, appID, consumerID string) (map[string]bool, error) {
	creds, err := a.store.ListConsumerCredentials(ctx, accountID, appID, consumerID)
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(creds))
	for _, c := range creds {
		set[c.Name] = true
	}
	return set, nil
}
