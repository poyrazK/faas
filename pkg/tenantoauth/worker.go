package tenantoauth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"filippo.io/age"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/tenantconnections"
)

// Store is what the worker needs of tenantconnections.Store.
type Store interface {
	ClaimExchange(ctx context.Context, lease time.Duration) (tenantconnections.Exchange, bool, error)
	FinishExchange(ctx context.Context, e tenantconnections.Exchange, tokens []byte, expiresAt *time.Time, reason string) error
	ExpireSignIns(ctx context.Context) (abandoned, uncertain int, err error)
}

// Why a sign-in ended without a grant, as the seller reads it.
const (
	ReasonRejected  = "provider_rejected"
	ReasonScopes    = "scopes_not_granted"
	ReasonUncertain = "exchange_uncertain"
	ReasonInternal  = "internal_error"
)

// Worker exchanges the codes apid received. It runs in outboundd, the only
// daemon that opens a client secret or a token.
type Worker struct {
	Store      Store
	Identities []*age.X25519Identity
	Recipients []*age.X25519Recipient
	// HTTP reaches the providers; NewClient's when nil.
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
	if w.HTTP == nil {
		w.HTTP = NewClient()
	}
	tick := time.NewTicker(w.Interval)
	defer tick.Stop()
	for n := 0; ; n++ {
		for ctx.Err() == nil && w.Step(ctx) {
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

func (w *Worker) expire(ctx context.Context) {
	_, uncertain, err := w.Store.ExpireSignIns(ctx)
	if err != nil {
		w.Log.Error("tenant connections: expire sign-ins", "err", err)
	} else if uncertain > 0 {
		w.Log.Warn("tenant connections: exchanges ended without an answer", "count", uncertain)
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
	sealed, expiresAt, reason := w.exchange(ctx, e)
	log := w.Log.With("connection_id", e.ConnectionID, "account_id", e.AccountID, "provider", e.Provider)
	switch err := w.Store.FinishExchange(ctx, e, sealed, expiresAt, reason); {
	case errors.Is(err, tenantconnections.ErrLinkUsed):
		log.Warn("tenant connections: the sign-in was revoked during its exchange; the grant is dropped")
	case err != nil:
		log.Error("tenant connections: record sign-in", "err", err)
	default:
		log.Info("tenant connections: sign-in finished", "reason", reason)
	}
	return true
}

func (w *Worker) exchange(ctx context.Context, e tenantconnections.Exchange) (sealed []byte, expiresAt *time.Time, reason string) {
	log := w.Log.With("connection_id", e.ConnectionID, "provider", e.Provider)
	p, ok := ByID(e.Provider)
	if !ok {
		log.Error("tenant connections: unknown provider")
		return nil, nil, ReasonInternal
	}
	var code Code
	if err := open(w.Identities, sealCode, e.CodeSealed, &code); err != nil {
		log.Error("tenant connections: open code", "err", err)
		return nil, nil, ReasonInternal
	}
	var secret []byte
	if len(e.ClientSecretSealed) > 0 {
		var err error
		if secret, err = openBytes(w.Identities, sealClientSecret, e.ClientSecretSealed); err != nil {
			log.Error("tenant connections: open client secret", "err", err)
			return nil, nil, ReasonInternal
		}
		defer clear(secret)
	}
	tokens, err := exchange(ctx, w.HTTP, p, e.ClientID, string(secret), code, e.Scopes)
	if err != nil {
		log.Warn("tenant connections: exchange failed", "err", err)
		switch {
		case errors.Is(err, errRejected):
			return nil, nil, ReasonRejected
		case errors.Is(err, errScopes):
			return nil, nil, ReasonScopes
		default:
			return nil, nil, ReasonUncertain
		}
	}
	tokens.ConnectionID = e.ConnectionID
	if sealed, err = SealTokens(w.Recipients, tokens); err != nil {
		log.Error("tenant connections: seal tokens", "err", err)
		return nil, nil, ReasonInternal
	}
	return sealed, tokens.ExpiresAt, ""
}
