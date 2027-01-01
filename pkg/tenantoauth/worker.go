package tenantoauth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/tenantconnections"
)

// Store is what the worker needs of tenantconnections.Store.
type Store interface {
	ClaimExchange(ctx context.Context, lease time.Duration) (tenantconnections.Exchange, bool, error)
	FinishExchange(ctx context.Context, e tenantconnections.Exchange, tokens []byte, expiresAt *time.Time, refreshable bool, reason string) error
	ExpireSignIns(ctx context.Context) (abandoned, uncertain int, err error)
	LiveConnection(ctx context.Context, accountID, tenantID, provider string) (tenantconnections.Live, bool, error)
	ClaimRefreshOf(ctx context.Context, connectionID string, generation int64, quiet, lease time.Duration) (tenantconnections.Refresh, bool, error)
	ClaimRefresh(ctx context.Context, within, lease time.Duration) (tenantconnections.Refresh, bool, error)
	FinishRefresh(ctx context.Context, r tenantconnections.Refresh, tokens []byte, expiresAt *time.Time) error
	PostponeRefresh(ctx context.Context, r tenantconnections.Refresh, wait time.Duration) error
	EndRefresh(ctx context.Context, r tenantconnections.Refresh, reason string) error
	ExpireGrants(ctx context.Context) (int, error)
	ClaimRevocation(ctx context.Context) (tenantconnections.Revocation, bool, error)
	SharesGrant(ctx context.Context, connectionID, clientID string, providers []string) (bool, error)
	FinishRevocation(ctx context.Context, id string) error
	ExpireRevocations(ctx context.Context, keep time.Duration) (int, error)
}

// Why a sign-in or a refresh ended without a grant, as the seller reads it.
const (
	ReasonRejected  = "provider_rejected"
	ReasonScopes    = "scopes_not_granted"
	ReasonUncertain = "exchange_uncertain"
	// ReasonUnreachable means the code was never taken; signing in again is safe.
	ReasonUnreachable = "provider_unreachable"
	ReasonInternal    = "internal_error"
	// A refresh's own two: the provider ended the grant, or may have.
	ReasonGrantOver        = "grant_ended"
	ReasonRefreshUncertain = "refresh_uncertain"
)

// Worker exchanges the codes apid received, renews grants before they
// expire, and tells providers which are over. It runs in outboundd, the only
// daemon that opens a client secret or a token.
type Worker struct {
	Store      Store
	Identities []*agekey.Identity
	Recipients []*agekey.Recipient
	// HTTP reaches the providers; see NewClient.
	HTTP *http.Client
	Log  *slog.Logger
	// Interval between looks for a code; a second when zero.
	Interval time.Duration
}

// NewClient is an HTTP client that sends a code to the preset's host only.
func NewClient() *http.Client {
	return &http.Client{
		Timeout:       api.TenantConnectionExchangeTimeoutSec * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

// Run exchanges codes until ctx ends.
func (w *Worker) Run(ctx context.Context) {
	if w.Interval == 0 {
		w.Interval = time.Second
	}
	tick := time.NewTicker(w.Interval)
	defer tick.Stop()
	for n := 0; ; n++ {
		// A customer waits for a sign-in, so those come first.
		for ctx.Err() == nil && (w.Step(ctx) || w.RefreshStep(ctx) || w.RevokeStep(ctx)) {
		}
		if n%30 == 0 {
			w.expire(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// endingsInterval paces RunEndings, for which nobody waits.
const endingsInterval = 30 * time.Second

// RunEndings only ends things, for while connections are switched off: it
// revokes what was ended at the providers and deletes what ran out. It
// exchanges no code and renews no grant.
func (w *Worker) RunEndings(ctx context.Context) {
	tick := time.NewTicker(endingsInterval)
	defer tick.Stop()
	for {
		for ctx.Err() == nil && w.RevokeStep(ctx) {
		}
		w.expire(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (w *Worker) expire(ctx context.Context) {
	_, uncertain, err := w.Store.ExpireSignIns(ctx)
	if err != nil {
		w.Log.Error("tenant connections: expire sign-ins", "err", err)
	} else if uncertain > 0 {
		w.Log.Warn("tenant connections: exchanges ended without an answer", "count", uncertain)
	}
	if n, err := w.Store.ExpireGrants(ctx); err != nil {
		w.Log.Error("tenant connections: expire grants", "err", err)
	} else if n > 0 {
		w.Log.Info("tenant connections: grants expired", "count", n)
	}
	if n, err := w.Store.ExpireRevocations(ctx, api.TenantConnectionRevocationKeepSec*time.Second); err != nil {
		w.Log.Error("tenant connections: expire revocations", "err", err)
	} else if n > 0 {
		w.Log.Warn("tenant connections: tokens deleted that a provider did not revoke", "count", n)
	}
}

// Step exchanges one code and reports whether there was one.
func (w *Worker) Step(ctx context.Context) bool {
	lease := 2 * api.TenantConnectionExchangeTimeoutSec * time.Second
	e, ok, err := w.Store.ClaimExchange(ctx, lease)
	if err != nil {
		w.Log.Error("tenant connections: claim sign-in", "err", err)
	}
	if err != nil || !ok {
		return false
	}
	// The code is spent once it is sent, so stopping the daemon does not
	// stop recording the answer.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lease)
	defer cancel()
	tokens, sealed, reason := w.exchange(ctx, e)
	log := w.Log.With("connection_id", e.ConnectionID, "account_id", e.AccountID, "provider", e.Provider)
	switch err := w.Store.FinishExchange(ctx, e, sealed, tokens.ExpiresAt, tokens.Refresh != "", reason); {
	case errors.Is(err, tenantconnections.ErrLinkUsed):
		log.Warn("tenant connections: the sign-in was revoked during its exchange; the grant is dropped")
		w.drop(ctx, e.Provider, e.ConnectionID, tokens)
	case err != nil:
		log.Error("tenant connections: record sign-in", "err", err)
	default:
		log.Info("tenant connections: sign-in finished", "reason", reason)
	}
	return true
}

// exchange returns the grant and its sealed copy, or why there is none.
func (w *Worker) exchange(ctx context.Context, e tenantconnections.Exchange) (Tokens, []byte, string) {
	log := w.Log.With("connection_id", e.ConnectionID, "provider", e.Provider)
	p, secret, err := w.client(e.Provider, e.ClientSecretSealed)
	var code Code
	if err == nil {
		err = open(w.Identities, sealCode, e.CodeSealed, &code)
	}
	if err != nil {
		log.Error("tenant connections: prepare exchange", "err", err)
		return Tokens{}, nil, ReasonInternal
	}
	tokens, err := exchange(ctx, w.HTTP, p, e.ClientID, secret, code, e.Scopes)
	if err != nil {
		log.Warn("tenant connections: exchange failed", "err", err)
		switch {
		case errors.Is(err, errRejected):
			return Tokens{}, nil, ReasonRejected
		case errors.Is(err, errScopes):
			w.drop(ctx, e.Provider, e.ConnectionID, tokens)
			return Tokens{}, nil, ReasonScopes
		case errors.Is(err, errNotTaken):
			return Tokens{}, nil, ReasonUnreachable
		default:
			return Tokens{}, nil, ReasonUncertain
		}
	}
	tokens.ConnectionID = e.ConnectionID
	sealed, err := SealTokens(w.Recipients, tokens)
	if err != nil {
		log.Error("tenant connections: seal tokens", "err", err)
		w.drop(ctx, e.Provider, e.ConnectionID, tokens)
		return Tokens{}, nil, ReasonInternal
	}
	return tokens, sealed, ""
}

func (w *Worker) client(provider string, sealed []byte) (Provider, string, error) {
	p, ok := ByID(provider)
	if !ok {
		return Provider{}, "", errors.New("unknown provider " + provider)
	}
	if len(sealed) == 0 {
		return p, "", nil
	}
	secret, err := openBytes(w.Identities, sealClientSecret, sealed)
	return p, string(secret), err
}

// drop revokes a grant that nothing stores. It is tried once: there is no
// row to try it from again.
func (w *Worker) drop(ctx context.Context, provider, connectionID string, tokens Tokens) {
	p, ok := ByID(provider)
	if !ok || tokens.Access == "" {
		return
	}
	if _, err := w.end(ctx, p, connectionID, tokens); err != nil {
		w.Log.Warn("tenant connections: a dropped grant was not revoked", "provider", provider, "err", err)
	}
}

// end revokes a grant, unless that would also end another connection of the
// same customer. Then it reports kept: the tokens are deleted here only.
func (w *Worker) end(ctx context.Context, p Provider, connectionID string, tokens Tokens) (kept bool, err error) {
	if len(p.family) > 0 {
		if kept, err = w.Store.SharesGrant(ctx, connectionID, tokens.ClientID, p.family); err != nil || kept {
			return kept, err
		}
	}
	return false, revoke(ctx, w.HTTP, p, tokens)
}

// RefreshStep renews one grant that is about to expire and reports whether
// there was one.
func (w *Worker) RefreshStep(ctx context.Context) bool {
	lease := 2 * api.TenantConnectionExchangeTimeoutSec * time.Second
	r, ok, err := w.Store.ClaimRefresh(ctx, api.TenantConnectionRefreshAheadSec*time.Second, lease)
	if err != nil {
		w.Log.Error("tenant connections: claim refresh", "err", err)
	}
	if err != nil || !ok {
		return false
	}
	w.renew(ctx, r, lease)
	return true
}

// renew refreshes a claimed grant. The refresh token is spent once it is
// sent, so ctx's end does not stop recording the answer.
func (w *Worker) renew(ctx context.Context, r tenantconnections.Refresh, lease time.Duration) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lease)
	defer cancel()
	log := w.Log.With("connection_id", r.ConnectionID, "account_id", r.AccountID, "provider", r.Provider)
	if err := w.refresh(ctx, r, log); errors.Is(err, tenantconnections.ErrLinkUsed) {
		log.Info("tenant connections: the grant was revoked during its refresh")
	} else if err != nil {
		log.Error("tenant connections: record refresh", "err", err)
	}
}

func (w *Worker) refresh(ctx context.Context, r tenantconnections.Refresh, log *slog.Logger) error {
	wait := api.TenantConnectionRefreshWaitSec * time.Second
	p, secret, err := w.client(r.Provider, r.ClientSecretSealed)
	var old Tokens
	if err == nil {
		old, err = OpenTokens(w.Identities, r.ConnectionID, r.TokensSealed)
	}
	if err != nil {
		// A key this unit lacks may come back; the grant is still good.
		log.Error("tenant connections: prepare refresh", "err", err)
		return w.Store.PostponeRefresh(ctx, r, wait)
	}
	tokens, err := refresh(ctx, w.HTTP, p, r.ClientID, secret, old, r.Scopes)
	switch {
	case errors.Is(err, errGrantOver):
		log.Info("tenant connections: the provider ended the grant")
		return w.Store.EndRefresh(ctx, r, ReasonGrantOver)
	case errors.Is(err, errRejected), errors.Is(err, errNotTaken):
		// A wrong client secret answers this for every customer of the
		// seller. It says nothing about their grants.
		log.Warn("tenant connections: refresh refused; it will be tried again", "err", err)
		return w.Store.PostponeRefresh(ctx, r, wait)
	case errors.Is(err, errScopes):
		log.Warn("tenant connections: the grant lost a scope")
		w.drop(ctx, r.Provider, r.ConnectionID, tokens)
		return w.Store.EndRefresh(ctx, r, ReasonScopes)
	case err != nil:
		log.Warn("tenant connections: refresh outcome unknown", "err", err)
		return w.Store.EndRefresh(ctx, r, ReasonRefreshUncertain)
	}
	tokens.ConnectionID = r.ConnectionID
	sealed, err := SealTokens(w.Recipients, tokens)
	if err != nil {
		log.Error("tenant connections: seal refreshed tokens", "err", err)
		w.drop(ctx, r.Provider, r.ConnectionID, tokens)
		return w.Store.EndRefresh(ctx, r, ReasonInternal)
	}
	if err = w.Store.FinishRefresh(ctx, r, sealed, tokens.ExpiresAt); errors.Is(err, tenantconnections.ErrLinkUsed) {
		w.drop(ctx, r.Provider, r.ConnectionID, tokens)
	}
	return err
}

// RevokeStep ends one grant at its provider and reports whether there was
// one due.
func (w *Worker) RevokeStep(ctx context.Context) bool {
	r, ok, err := w.Store.ClaimRevocation(ctx)
	if err != nil {
		w.Log.Error("tenant connections: claim revocation", "err", err)
	}
	if err != nil || !ok {
		return false
	}
	log := w.Log.With("connection_id", r.ConnectionID, "account_id", r.AccountID, "provider", r.Provider)
	p, known := ByID(r.Provider)
	tokens, err := OpenTokens(w.Identities, r.ConnectionID, r.TokensSealed)
	if err == nil && !known {
		err = errors.New("unknown provider")
	}
	kept := false
	if err == nil {
		kept, err = w.end(ctx, p, r.ConnectionID, tokens)
	}
	if err != nil {
		log.Warn("tenant connections: revoke at the provider; it will be tried again", "err", err)
		return true
	}
	if err := w.Store.FinishRevocation(ctx, r.ID); err != nil {
		log.Error("tenant connections: record revocation", "err", err)
	}
	log.Info("tenant connections: grant over", "kept_at_provider_for_another_connection", kept)
	return true
}
