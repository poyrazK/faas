// adr: 20261218082208
package apidserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	gosync "sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretgroups"
	"github.com/onebox-faas/faas/pkg/apid/secretsync"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/middleware"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/secretimport"
	core "github.com/onebox-faas/faas/pkg/secretsync"
	"github.com/onebox-faas/faas/pkg/secretsync/opsdk"
	"github.com/onebox-faas/faas/pkg/state"
)

// runtimeConfigSecretSyncInterval is the hot-config run interval in seconds
// (ADR-20261218082208 §8), clamped to the floor and ceiling in pkg/api.
const runtimeConfigSecretSyncInterval = "secret_sync_interval_seconds"

// secretSyncTick is how often the loop looks for due syncs.
const secretSyncTick = time.Minute

// secretSyncHost adapts *server to secretsync.Host. It reads server fields
// at call time, so tests that swap s.store behave as for other surfaces.
type secretSyncHost struct{ s *server }

var _ secretsync.Host = secretSyncHost{}

func (h secretSyncHost) Store() secretsync.Store {
	store, _ := h.s.store.(secretsync.Store)
	return store
}

func (h secretSyncHost) Log() *slog.Logger { return h.s.log }

func (h secretSyncHost) Audit(ctx context.Context, kind string, accountID *string, data map[string]any) {
	h.s.audit.Emit(ctx, kind, accountID, data)
}

func (h secretSyncHost) LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool) {
	return h.s.loadApp(w, r, acct, slug)
}

func (h secretSyncHost) AppScope(ctx context.Context, app state.App, scope string) (string, *api.Problem) {
	if scope == "" {
		scope = defaultEnvScope
	}
	if prob := api.ValidateScope(scope); prob != nil {
		return "", prob
	}
	return h.s.appValueScope(ctx, app, scope)
}

func (h secretSyncHost) ConfigProblem(ctx context.Context, app state.App, scope string) *api.Problem {
	return protectedEnvironmentConfigProblem(ctx, h.s.store, app.AccountID, app.ProjectID, scope)
}

// SealToken seals a provider token as an account value whose namespace binds
// the owning account (ADR 20261022111812).
func (h secretSyncHost) SealToken(ownerID, token string) ([]byte, error) {
	return sealSyncValue(api.SecretSyncTokenNamespacePrefix+ownerID, token, api.SecretSyncTokenMaxBytes, "token")
}

func (h secretSyncHost) OpenToken(ownerID string, sealed []byte) (string, error) {
	return openSyncValue(api.SecretSyncTokenNamespacePrefix+ownerID, sealed, "token")
}

func (h secretSyncHost) SealWebhookSecret(ownerID, secret string) ([]byte, error) {
	return sealSyncValue(api.SecretSyncWebhookSecretNamespacePrefix+ownerID, secret, api.SecretSyncWebhookSecretMaxBytes, "webhook secret")
}

func (h secretSyncHost) OpenWebhookSecret(ownerID string, sealed []byte) (string, error) {
	return openSyncValue(api.SecretSyncWebhookSecretNamespacePrefix+ownerID, sealed, "webhook secret")
}

// WebhookURL is the sync's public webhook on the API host, like inbound
// webhook URLs.
func (h secretSyncHost) WebhookURL(syncID string) string {
	domain := strings.TrimPrefix(strings.TrimSpace(h.s.platformHost()), ".")
	return "https://api." + domain + "/v1/secret-syncs/" + syncID + "/webhook"
}

// sealSyncValue seals one sync credential as an account value whose
// namespace binds the owning account (ADR 20261022111812).
func sealSyncValue(namespace, value string, maxBytes int, noun string) ([]byte, error) {
	recipients, err := accountRecipients(hostSecretRecipient())
	if err != nil {
		return nil, errors.New("secret sync " + noun + " sealing unavailable")
	}
	return secretbox.SealBytesTo(recipients, namespace, []byte(value), maxBytes)
}

// openSyncValue opens a sealed sync credential, refusing one sealed under
// another namespace (another owner, or the other credential kind).
func openSyncValue(namespace string, sealed []byte, noun string) (string, error) {
	identities := accountIdentities()
	if len(identities) == 0 {
		return "", errors.New("secret sync " + noun + " unsealing unavailable")
	}
	got, data, err := secretbox.OpenBytesMulti(identities, sealed)
	if err != nil || got != namespace || len(data) == 0 {
		return "", errors.New("secret sync " + noun + " unavailable")
	}
	return string(data), nil
}

func (h secretSyncHost) Fetch(ctx context.Context, provider, source, token string) ([]secretimport.Pair, error) {
	switch provider {
	case state.SecretSyncProviderDoppler:
		return core.NewDoppler(nil).Fetch(ctx, token, source)
	case state.SecretSyncProviderOnePasswd:
		return core.OnePassword{Open: opsdk.Open}.Fetch(ctx, token, source)
	}
	return nil, &core.FetchError{Code: core.CodeSourceInvalid, Err: fmt.Errorf("provider %q is not offered", provider)}
}

func (h secretSyncHost) DigestKey() []byte { return hostHMACKeyBytes() }

func (h secretSyncHost) Fingerprint(_, value string) string {
	key := hostHMACKeyBytes()
	if len(key) == 0 || value == "" {
		return ""
	}
	fp, err := secretbox.ValueFingerprint([]byte(value), key)
	if err != nil {
		return ""
	}
	return fp
}

func (h secretSyncHost) AppSecrets(ctx context.Context, app state.App, scope string) ([]secretsync.AppSecret, error) {
	rows, err := h.s.store.ListAppSecretsInScope(ctx, app.AccountID, app.ID, scope)
	if err != nil {
		return nil, err
	}
	out := make([]secretsync.AppSecret, 0, len(rows))
	for _, row := range rows {
		out = append(out, secretsync.AppSecret{Key: row.Key, Fingerprint: row.ValueHash})
	}
	return out, nil
}

func (h secretSyncHost) CountAppSecrets(ctx context.Context, app state.App) (int, error) {
	return h.s.store.CountAppSecrets(ctx, app.AccountID, app.ID)
}

// ApplyApp writes one run as one config revision through the same sealed
// write and revocation paths as `secrets set` and `secrets unset`. A removed
// key's history is kept (ADR §3), so nothing is purged.
func (h secretSyncHost) ApplyApp(ctx context.Context, c secretsync.AppChange) error {
	s := h.s
	limits := api.MustLimitsFor(c.Owner.Plan)
	var change *configChange
	if store, ok := s.store.(state.ConfigRevisionStore); ok {
		change = s.beginConfigChangeAs(ctx, store, c.Owner, c.App, c.Scope, c.Actor, false, "")
	}
	for _, p := range c.Writes {
		if prob := s.sealAndPersist(ctx, c.Owner, c.App, c.Scope, p.Key, p.Value, "", limits); prob != nil {
			s.abandonConfigChange(ctx, change)
			return fmt.Errorf("write %s: %s", p.Key, prob.Detail)
		}
	}
	for _, key := range c.Removes {
		if err := h.revoke(ctx, c, key); err != nil {
			s.abandonConfigChange(ctx, change)
			return err
		}
	}
	s.finishConfigChange(ctx, change, state.ConfigSourceSecretSet, "", len(c.Removes) > 0)
	if len(c.Writes) == 0 {
		return nil
	}
	invalidated, err := s.invalidateAppSnapshots(ctx, c.App.ID)
	if err != nil {
		s.audit.Emit(ctx, "secret.snapshot_invalidation_failed", &c.Owner.ID, map[string]any{
			"app_id": c.App.ID, "scope": c.Scope, "operation": "sync", "actor": c.Actor})
		return fmt.Errorf("invalidate snapshots: %w", err)
	}
	for _, p := range c.Writes {
		s.log.Info("secret set", "app", logsanitize.Field(c.App.Slug), "key", logsanitize.Field(p.Key), "scope", logsanitize.Field(c.Scope), "actor", c.Actor)
		s.audit.Emit(ctx, "secret.set", &c.Owner.ID, map[string]any{"app_id": c.App.ID, "name": p.Key, "scope": c.Scope,
			"actor": c.Actor, "snapshots_invalidated": invalidated})
		s.notifyRuntimeConfigChange(ctx, db.NotifySecretRotated, c.Owner, c.App, "set", c.Scope, p.Key)
	}
	return nil
}

// revoke removes one owned key like `secrets unset`. A key already gone is
// not an error: the sync only stops owning it.
func (h secretSyncHost) revoke(ctx context.Context, c secretsync.AppChange, key string) error {
	s := h.s
	previewRemoval, removesPreviewCopy := s.pendingPRPreviewRemoval(ctx, c.App, c.Scope, key, true)
	revocation, err := s.store.DeleteAppSecretInScopeWithRevocation(ctx, c.Owner.ID, c.App.ID, c.Scope, key)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("remove %s: %w", key, err)
	}
	return s.afterSecretRevocation(ctx, c.Owner, c.App, c.Scope, key, revocation.ID, previewRemoval, removesPreviewCopy)
}

// RestartApp requests the scoped fresh restart `env set --restart` makes.
func (h secretSyncHost) RestartApp(ctx context.Context, owner state.Account, app state.App, scope string) error {
	s := h.s
	if prob := s.claimRestart(ctx, app.ID, true, scope); prob != nil {
		return errors.New(prob.Detail)
	}
	wakeID := s.newRestartWakeID(app.ID)
	if prob := s.queueRestart(ctx, app, wakeID, true, scope); prob != nil {
		return errors.New(prob.Detail)
	}
	s.auditRestart(ctx, owner, app, wakeID, true, scope)
	return nil
}

func (h secretSyncHost) Interval() time.Duration {
	seconds := h.s.runtimeInt(runtimeConfigSecretSyncInterval, api.SecretSyncIntervalDefaultSeconds)
	seconds = min(max(seconds, api.SecretSyncIntervalMinSeconds), api.SecretSyncIntervalMaxSeconds)
	return time.Duration(seconds) * time.Second
}

func (s *server) secretSyncService() secretsync.Service {
	host := secretSyncHost{s}
	return secretsync.Service{Host: host, Runner: secretsync.Runner{Host: host, Owner: secretSyncOwner()}}
}

// secretSyncResource names secret syncs in the shared owner check's problems.
var secretSyncResource = secretgroups.Resource{Noun: "secret syncs", OrgPath: "/v1/orgs/{organization}/secret-syncs",
	OwnershipCode: api.CodeSecretSyncOwnershipRequired}

// registerSecretSyncRoutes mounts /v1/secret-syncs (capability secret-sync).
func (s *server) registerSecretSyncRoutes(mux *http.ServeMux) {
	if _, ok := s.store.(secretsync.Store); !ok {
		return
	}
	svc := s.secretSyncService()
	// Owned like secret groups: the personal routes act for the caller's own
	// account, the organization routes for the organization's resource
	// account, with reads open to project readers and writes to members who
	// manage secret groups.
	access := func(h accountHandler) accountHandler {
		return accountHandler(secretgroups.AccessFor(secretSyncResource, s.store, loadOrgAuditFrom(s.audit),
			func(w http.ResponseWriter, r *http.Request, acct state.Account) { h(w, r, acct) }))
	}
	read := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(access(h))))
	}
	write := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(access(h))))
	}
	// Literal patterns: scripts/ci/speccompliance reads routes from the source.
	mux.HandleFunc("GET /v1/secret-syncs", read(svc.List))
	mux.HandleFunc("POST /v1/secret-syncs", write(svc.Create))
	mux.HandleFunc("GET /v1/secret-syncs/{id}", read(svc.Get))
	mux.HandleFunc("DELETE /v1/secret-syncs/{id}", write(svc.Delete))
	mux.HandleFunc("POST /v1/secret-syncs/{id}/run", write(svc.Run))
	mux.HandleFunc("PUT /v1/secret-syncs/{id}/token", write(svc.SetToken))
	mux.HandleFunc("POST /v1/secret-syncs/{id}/detach", write(svc.Detach))
	mux.HandleFunc("POST /v1/secret-syncs/{id}/webhook-secret", write(svc.RotateWebhook))
	mux.HandleFunc("GET /v1/orgs/{organization}/secret-syncs", read(svc.List))
	mux.HandleFunc("POST /v1/orgs/{organization}/secret-syncs", write(svc.Create))
	mux.HandleFunc("GET /v1/orgs/{organization}/secret-syncs/{id}", read(svc.Get))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/secret-syncs/{id}", write(svc.Delete))
	mux.HandleFunc("POST /v1/orgs/{organization}/secret-syncs/{id}/run", write(svc.Run))
	mux.HandleFunc("PUT /v1/orgs/{organization}/secret-syncs/{id}/token", write(svc.SetToken))
	mux.HandleFunc("POST /v1/orgs/{organization}/secret-syncs/{id}/detach", write(svc.Detach))
	mux.HandleFunc("POST /v1/orgs/{organization}/secret-syncs/{id}/webhook-secret", write(svc.RotateWebhook))
	// Unauthenticated: Doppler's change notification, signed with the sync's
	// webhook secret. Failed signatures count against a bucket per source IP
	// and sync: Doppler sends every customer's webhooks from shared IPs, so
	// one sync with a stale secret must only limit itself.
	mux.Handle("POST /v1/secret-syncs/{id}/webhook", middleware.AuthLimit(middleware.AuthLimitConfig{
		Log: s.log,
		ClientIPFn: func(r *http.Request) string {
			return middleware.RateLimitClientIP(r) + "|secret-sync:" + r.PathValue("id")
		},
		Window:        time.Minute,
		MaxFailures:   api.InboundWebhookFailuresPerIPPerMinute,
		CountStatuses: []int{http.StatusUnauthorized},
	})(http.HandlerFunc(svc.Webhook)))
}

// runSecretSyncLoop runs due syncs on this apid. Leases keep a sync on one
// apid at a time; with no syncs a tick is one indexed query.
func (s *server) runSecretSyncLoop(ctx context.Context) {
	if _, ok := s.store.(secretsync.Store); !ok {
		return
	}
	runner := s.secretSyncService().Runner
	tick := time.NewTicker(secretSyncTick)
	defer tick.Stop()
	for {
		if _, err := runner.Tick(ctx); err != nil && ctx.Err() == nil {
			s.log.Warn("secret sync: tick", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

// secretSyncOwner names this apid process's sync leases, once.
var secretSyncOwner = gosync.OnceValue(newSecretSyncOwner)

func newSecretSyncOwner() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "apid"
	}
	return secretsync.NewOwner(host)
}

// secretSyncedKeyProblem refuses a hand edit of a key a sync owns in the
// app scope (ADR-20261218082208 §4): 409 secret_key_synced naming the sync,
// or nil when no sync owns it or the store keeps no syncs.
func (s *server) secretSyncedKeyProblem(ctx context.Context, app state.App, scope, key string) *api.Problem {
	return s.secretSyncedTargetProblem(ctx, state.SecretSyncAppTarget(app.ID, scope), key)
}

// secretSyncedTargetProblem is secretSyncedKeyProblem for any sync target
// (state.SecretSync.Target).
func (s *server) secretSyncedTargetProblem(ctx context.Context, target, key string) *api.Problem {
	store, ok := s.store.(state.SecretSyncStore)
	if !ok {
		return nil
	}
	owners, err := store.SecretSyncKeyOwners(ctx, target)
	if err != nil {
		s.log.Error("secret sync: read synced keys", "target", logsanitize.Field(target), "err", err)
		return api.ErrCapacity("could not read secret syncs")
	}
	for _, o := range owners {
		if o.Key == key {
			return api.ErrSecretKeySynced(key, o.SyncID, o.Source)
		}
	}
	return nil
}

// secretSyncedKeys maps an app scope's synced keys to their sync's source,
// for env list's synced_by; nil when none or unreadable.
func (s *server) secretSyncedKeys(ctx context.Context, app state.App, scope string) map[string]string {
	return s.secretSyncedTargetKeys(ctx, state.SecretSyncAppTarget(app.ID, scope))
}

// secretSyncedKeysByScope is secretSyncedKeys for every scope in rows, by
// scope, for the all-scopes env list.
func (s *server) secretSyncedKeysByScope(ctx context.Context, app state.App, rows []state.AppSecret) map[string]map[string]string {
	out := map[string]map[string]string{}
	for _, row := range rows {
		if _, seen := out[row.Scope]; !seen {
			out[row.Scope] = s.secretSyncedKeys(ctx, app, row.Scope)
		}
	}
	return out
}

// secretSyncedTargetKeys maps a sync target's keys to their sync's source;
// nil when none or unreadable.
func (s *server) secretSyncedTargetKeys(ctx context.Context, target string) map[string]string {
	store, ok := s.store.(state.SecretSyncStore)
	if !ok {
		return nil
	}
	owners, err := store.SecretSyncKeyOwners(ctx, target)
	if err != nil || len(owners) == 0 {
		return nil
	}
	out := make(map[string]string, len(owners))
	for _, o := range owners {
		out[o.Key] = o.Source
	}
	return out
}
