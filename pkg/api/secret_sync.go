// adr: 20261218082208

package api

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// SecretSyncTokenNamespacePrefix labels a secret sync's provider token
// sealed as an account value (ADR 20261022111812); the owning account's ID
// follows, so a token copied to another owner's sync does not open there.
const SecretSyncTokenNamespacePrefix = "secret-sync-token:"

// SecretSyncWebhookSecretNamespacePrefix labels a sync's provider webhook
// signing secret sealed as an account value, followed by the owner's ID.
const SecretSyncWebhookSecretNamespacePrefix = "secret-sync-webhook-secret:"

// SecretSyncWebhookSecretMaxBytes caps a webhook signing secret.
const SecretSyncWebhookSecretMaxBytes = 256

// SecretSyncTokenMaxBytes caps a provider token before sealing; a Doppler
// service token or 1Password service account token is far smaller.
const SecretSyncTokenMaxBytes = 4096

// SecretSync interval bounds (ADR-20261218082208 §8). The interval is hot
// config between the floor and the ceiling.
const (
	SecretSyncIntervalMinSeconds     = 300
	SecretSyncIntervalMaxSeconds     = 3600
	SecretSyncIntervalDefaultSeconds = 300
)

// Secret sync error codes. A sync's last_error_code values are the
// secretsync.Code* run codes; these are the API's own refusals.
const (
	// CodePlanLimitSecretSyncs is the 403 for a sync past SecretSyncCountMax.
	CodePlanLimitSecretSyncs = "plan_limit_secret_syncs"
	// CodeSecretSyncTokenRefused is the 400 for a token that reaches more
	// than one config (a Doppler personal or CLI token) or is malformed.
	CodeSecretSyncTokenRefused = "secret_sync_token_refused"
	// CodeSecretSyncSourceUnreadable is the 400 for a create or set-token
	// whose first read failed; the detail names the run code.
	CodeSecretSyncSourceUnreadable = "secret_sync_source_unreadable"
	// CodeSecretSyncRunInProgress is the 409 for a run while another holds
	// the sync's lease.
	CodeSecretSyncRunInProgress = "secret_sync_run_in_progress"
	// CodeSecretSyncKeyNotOwned is the 404 for a detach of a key the sync
	// does not own.
	CodeSecretSyncKeyNotOwned = "secret_sync_key_not_owned"
	// CodeSecretSyncKeyOwned is the 409 for a create whose source key is
	// already owned by another sync in the same target.
	CodeSecretSyncKeyOwned = "secret_sync_key_owned"
	// CodeSecretKeySynced is the 409 for a hand edit of a key a sync owns.
	CodeSecretKeySynced = "secret_key_synced"
	// CodeSecretSyncWebhookUnsupported is the 400 for a webhook secret on a
	// provider with no change webhook (1Password follows the schedule).
	CodeSecretSyncWebhookUnsupported = "secret_sync_webhook_unsupported"
	// CodeSecretSyncOwnershipRequired refuses organization syncs until the
	// organization owns its resources (billing adoption).
	CodeSecretSyncOwnershipRequired = "secret_sync_ownership_required"
)

// ErrSecretKeySynced is the 409 for a set, unset, rotate or undo of a key
// that a sync owns: the provider is the source of truth for it. The detail
// names the sync and its source; the fix names both ways out.
func ErrSecretKeySynced(key, syncID, source string) *Problem {
	return NewProblem(http.StatusConflict, CodeSecretKeySynced, "Key is synced from a provider",
		fmt.Sprintf("%s is synced from %s by sync %s; Gregale does not change it by hand.", key, source, syncID)).
		WithFix(fmt.Sprintf("Change the value in %s (the sync applies it on its next run, or now with `gregale env sync run %s`), or stop syncing the key with `gregale env sync detach %s --key %s`.", source, syncID, syncID, key)).
		WithDocs(docsBase + "/secrets#sync-from-a-provider")
}

// ErrPlanLimitSecretSyncs is the 403 for a new sync past the owner's plan
// limit, with the limit and the observed count.
func ErrPlanLimitSecretSyncs(l Limits, observed int) *Problem {
	detail := fmt.Sprintf("%s plan allows %d secret sync(s); this owner has %d.", l.Plan, l.SecretSyncCountMax, observed)
	if l.SecretSyncCountMax == 0 {
		detail = fmt.Sprintf("%s plan has no secret syncs; upgrade to Hobby or above, or import once with `gregale env import`.", l.Plan)
	}
	return NewProblem(http.StatusForbidden, CodePlanLimitSecretSyncs, "Secret sync limit reached", detail).
		WithLimit(int64(l.SecretSyncCountMax), int64(observed)).
		WithDocs(docsBase + "/secrets#sync-from-a-provider")
}

// Secret sync target kinds.
const (
	SecretSyncTargetApp                = "app"
	SecretSyncTargetProjectEnvironment = "project_environment"
	SecretSyncTargetSecretGroup        = "secret_group"
)

// SecretSyncTarget names where a sync writes: an app scope (app, scope), a
// project environment (project, environment) or a secret group (group).
type SecretSyncTarget struct {
	Kind        string `json:"kind"`
	App         string `json:"app,omitempty"`
	Scope       string `json:"scope,omitempty"`
	Project     string `json:"project,omitempty"`
	Environment string `json:"environment,omitempty"`
	Group       string `json:"group,omitempty"`
}

// Validate checks that the target names exactly the fields its kind uses.
func (t SecretSyncTarget) Validate() *Problem {
	switch t.Kind {
	case SecretSyncTargetApp:
		if t.App != "" && t.Project == "" && t.Environment == "" && t.Group == "" {
			return nil
		}
		return ErrValidation("an app target names target.app (and optionally target.scope) only")
	case SecretSyncTargetProjectEnvironment:
		if t.Project != "" && t.Environment != "" && t.App == "" && t.Scope == "" && t.Group == "" {
			return nil
		}
		return ErrValidation("a project_environment target names target.project and target.environment only")
	case SecretSyncTargetSecretGroup:
		if t.Group != "" && t.App == "" && t.Scope == "" && t.Project == "" && t.Environment == "" {
			return nil
		}
		return ErrValidation("a secret_group target names target.group only")
	}
	return ErrValidation("target.kind must be app, project_environment or secret_group")
}

// CreateSecretSyncRequest creates a sync. Token is the provider token; it
// is sealed at once and never returned.
type CreateSecretSyncRequest struct {
	Source          string           `json:"source"`
	Target          SecretSyncTarget `json:"target"`
	Token           string           `json:"token"`
	Only            []string         `json:"only,omitempty"`
	Prefix          string           `json:"prefix,omitempty"`
	Adopt           bool             `json:"adopt,omitempty"`
	RestartOnChange bool             `json:"restart_on_change,omitempty"`
	DryRun          bool             `json:"dry_run,omitempty"`
}

// SecretSyncSourceRef matches doppler:<project>/<config>. Doppler project and
// config slugs are lower-case letters, digits, dashes and underscores.
var secretSyncDopplerSource = regexp.MustCompile(`^doppler:[a-z0-9][a-z0-9_-]{0,63}/[a-z0-9][a-z0-9_-]{0,63}$`)

// secretSyncOnePasswordSource matches op://<vault>/<item>, each a vault or
// item ID or title without a slash, as `env import` reads it.
var secretSyncOnePasswordSource = regexp.MustCompile(`^op://[^/\s-][^/\x00-\x1f]{0,127}/[^/\s-][^/\x00-\x1f]{0,127}$`)

// ParseSecretSyncSource returns the provider of a source reference.
func ParseSecretSyncSource(source string) (string, *Problem) {
	switch {
	case secretSyncDopplerSource.MatchString(source):
		return "doppler", nil
	case secretSyncOnePasswordSource.MatchString(source):
		return "1password", nil
	}
	return "", ErrValidation("source must be doppler:<project>/<config> or op://<vault>/<item>")
}

// Validate checks the request shape. Key names in Only are checked after
// the prefix is applied, as import does.
func (r *CreateSecretSyncRequest) Validate() *Problem {
	if _, prob := ParseSecretSyncSource(r.Source); prob != nil {
		return prob
	}
	if prob := r.Target.Validate(); prob != nil {
		return prob
	}
	if r.RestartOnChange && r.Target.Kind == SecretSyncTargetProjectEnvironment {
		return ErrValidation("restart_on_change is not offered for project environments; their services read new values at their next deploy or restart")
	}
	if strings.TrimSpace(r.Token) == "" || len(r.Token) > SecretSyncTokenMaxBytes {
		return NewProblem(http.StatusBadRequest, CodeSecretSyncTokenRefused, "Provider token required",
			"send the provider token in token (the CLI reads it from stdin)")
	}
	if r.Prefix != "" {
		if prob := ValidateSecretKey(r.Prefix); prob != nil || len(r.Prefix) > 64 {
			return ErrValidation("prefix must start with a letter and hold only letters, digits and underscores (at most 64)")
		}
	}
	if len(r.Only) > 200 {
		return ErrValidation("only names at most 200 keys")
	}
	for _, k := range r.Only {
		if prob := ValidateSecretKey(k); prob != nil {
			return prob
		}
	}
	return nil
}

// SetSecretSyncTokenRequest replaces a sync's provider token.
type SetSecretSyncTokenRequest struct {
	Token string `json:"token"`
}

// RunSecretSyncRequest runs a sync now. ConfirmRemovals applies a run held
// as paused_large_removal once.
type RunSecretSyncRequest struct {
	ConfirmRemovals bool `json:"confirm_removals,omitempty"`
}

// DetachSecretSyncKeyRequest stops a sync from managing one key; the value
// stays as an ordinary secret.
type DetachSecretSyncKeyRequest struct {
	Key string `json:"key"`
}

// SecretSyncPlan is a run's plan, key names only.
type SecretSyncPlan struct {
	Create          []string `json:"create"`
	Update          []string `json:"update"`
	Adopt           []string `json:"adopt"`
	Remove          []string `json:"remove"`
	SkippedExisting []string `json:"skipped_existing"`
	SkippedInvalid  []string `json:"skipped_invalid"`
	SkippedEmpty    []string `json:"skipped_empty"`
	Duplicates      []string `json:"duplicates"`
	TooLarge        []string `json:"too_large"`
	LargeRemoval    bool     `json:"large_removal"`
}

// SecretSync is a sync as the API returns it. It never carries the token
// or a value.
type SecretSync struct {
	ID              string           `json:"id"`
	Provider        string           `json:"provider"`
	Source          string           `json:"source"`
	Target          SecretSyncTarget `json:"target"`
	Prefix          string           `json:"prefix,omitempty"`
	Only            []string         `json:"only"`
	RestartOnChange bool             `json:"restart_on_change"`
	IntervalSeconds int              `json:"interval_seconds"`
	Status          string           `json:"status"`
	LastErrorCode   string           `json:"last_error_code,omitempty"`
	LastChangedKeys []string         `json:"last_changed_keys"`
	LastRunAt       *time.Time       `json:"last_run_at,omitempty"`
	LastSuccessAt   *time.Time       `json:"last_success_at,omitempty"`
	FailingSince    *time.Time       `json:"failing_since,omitempty"`
	NextRunAt       time.Time        `json:"next_run_at"`
	Keys            []string         `json:"keys"`
	CreatedAt       time.Time        `json:"created_at"`
	// WebhookConfigured reports whether the sync has a webhook signing
	// secret; the secret itself is shown once, at create or rotate.
	WebhookConfigured bool `json:"webhook_configured"`
}

// SecretSyncResponse wraps one sync, and the plan of the run a create,
// dry run or run made.
type SecretSyncResponse struct {
	Sync   *SecretSync     `json:"sync,omitempty"`
	Plan   *SecretSyncPlan `json:"plan,omitempty"`
	DryRun bool            `json:"dry_run,omitempty"`
	// Webhook is the provider webhook to configure, returned once by a
	// create of a Doppler sync and by a webhook rotate.
	Webhook *SecretSyncWebhook `json:"webhook,omitempty"`
}

// SecretSyncWebhook is where the provider calls when the source changes and
// the secret it signs the call with (ADR-20261218082208 §2). A valid call
// only marks the sync due; its body is never trusted for values.
type SecretSyncWebhook struct {
	URL    string `json:"url"`
	Secret string `json:"secret"`
}

// SecretSyncsResponse lists an owner's syncs.
type SecretSyncsResponse struct {
	Syncs []SecretSync `json:"syncs"`
}

// SecretSyncsPath is the collection route of the caller's own secret syncs.
const SecretSyncsPath = "/v1/secret-syncs"

// SecretSyncsPathFor is the collection route of org's syncs, or the
// caller's own when org is empty.
func SecretSyncsPathFor(org string) string {
	if org == "" {
		return SecretSyncsPath
	}
	return "/v1/orgs/" + url.PathEscape(org) + "/secret-syncs"
}

func secretSyncPath(org, id string) string { return SecretSyncsPathFor(org) + "/" + url.PathEscape(id) }

// Each call below acts on org's syncs, or the caller's own when org is empty.

// CreateSecretSync creates a sync, or with req.DryRun returns its plan.
func (c *Client) CreateSecretSync(ctx context.Context, org string, req CreateSecretSyncRequest) (SecretSyncResponse, error) {
	var out SecretSyncResponse
	return out, c.do(ctx, http.MethodPost, SecretSyncsPathFor(org), req, &out)
}

// ListSecretSyncs lists the owner's syncs.
func (c *Client) ListSecretSyncs(ctx context.Context, org string) (SecretSyncsResponse, error) {
	var out SecretSyncsResponse
	return out, c.do(ctx, http.MethodGet, SecretSyncsPathFor(org), nil, &out)
}

// GetSecretSync reads one sync.
func (c *Client) GetSecretSync(ctx context.Context, org, id string) (SecretSyncResponse, error) {
	var out SecretSyncResponse
	return out, c.do(ctx, http.MethodGet, secretSyncPath(org, id), nil, &out)
}

// DeleteSecretSync deletes a sync; its keys stay as ordinary secrets.
func (c *Client) DeleteSecretSync(ctx context.Context, org, id string) error {
	return c.do(ctx, http.MethodDelete, secretSyncPath(org, id), nil, nil)
}

// RunSecretSync runs a sync now.
func (c *Client) RunSecretSync(ctx context.Context, org, id string, req RunSecretSyncRequest) (SecretSyncResponse, error) {
	var out SecretSyncResponse
	return out, c.do(ctx, http.MethodPost, secretSyncPath(org, id)+"/run", req, &out)
}

// RotateSecretSyncWebhook replaces a Doppler sync's webhook signing secret
// and returns the webhook to configure.
func (c *Client) RotateSecretSyncWebhook(ctx context.Context, org, id string) (SecretSyncResponse, error) {
	var out SecretSyncResponse
	return out, c.do(ctx, http.MethodPost, secretSyncPath(org, id)+"/webhook-secret", nil, &out)
}

// SetSecretSyncToken replaces a sync's provider token.
func (c *Client) SetSecretSyncToken(ctx context.Context, org, id, token string) (SecretSyncResponse, error) {
	var out SecretSyncResponse
	return out, c.do(ctx, http.MethodPut, secretSyncPath(org, id)+"/token", SetSecretSyncTokenRequest{Token: token}, &out)
}

// DetachSecretSyncKey stops a sync from managing one key.
func (c *Client) DetachSecretSyncKey(ctx context.Context, org, id, key string) (SecretSyncResponse, error) {
	var out SecretSyncResponse
	return out, c.do(ctx, http.MethodPost, secretSyncPath(org, id)+"/detach", DetachSecretSyncKeyRequest{Key: key}, &out)
}
