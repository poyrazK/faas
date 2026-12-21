// adr: 20261218082208

// Package secretsync is apid's ongoing secret sync from a provider
// (ADR-20261218082208): the /v1/secret-syncs routes and the loop that runs
// due syncs. It reads the provider with pkg/secretsync and writes the target
// through Host, which apidserver implements over its own sealed write paths,
// so apid stays the only writer of secret rows.
package secretsync

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/secretimport"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is what the package needs from state.
type Store interface {
	state.SecretSyncStore
	AccountByID(ctx context.Context, id string) (state.Account, error)
	AppByID(ctx context.Context, id string) (state.App, error)
	OrgByID(ctx context.Context, id string) (state.Org, error)
}

// AppSecret is one secret in the target scope: its key and the fingerprint
// of its value (app_secrets.value_hash).
type AppSecret struct {
	Key, Fingerprint string
}

// AppChange is one applied run on an app scope. Writes set a value (create,
// update or adopt); Removes revoke a key the sync owns. Actor is
// "sync:<id>", recorded on the config revision and the audit rows.
type AppChange struct {
	Owner   state.Account
	App     state.App
	Scope   string
	Actor   string
	Writes  []secretimport.Pair
	Removes []string
}

// SharedChange is one applied run on a project environment or secret group
// target. Writes and Removes are as in AppChange.
type SharedChange struct {
	Owner   state.Account
	Sync    state.SecretSync
	Actor   string
	Writes  []secretimport.Pair
	Removes []string
}

// SharedSecrets is a project environment's or secret group's keys, with the
// plan limit on its key count and a label for messages.
type SharedSecrets struct {
	Secrets []AppSecret
	Max     int
	Label   string
}

// Host is apidserver's side: request plumbing, sealing and the secret write
// path. Every method must keep values out of logs and errors.
type Host interface {
	Store() Store
	Log() *slog.Logger
	Audit(ctx context.Context, kind string, accountID *string, data map[string]any)

	// LoadApp resolves an app a request names and checks the caller may
	// write it, writing the problem itself when not.
	LoadApp(w http.ResponseWriter, r *http.Request, acct state.Account, slug string) (state.App, bool)
	// AppScope validates a scope for app ("" is the default scope).
	AppScope(ctx context.Context, app state.App, scope string) (string, *api.Problem)
	// ConfigProblem refuses a write to a protected environment's scope.
	ConfigProblem(ctx context.Context, app state.App, scope string) *api.Problem

	// SealToken seals a provider token as an account value bound to owner;
	// OpenToken opens it. Neither error carries the token.
	SealToken(ownerID, token string) ([]byte, error)
	OpenToken(ownerID string, sealed []byte) (string, error)
	// SealWebhookSecret and OpenWebhookSecret do the same for a sync's
	// webhook signing secret, under its own namespace.
	SealWebhookSecret(ownerID, secret string) ([]byte, error)
	OpenWebhookSecret(ownerID string, sealed []byte) (string, error)
	// WebhookURL is the public URL the provider calls for one sync.
	WebhookURL(syncID string) string
	// Fetch reads the source's pairs with token.
	Fetch(ctx context.Context, provider, source, token string) ([]secretimport.Pair, error)

	// DigestKey keys the stored run digest; Fingerprint is the value
	// fingerprint app_secrets.value_hash holds.
	DigestKey() []byte
	Fingerprint(key, value string) string

	// AppSecrets lists the target scope's secrets; CountAppSecrets counts
	// the app's secrets over every scope (SecretCountMax counts that).
	AppSecrets(ctx context.Context, app state.App, scope string) ([]AppSecret, error)
	CountAppSecrets(ctx context.Context, app state.App) (int, error)
	// ApplyApp writes one run as one config revision: seal and upsert the
	// writes, revoke the removes (history kept), invalidate snapshots once,
	// audit and notify. It stops at the first failure.
	ApplyApp(ctx context.Context, change AppChange) error
	// RestartApp requests the scoped fresh restart `env set --restart` does.
	RestartApp(ctx context.Context, owner state.Account, app state.App, scope string) error

	// ResolveShared resolves a project environment or secret group target a
	// create names, checks the caller may write it, and returns a sync with
	// the target fields set; it writes the problem itself when not.
	ResolveShared(w http.ResponseWriter, r *http.Request, acct state.Account, target api.SecretSyncTarget) (state.SecretSync, bool)
	// SharedSecrets lists a project environment's or secret group's keys.
	SharedSecrets(ctx context.Context, owner state.Account, sync state.SecretSync) (SharedSecrets, error)
	// ApplyShared seals and writes the writes and removes the removes, one
	// key at a time, auditing each as the target's own routes do.
	ApplyShared(ctx context.Context, change SharedChange) error
	// RestartShared restarts what reads the target: a group's linked apps;
	// a project environment's services read new values at their next boot.
	RestartShared(ctx context.Context, owner state.Account, sync state.SecretSync) error
	// SharedLabel names a project environment or secret group target for
	// the API (project/environment, or group).
	SharedLabel(ctx context.Context, sync state.SecretSync) api.SecretSyncTarget

	// Interval is the hot-config run interval, already clamped to
	// [SecretSyncIntervalMinSeconds, SecretSyncIntervalMaxSeconds].
	Interval() time.Duration
}
