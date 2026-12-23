// adr: 20261218082208

// Package opsdk reads 1Password for secret sync through the 1Password Go
// SDK, signed in with a service account token. It is its own package so only
// apid links the SDK's WebAssembly core; pkg/secretsync and its tests don't.
//
// The SDK makes its own HTTPS calls and allows only 1Password's hosts
// (*.1password.com, .ca, .eu): a sync never takes a customer-supplied
// address, so there is no Connect server and no SSRF surface
// (ADR-20261218082208 §1).
package opsdk

import (
	"context"
	"errors"
	"strings"

	onepassword "github.com/1password/onepassword-sdk-go"

	"github.com/onebox-faas/faas/pkg/secretsync"
)

// IntegrationName and IntegrationVersion identify Gregale to 1Password.
const (
	IntegrationName    = "Gregale secret sync"
	IntegrationVersion = "v1"
)

// Open signs in with a service account token. It is secretsync.OnePassword's
// Open.
func Open(ctx context.Context, token string) (secretsync.OnePasswordClient, error) {
	c, err := onepassword.NewClient(ctx,
		onepassword.WithServiceAccountToken(token),
		onepassword.WithIntegrationInfo(IntegrationName, IntegrationVersion))
	if err != nil {
		// Only a refused token is an auth failure: a sync disables itself
		// after an hour of those. A core that won't load, a network error
		// or a timeout is the provider being unavailable.
		fallback := secretsync.CodeProviderUnavailable
		if refusedToken(err) {
			fallback = secretsync.CodeProviderAuthFailed
		}
		return nil, classify(err, fallback)
	}
	return client{c}, nil
}

type client struct{ c *onepassword.Client }

func (c client) ListVaults(ctx context.Context) ([]secretsync.OnePasswordRef, error) {
	vaults, err := c.c.Vaults().List(ctx)
	if err != nil {
		return nil, classify(err, secretsync.CodeProviderUnavailable)
	}
	out := make([]secretsync.OnePasswordRef, 0, len(vaults))
	for _, v := range vaults {
		out = append(out, secretsync.OnePasswordRef{ID: v.ID, Title: v.Title})
	}
	return out, nil
}

func (c client) ListItems(ctx context.Context, vaultID string) ([]secretsync.OnePasswordRef, error) {
	items, err := c.c.Items().List(ctx, vaultID,
		onepassword.NewItemListFilterTypeVariantByState(&onepassword.ItemListFilterByStateInner{Active: true}))
	if err != nil {
		return nil, classify(err, secretsync.CodeProviderUnavailable)
	}
	out := make([]secretsync.OnePasswordRef, 0, len(items))
	for _, it := range items {
		out = append(out, secretsync.OnePasswordRef{ID: it.ID, Title: it.Title})
	}
	return out, nil
}

// ItemFields returns the item's fields. The SDK keeps notes out of Fields,
// as `op item get` marks them with purpose NOTES and import skips them.
func (c client) ItemFields(ctx context.Context, vaultID, itemID string) ([]secretsync.OnePasswordField, error) {
	item, err := c.c.Items().Get(ctx, vaultID, itemID)
	if err != nil {
		return nil, classify(err, secretsync.CodeProviderUnavailable)
	}
	out := make([]secretsync.OnePasswordField, 0, len(item.Fields))
	for _, f := range item.Fields {
		out = append(out, secretsync.OnePasswordField{Label: f.Title, Value: f.Value})
	}
	return out, nil
}

// refusedToken reports whether sign-in failed because 1Password refused the
// token. The SDK reports a bad or revoked service account token as an
// untyped error naming the token or authentication.
func refusedToken(err error) bool {
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"invalid service account token", "invalid token", "unauthorized", "authentication failed", "token was revoked", "invalid signature"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// classify maps the SDK's typed errors to sync error codes. Its messages
// carry no secret values; they are kept as the run's error.
func classify(err error, fallback string) error {
	var rate *onepassword.RateLimitExceededError
	var expired *onepassword.AuthExpiredError
	switch {
	case errors.As(err, &rate):
		return &secretsync.FetchError{Code: secretsync.CodeProviderRateLimited, Err: err}
	case errors.As(err, &expired):
		return &secretsync.FetchError{Code: secretsync.CodeProviderAuthFailed, Err: err}
	}
	return &secretsync.FetchError{Code: fallback, Err: err}
}
