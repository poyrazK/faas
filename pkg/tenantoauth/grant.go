package tenantoauth

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/tenantconnections"
)

var (
	// ErrNotConnected means the tenant has no grant a run may use.
	ErrNotConnected = errors.New("the customer is not connected")
	// ErrNotRenewed means the grant is as it was: it cannot be renewed, was
	// renewed a moment ago, or the provider did not take the refresh.
	ErrNotRenewed = errors.New("the grant was not renewed")
)

// Grant is a customer's access as a run uses it. It holds the token: never
// log it.
type Grant struct {
	ConnectionID string
	Provider     Provider
	Access       string
	generation   int64
}

// Grant opens what the tenant connected at a provider. A refresh under way
// does not stop it: the token in hand works until the provider says no.
func (w *Worker) Grant(ctx context.Context, accountID, tenantID, provider string) (Grant, error) {
	live, ok, err := w.Store.LiveConnection(ctx, accountID, tenantID, provider)
	if err != nil {
		return Grant{}, err
	}
	if !ok {
		return Grant{}, ErrNotConnected
	}
	return w.grant(provider, live)
}

func (w *Worker) grant(provider string, live tenantconnections.Live) (Grant, error) {
	p, ok := ByID(provider)
	if !ok {
		return Grant{}, fmt.Errorf("unknown provider %q", provider)
	}
	tokens, err := OpenTokens(w.Identities, live.ID, live.TokensSealed)
	if err != nil {
		return Grant{}, err
	}
	return Grant{ConnectionID: live.ID, Provider: p, Access: tokens.Access, generation: live.Generation}, nil
}

// Renew returns a newer grant than one the provider answered 401 to. Many
// runs may ask at once: one refreshes and the rest wait for it.
func (w *Worker) Renew(ctx context.Context, accountID, tenantID string, refused Grant) (Grant, error) {
	ctx, cancel := context.WithTimeout(ctx, api.TenantConnectionRenewWaitSec*time.Second)
	defer cancel()
	for tried := false; ; {
		live, ok, err := w.Store.LiveConnection(ctx, accountID, tenantID, refused.Provider.ID)
		switch {
		case err != nil:
			return Grant{}, err
		case !ok:
			return Grant{}, ErrNotConnected
		case live.ID != refused.ConnectionID || live.Generation > refused.generation:
			return w.grant(refused.Provider.ID, live)
		case !live.Refreshing && tried:
			return Grant{}, ErrNotRenewed
		case !live.Refreshing:
			lease := 2 * api.TenantConnectionExchangeTimeoutSec * time.Second
			r, claimed, err := w.Store.ClaimRefreshOf(ctx, refused.ConnectionID, refused.generation, api.TenantConnectionRenewQuietSec*time.Second, lease)
			if err != nil {
				return Grant{}, err
			}
			if claimed {
				w.renew(ctx, r, lease)
			}
			// Without a claim, look once more: another run may have it.
			tried = true
			continue
		}
		select {
		case <-ctx.Done():
			return Grant{}, ErrNotRenewed
		case <-time.After(250 * time.Millisecond):
		}
	}
}
