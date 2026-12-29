package apidserver

// Who a browser or desktop run of a batch or schedule starts for
// (ADR-20261226110000 §3, ADR-20261215080439 amendment 10).

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

// runsAllowed reports whether an account still has the capability its runs of
// a kind need.
func (s *server) runsAllowed(capability string) func(state.Account) bool {
	return func(acct state.Account) bool {
		return s.capGate == nil || s.capGate.Enabled(capability, platformflags.Subject{AccountID: acct.ID, Plan: string(acct.Plan)})
	}
}

// browserRunCaller is ctx for a request by a stored key as it is now, so its
// budget, session caps and project limit hold for a run it asked for before.
func (s *server) browserRunCaller(ctx context.Context, keyAccountID, keyID string) (context.Context, error) {
	key, err := s.store.GetAPIKey(ctx, keyAccountID, keyID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, sandboxes.ErrBrowserRunKeyEnded
	}
	if err != nil {
		return nil, err
	}
	if !runsBrowsersLater(key, time.Now()) {
		return nil, sandboxes.ErrBrowserRunKeyEnded
	}
	actor, err := s.store.AccountByID(ctx, keyAccountID)
	if errors.Is(err, state.ErrNotFound) {
		return nil, sandboxes.ErrBrowserRunKeyEnded
	}
	if err != nil {
		return nil, err
	}
	if limiter, ok := optional.As[authmw.KeyProjectLimiter](s.store); ok {
		if key.ProjectIDs, key.ProjectLimited, err = limiter.APIKeyProjectLimit(ctx, key.ID); err != nil {
			return nil, err
		}
	}
	key.Hash = nil
	return authmw.WithPrincipal(ctx, actor, &key, nil), nil
}

// runsBrowsersLater reports whether key may still start a run at now.
func runsBrowsersLater(key state.APIKey, now time.Time) bool {
	live := key.Status == string(state.APIKeyStatusActive) || key.Status == string(state.APIKeyStatusGrace)
	return live && key.RevokedAt == nil && (key.ExpiresAt == nil || now.Before(*key.ExpiresAt)) &&
		slices.ContainsFunc(key.Scopes, func(scope string) bool { return slices.Contains(api.ScopesSandboxesWriteSurface, scope) })
}
