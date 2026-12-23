package gateway

import (
	"context"
	"crypto/subtle"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/lruutil"
)

// ConsumerKeyCredentialColumn is the column consumer-key hashes live in,
// as apid's MatchCredential names it (state.CredentialColumnConsumerKey).
const ConsumerKeyCredentialColumn = "consumer_keys.hashed_secret"

// ConsumerAuthStore is the small state.Store slice needed by the public edge.
// The gateway owns the request policy; cmd/gatewayd-internal adapts the
// concrete state.Store so this package does not depend on sqlc/state types.
type ConsumerAuthStore interface {
	ConsumerKeyByAppAndPrefix(ctx context.Context, accountID, appID, prefix string) (ConsumerAuthKey, error)
	GetAPIConsumerByID(ctx context.Context, accountID, consumerID string) (ConsumerAuthConsumer, error)
	TouchConsumerKeyLastUsed(ctx context.Context, keyID string) error
}

// ConsumerAuthEnvironmentStore resolves a key for a request to one
// environment's host: a stage that holds consumers of its own answers with
// its keys only, and one with none with production's (ADR-20261104120000
// amendment 2026-11-22).
type ConsumerAuthEnvironmentStore interface {
	ConsumerKeyForEnvironment(ctx context.Context, accountID, appID, environmentID, prefix string) (ConsumerAuthKey, error)
}

// ConsumerAuthKey is the read-only key shape required by the gateway. Hash is
// the SHA-256 of the complete plaintext credential; the plaintext never enters
// this type or the request context.
type ConsumerAuthKey struct {
	ID         string
	AccountID  string
	AppID      string
	ConsumerID string
	Prefix     string
	Hash       []byte
	Scopes     []string
	ExpiresAt  *time.Time
	RevokedAt  *time.Time
	// EnvironmentID is the stage the key's consumer belongs to; empty for
	// production (ADR-20261104120000 amendment 2026-11-22).
	EnvironmentID string
	// MemberID is the team member the key's usage is attributed to
	// (ADR-20261209184216 §3); empty for a consumer without a team.
	MemberID string
}

// Active reports whether a key is eligible for authentication at now. The
// lookup deliberately returns revoked/expired rows so the caller can retain a
// single, non-enumerating inactive-key response.
func (k ConsumerAuthKey) Active(now time.Time) bool {
	if k.RevokedAt != nil {
		return false
	}
	return k.ExpiresAt == nil || k.ExpiresAt.After(now)
}

// ConsumerAuthConsumer is the stable customer identity associated with a key.
type ConsumerAuthConsumer struct {
	ID               string
	AccountID        string
	AppID            string
	PlatformTenantID string
	ExternalRef      string
	Status           string
	RevokedAt        *time.Time
}

func (c ConsumerAuthConsumer) Active() bool {
	return c.Status == "active" && c.RevokedAt == nil
}

// ErrConsumerAuthNotFound is the adapter-level equivalent of state.ErrNotFound.
// It intentionally collapses unknown app/account/key combinations to the same
// customer-facing 401 so a foreign prefix cannot be used as an existence oracle.
var ErrConsumerAuthNotFound = errors.New("gateway: consumer authentication record not found")

// consumerKeyDebounce is the window within which a repeat request for the
// same consumer key skips the last_used_at write.
const consumerKeyDebounce = time.Minute

// consumerKeyTouchCacheEntries caps the debouncer's memory.
//
// The map is keyed by consumer key ID and previously had no eviction of any
// kind: one entry was added per distinct key that ever authenticated, and
// nothing ever removed it. On a long-lived gateway process the set of keys
// seen only grows — including keys that have since been revoked or whose app
// was deleted — so the map was an unbounded, unreclaimable allocation on a
// daemon designed to run for weeks.
//
// 16k entries is far above any realistic working set of keys active inside a
// one-minute window, and bounds the structure at a few MB. The only cost of
// an eviction is one extra TouchConsumerKeyLastUsed write, which is
// observational and already tolerated to fail.
const consumerKeyTouchCacheEntries = 16384

// consumerKeyToucher is a process-local 60-second debouncer for last_used_at.
// Touching is observational only and never participates in the authorization
// decision, so a failed asynchronous write must not fail an otherwise valid
// request.
//
// Backed by a capped LRU rather than a bare map: see
// consumerKeyTouchCacheEntries. Eviction degrades the debounce, never
// correctness.
type consumerKeyToucher struct {
	last *lruutil.LRU[string, time.Time]
}

func newConsumerKeyToucher() *consumerKeyToucher {
	return &consumerKeyToucher{last: lruutil.New[string, time.Time](consumerKeyTouchCacheEntries)}
}

func (t *consumerKeyToucher) touch(store ConsumerAuthStore, keyID string) {
	if t == nil || t.last == nil || store == nil || keyID == "" {
		return
	}
	now := time.Now()
	if last, seen := t.last.Get(keyID); seen && now.Sub(last) < consumerKeyDebounce {
		return
	}
	t.last.Put(keyID, now)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = store.TouchConsumerKeyLastUsed(ctx, keyID)
	}()
}

// enforceConsumerAuth applies ADR-120's app-level consumer-key matrix. It
// returns true when the request may continue and false after writing the
// customer-facing problem response. Optional mode reserves only the
// unambiguous `Bearer ck_...` consumer-key shape; application-owned Basic,
// Token, and other Authorization schemes pass through unchanged.
func (h *Handler) enforceConsumerAuth(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) bool {
	if h.authorizedDeploymentSmoke(r, app) {
		return true
	}
	mode := app.ConsumerAuthMode
	if mode == "" {
		// An empty mode is the zero value used by legacy/fake App rows
		// that predate apps.consumer_auth_mode. Keep those rows entirely
		// unchanged: their Authorization header may carry an operator
		// API key (fp_live_…) for require_authn/public_auth rather than a
		// customer consumer key. Durable app rows always hydrate the
		// column (defaulting to "optional"), so explicit optional mode
		// still enforces the ADR-120 present-credential matrix.
		return true
	}
	if mode != api.ConsumerAuthModeOptional && mode != api.ConsumerAuthModeRequired {
		if h.log != nil {
			h.log.Warn("gateway: unknown consumer auth mode; failing closed", "app_id", app.ID, "mode", mode)
		}
		return h.consumerAuthUnavailable(w, r, rec, app)
	}

	raw := r.Header.Get("Authorization")
	if strings.TrimSpace(raw) == "" {
		// A browser never sends credentials on a CORS preflight, so
		// required mode would refuse every cross-origin call before the
		// edge CORS rule or the app could answer it (Hunt 34 H34-36). The
		// preflight carries no consumer and the real request is still
		// checked.
		if mode == api.ConsumerAuthModeOptional || (!app.IsAPISandbox && isCORSPreflight(r)) {
			return true
		}
		api.WriteProblem(w, api.ErrConsumerKeyRequired())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}

	token := bearerTokenFromHeader(raw)
	if token == "" || !strings.HasPrefix(token, api.ConsumerKeyPrefix) {
		if mode == api.ConsumerAuthModeOptional {
			return true
		}
		api.WriteProblem(w, api.ErrConsumerKeyInvalid())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if !api.ValidConsumerKeyFormat(token) {
		api.WriteProblem(w, api.ErrConsumerKeyInvalid())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if h.consumerAuthStore == nil || app.AccountID == "" || app.ID == "" {
		return h.consumerAuthUnavailable(w, r, rec, app)
	}

	// A forged key with a fresh prefix reaches the store every time, so a
	// source past its failed-lookup budget is refused before the lookup.
	source := keyLookupSource(r)
	if !h.keyLookups.allow(source) {
		rec.status = http.StatusTooManyRequests
		writeKeyLookupThrottled(w)
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	prefix := consumerKeyPrefixFromPlaintext(token)
	keyAppID := app.ID
	key, err := h.lookupConsumerKey(r.Context(), app, prefix)
	if errors.Is(err, ErrConsumerAuthNotFound) && app.IsPreview && !app.IsAPISandbox && app.ProductionAppID != "" {
		// A preview keeps its production app's consumer-auth gate, so it
		// accepts that app's consumers' keys; without them a required-mode
		// preview refused every request (ADR-20261105090226).
		keyAppID = app.ProductionAppID
		key, err = h.consumerAuthStore.ConsumerKeyByAppAndPrefix(r.Context(), app.AccountID, keyAppID, prefix)
	}
	if err != nil {
		if !errors.Is(err, ErrConsumerAuthNotFound) {
			if h.log != nil {
				h.log.Warn("gateway: consumer key lookup failed", "app_id", app.ID, "err", err)
			}
			return h.consumerAuthUnavailable(w, r, rec, app)
		}
		h.keyLookups.fail(source)
		api.WriteProblem(w, api.ErrConsumerKeyInvalid())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}

	// Active is checked before the hash comparison by contract. This preserves
	// the passive store lookup and gives revoked/expired rows one stable outcome.
	if !key.Active(time.Now()) {
		api.WriteProblem(w, api.ErrConsumerKeyInactive())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	expectedHash := api.HashConsumerKey(token)
	matched := subtle.ConstantTimeCompare(key.Hash, expectedHash) == 1
	if h.credentialMatcher != nil {
		// The stored hash is keyed by a secret only apid holds (ADR
		// 20261029202403); apid answers whether the token matches it.
		var err error
		if matched, err = h.credentialMatcher.Match(r.Context(), ConsumerKeyCredentialColumn, key.Hash, expectedHash); err != nil {
			if h.log != nil {
				h.log.Warn("gateway: consumer key match failed", "app_id", app.ID, "err", err)
			}
			return h.consumerAuthUnavailable(w, r, rec, app)
		}
	}
	if !matched || key.AccountID != app.AccountID || key.AppID != keyAppID || key.Prefix != prefix || key.ConsumerID == "" {
		h.keyLookups.fail(source)
		api.WriteProblem(w, api.ErrConsumerKeyInvalid())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}

	consumer, err := h.consumerAuthStore.GetAPIConsumerByID(r.Context(), app.AccountID, key.ConsumerID)
	if err != nil {
		if !errors.Is(err, ErrConsumerAuthNotFound) {
			if h.log != nil {
				h.log.Warn("gateway: consumer identity lookup failed", "app_id", app.ID, "err", err)
			}
			return h.consumerAuthUnavailable(w, r, rec, app)
		}
		api.WriteProblem(w, api.ErrConsumerKeyInvalid())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if !consumer.Active() {
		api.WriteProblem(w, api.ErrConsumerKeyInactive())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if consumer.ID != key.ConsumerID || consumer.AccountID != app.AccountID || consumer.AppID != keyAppID {
		api.WriteProblem(w, api.ErrConsumerKeyInvalid())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if app.RoutedSurfaceID != "" && app.PlatformTenantID != "" && consumer.PlatformTenantID != app.PlatformTenantID {
		api.WriteProblem(w, api.ErrConsumerKeyInvalid())
		rec.status = http.StatusUnauthorized
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	// MCP scopes (ADR-20261122194324) reach only a consumer-key MCP server's
	// endpoint, whose policy then checks them.
	mcpScoped := len(api.ConsumerKeyMCPScopes(key.Scopes)) > 0 && h.mcpConsumerKeyEndpoint(r, app)
	if !mcpScoped && !consumerScopeAllows(key.Scopes, r.Method) {
		api.WriteProblem(w, api.ErrConsumerScopeMissing(r.Method))
		rec.status = http.StatusForbidden
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}

	if (app.APISandboxPartner || app.APISandboxRun) && !h.enforceIsolatedSandboxKey(w, r, rec, app, consumer, key) {
		return false
	}

	authenticated := authenticatedFrom(r.Context())
	authenticated.ConsumerID = consumer.ID
	authenticated.ConsumerKeyID = key.ID
	authenticated.ConsumerMemberID = key.MemberID
	authenticated.ProductionConsumer = keyAppID != app.ID
	authenticated.PlatformTenantID = consumer.PlatformTenantID
	authenticated.StageConsumer = key.EnvironmentID != ""
	ctx := authmw.WithConsumer(r.Context(), authmw.ConsumerIdentity{
		ID:     consumer.ID,
		AppID:  keyAppID,
		KeyID:  key.ID,
		Scopes: key.Scopes,
	})
	ctx = withAuthenticated(ctx, authenticated)
	*r = *r.WithContext(ctx)
	if h.consumerKeyTouches == nil {
		h.consumerKeyTouches = newConsumerKeyToucher()
	}
	h.consumerKeyTouches.touch(h.consumerAuthStore, key.ID) //nolint:contextcheck // last_used_at is best-effort and intentionally outlives the request context.
	return true
}

func (h *Handler) consumerAuthUnavailable(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App) bool {
	api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
		"Consumer authentication unavailable", "this app's consumer authentication is temporarily unavailable"))
	rec.status = http.StatusServiceUnavailable
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
	return false
}

func consumerKeyPrefixFromPlaintext(token string) string {
	body := strings.TrimPrefix(token, api.ConsumerKeyPrefix)
	if idx := strings.IndexByte(body, '_'); idx > 0 {
		return body[:idx]
	}
	return ""
}

// isCORSPreflight reports a browser CORS preflight: OPTIONS with an Origin
// and the method the page wants to send.
func isCORSPreflight(r *http.Request) bool {
	return r.Method == http.MethodOptions && r.Header.Get("Origin") != "" &&
		strings.TrimSpace(r.Header.Get("Access-Control-Request-Method")) != ""
}

// consumerScopeAllows maps a key's scopes to the request method. read covers
// the safe methods GET, HEAD and OPTIONS: HEAD is GET without a body (edge
// rules treat it the same way) and OPTIONS reads capabilities (Hunt 34
// H34-37, ADR-120 amendment 2026-11-12).
func consumerScopeAllows(scopes []string, method string) bool {
	readOnly := method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
	for _, scope := range scopes {
		switch scope {
		case "admin":
			return true
		case "read":
			if readOnly {
				return true
			}
		case "write":
			// write is the all-method app scope. The read scope is the
			// GET-only restriction.
			return true
		}
	}
	return false
}

// lookupConsumerKey reads the key for the request's environment: an
// environment URL or scoped domain asks for that environment's keys, every
// other host for production's.
func (h *Handler) lookupConsumerKey(ctx context.Context, app App, prefix string) (ConsumerAuthKey, error) {
	if app.PublicEnvironmentID != "" {
		if environments, ok := h.consumerAuthStore.(ConsumerAuthEnvironmentStore); ok {
			return environments.ConsumerKeyForEnvironment(ctx, app.AccountID, app.ID, app.PublicEnvironmentID, prefix)
		}
	}
	return h.consumerAuthStore.ConsumerKeyByAppAndPrefix(ctx, app.AccountID, app.ID, prefix)
}
