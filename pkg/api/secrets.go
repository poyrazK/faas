package api

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	SecretClassPersistent = "persistent"
	SecretClassEphemeral  = "ephemeral"
	// SecretClassBuild marks a build-only secret: builds read it through
	// Compose build.secrets, and no app instance, task or sidecar receives it
	// (ADR-20261209114649).
	SecretClassBuild = "build"
)

// ValidSecretClass reports whether class names a secret class.
func ValidSecretClass(class string) bool {
	return class == SecretClassPersistent || class == SecretClassEphemeral || class == SecretClassBuild
}

// Secret DTOs (spec §11/G2). Plaintext VALUES only appear in PutAppSecretRequest
// and never leave apid except transiently during the seal call
// (pkg/secretbox.Seal). All response shapes omit the value entirely.
//
// Naming mirrors the existing app/cron/domain resource shapes so the CLI
// (cmd/faas) and the dashboard can use the same JSON tags verbatim.

type PutAppSecretRequest struct {
	// Value is the plaintext. Sealed server-side with the host X25519
	// recipient and never persisted in plaintext. Maximum length is
	// enforced against Limits.SecretValueMaxBytes BEFORE the seal so
	// over-cap payloads never reach the seal path.
	Value string `json:"value"`
	// SecretClass is an optional delivery policy: persistent, ephemeral (never
	// kept in a snapshot) or build (builds only, never the running app). Empty
	// preserves an existing class and defaults a new secret to persistent.
	SecretClass string `json:"secret_class,omitempty"`
}

// SecretRuntimeReloadObservation combines guest-init's latest projection/
// signal outcome with an optional separately-versioned application ack.
type SecretRuntimeReloadObservation struct {
	InstanceID              string `json:"instance_id"`
	WorkloadName            string `json:"workload_name,omitempty"`
	RuntimeState            string `json:"runtime_state"`
	ReloadSupport           string `json:"reload_support"`
	Reported                bool   `json:"reported"`
	Version                 int64  `json:"version,omitempty"`
	Projection              string `json:"projection,omitempty"`
	Signal                  string `json:"signal,omitempty"`
	ObservedAt              string `json:"observed_at,omitempty"`
	ErrorCode               string `json:"error_code,omitempty"`
	ApplicationAckVersion   int64  `json:"application_ack_version,omitempty"`
	ApplicationAck          string `json:"application_ack,omitempty"`
	ApplicationAckAt        string `json:"application_ack_at,omitempty"`
	ApplicationAckErrorCode string `json:"application_ack_error_code,omitempty"`
}

// errEmptySecretValue refuses an empty secret value. The seal path cannot
// fingerprint an empty plaintext, so without this check an empty value
// reached it and came back as a 503 "Secret storage temporarily
// unavailable" (Hunt 11 H11-39): a validation case reported as an outage.
func errEmptySecretValue() *Problem {
	return ErrValidation("secret value must not be empty; to remove a secret, run `gregale env unset`")
}

// Validate enforces the byte cap against maxBytes. Used by apid's PUT
// handler so the cap is checked before pkg/secretbox ever sees the value
// (defense in depth — secretbox.SealOne also checks).
//
// Returns *Problem directly (not error) so the call site can pass it
// straight to api.WriteProblem without an AsProblem unwrap.
func (r PutAppSecretRequest) Validate(maxBytes int) *Problem {
	if r.Value == "" {
		return errEmptySecretValue()
	}
	// A process environment cannot carry a NUL: the app would fail to start.
	if strings.IndexByte(r.Value, 0) >= 0 {
		return ErrNULValue("secret value")
	}
	if maxBytes > 0 && len(r.Value) > maxBytes {
		return ErrSecretValueTooLarge(Limits{SecretValueMaxBytes: maxBytes}, len(r.Value))
	}
	if r.SecretClass != "" && !ValidSecretClass(r.SecretClass) {
		return ErrValidation("secret_class must be persistent, ephemeral or build")
	}
	return nil
}

// AppSecretResponse is the GET / list shape. The value NEVER appears here —
// only metadata about the secret.
//
// Scope is always populated (ADR-092 / Phase 4). On the flat-list path
// (GET /v1/apps/{slug}/secrets without ?scope=__all__) every row echoes
// scope="default" so a CLI / dashboard can render "scope: prod" without
// a second lookup. Mirrors AppEnvResponse.Scope (pkg/api/env.go:68) —
// the env wire shape is the precedent, and secrets deliberately re-use
// the same JSON tag verbatim so SDK generators handle both surfaces
// with one rule.
type AppSecretResponse struct {
	Key         string `json:"key"`
	Scope       string `json:"scope"`
	SecretClass string `json:"secret_class"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	// ValueChangedAt is when the value last changed: a reseal or the same
	// value set again does not count. Absent from older servers.
	ValueChangedAt string `json:"value_changed_at,omitempty"`
	// Kid is the age-1... recipient string of the host identity
	// that sealed this row's ciphertext (ADR-089). Returns ""
	// for rows sealed before migration 00166 — those rows have
	// kid = NULL in PG; the JSON wire shape uses "" instead of
	// null for forward-compatibility with older SDKs that don't
	// handle null. Dashboards rendering "last rotated at" use
	// kid to filter on the host-key epoch.
	Kid string `json:"kid,omitempty"`
	// ValueHash is the 16-hex truncated HMAC-SHA256 of the
	// PLAINTEXT (NOT the ciphertext — see ADR-117 D1) keyed by
	// the per-host /etc/faas/secrets/host.hmac.key. Two rows
	// with the same value_hash therefore share byte-identical
	// plaintext under the same host key. Distinct from Kid
	// (identity-shaped, not value-shaped). Empty for rows sealed
	// before migration 00296 — the JSON wire shape uses ""
	// instead of null for forward-compatibility with older SDKs
	// that don't handle null. Used by GET /v1/apps/{slug}/env-diff
	// to discriminate equal-vs-different across scopes without
	// ever unsealing. omitempty so pre-PR-C clients see no field.
	ValueHash string `json:"value_hash,omitempty"`
	// Delivery fields describe runtime delivery of this exact secret version.
	// They contain identifiers and timestamps only; values and ciphertext never
	// enter the status surface.
	DeliveryVersion         int64  `json:"delivery_version"`
	DeliveredVersion        int64  `json:"delivered_version,omitempty"`
	DeliveryStatus          string `json:"delivery_status"`
	LastDeliveryAttemptAt   string `json:"last_delivery_attempt_at,omitempty"`
	LastDeliveredAt         string `json:"last_delivered_at,omitempty"`
	LastDeliveryErrorCode   string `json:"last_delivery_error_code,omitempty"`
	LastDeliveredWakeID     string `json:"last_delivered_wake_id,omitempty"`
	LastDeliveredInstanceID string `json:"last_delivered_instance_id,omitempty"`
	// LastRuntimeReload fields preserve the original single-latest-report
	// surface for compatibility. RuntimeReloadObservations carries one row per
	// active authorized target, including targets that have not reported;
	// neither shape alone is an application-level acknowledgement.
	LastRuntimeReloadVersion     int64                            `json:"last_runtime_reload_version,omitempty"`
	LastRuntimeReloadProjection  string                           `json:"last_runtime_reload_projection,omitempty"`
	LastRuntimeReloadSignal      string                           `json:"last_runtime_reload_signal,omitempty"`
	LastRuntimeReloadAt          string                           `json:"last_runtime_reload_at,omitempty"`
	LastRuntimeReloadErrorCode   string                           `json:"last_runtime_reload_error_code,omitempty"`
	LastRuntimeReloadInstanceID  string                           `json:"last_runtime_reload_instance_id,omitempty"`
	RuntimeReloadObservations    []SecretRuntimeReloadObservation `json:"runtime_reload_observations,omitempty"`
	RuntimeReloadTargetsComplete bool                             `json:"runtime_reload_targets_complete"`
	// SyncedBy is the source of the sync that owns the key
	// (doppler:<project>/<config>); empty for a key set by hand.
	SyncedBy string `json:"synced_by,omitempty"`
}

// ScopedAppSecretResponse is the per-row shape for the nested
// `secrets_by_scope` response (ADR-092, mirror of ADR-090 D3's
// env_by_scope). The flat AppSecretResponse shape above is
// unchanged — the only new field is `scope`, which carries the
// scope name on the wire so a CLI / dashboard can render
// "scope: staging" without a second lookup. Kid echoes through
// the same posture as AppSecretResponse.Kid (omitempty).
//
// Reserved for the GET ?scope=__all__ path. The flat
// AppSecretListResponse with a single `secrets` array is the default
// (and is what every existing SDK caller decodes today). The
// discriminated-union shape is justified over a single flattened
// response because a customer on the default scope doesn't need
// scope metadata in every row — a one-off nested response is
// cheaper to render than a per-row scope string.
//
// ValueHash mirrors AppSecretResponse.ValueHash (ADR-117 PR-C).
type ScopedAppSecretResponse struct {
	Scope       string `json:"scope"`
	Key         string `json:"key"`
	SecretClass string `json:"secret_class"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	// ValueChangedAt is when the value last changed: a reseal or the same
	// value set again does not count. Absent from older servers.
	ValueChangedAt string `json:"value_changed_at,omitempty"`
	Kid            string `json:"kid,omitempty"`
	// ValueHash — see AppSecretResponse.ValueHash for the
	// semantics. omitempty so pre-PR-C clients see no field.
	ValueHash                    string                           `json:"value_hash,omitempty"`
	DeliveryVersion              int64                            `json:"delivery_version"`
	DeliveredVersion             int64                            `json:"delivered_version,omitempty"`
	DeliveryStatus               string                           `json:"delivery_status"`
	LastDeliveryAttemptAt        string                           `json:"last_delivery_attempt_at,omitempty"`
	LastDeliveredAt              string                           `json:"last_delivered_at,omitempty"`
	LastDeliveryErrorCode        string                           `json:"last_delivery_error_code,omitempty"`
	LastDeliveredWakeID          string                           `json:"last_delivered_wake_id,omitempty"`
	LastDeliveredInstanceID      string                           `json:"last_delivered_instance_id,omitempty"`
	LastRuntimeReloadVersion     int64                            `json:"last_runtime_reload_version,omitempty"`
	LastRuntimeReloadProjection  string                           `json:"last_runtime_reload_projection,omitempty"`
	LastRuntimeReloadSignal      string                           `json:"last_runtime_reload_signal,omitempty"`
	LastRuntimeReloadAt          string                           `json:"last_runtime_reload_at,omitempty"`
	LastRuntimeReloadErrorCode   string                           `json:"last_runtime_reload_error_code,omitempty"`
	LastRuntimeReloadInstanceID  string                           `json:"last_runtime_reload_instance_id,omitempty"`
	RuntimeReloadObservations    []SecretRuntimeReloadObservation `json:"runtime_reload_observations,omitempty"`
	RuntimeReloadTargetsComplete bool                             `json:"runtime_reload_targets_complete"`
	// SyncedBy is AppSecretResponse.SyncedBy: the source of the sync that owns
	// the key in this scope; empty for a key set by hand.
	SyncedBy string `json:"synced_by,omitempty"`
}

// SecretByScope is the nested map shape returned under `secrets_by_scope`
// when the GET carries `?scope=__all__`. Keys are scope names
// (e.g. "default", "prod"); values are the rows for that scope,
// ordered by key ASC to match the flat response. The map is nil
// (omitted via omitempty) for the default-scope GET so SDK callers
// that only care about the flat `secrets` array don't see a new
// field they have to special-case.
//
// Mirror of api.EnvByScope (pkg/api/env.go:81) — the env route
// already uses this discriminated-union shape (ADR-090 PR-B), and
// secrets deliberately re-use the same JSON tag (secrets_by_scope)
// for symmetry.
type SecretByScope map[string][]ScopedAppSecretResponse

// AppSecretListResponse is the wrapped GET response: the secrets slice plus
// quota metadata so the CLI can render "3/25 secrets" without a second
// request. Matches the anonymous struct apid emits.
//
// SecretsByScope is the discriminated-union arm for `?scope=__all__`
// (ADR-092, mirror of ADR-090 D3). When present, the SDK decodes
// secrets_by_scope and treats `secrets` as an empty array; when
// absent, the SDK decodes `secrets` as the flat per-scope result.
// Both arms are valid wire shapes for a GET /v1/apps/{slug}/secrets;
// the `?scope=` query discriminates.
type AppSecretListResponse struct {
	Secrets        []AppSecretResponse `json:"secrets"`
	SecretsByScope SecretByScope       `json:"secrets_by_scope,omitempty"`
	Quota          int                 `json:"quota_max"`
	Count          int                 `json:"count"`
}

// AppSecretRevocationResponse reports a value-free secret deletion and the
// exact runtime roster captured when it committed.
type AppSecretRevocationResponse struct {
	ID                string                   `json:"id"`
	Scope             string                   `json:"scope"`
	Key               string                   `json:"key"`
	CreatedAt         string                   `json:"created_at"`
	Status            string                   `json:"status"`
	TargetCount       int                      `json:"target_count"`
	AcknowledgedCount int                      `json:"acknowledged_count"`
	PendingCount      int                      `json:"pending_count"`
	Targets           []SecretRevocationTarget `json:"targets"`
}

// SecretRevocationTarget is a non-sensitive snapshot of one authorized
// runtime's deletion acknowledgement state.
type SecretRevocationTarget struct {
	InstanceID    string `json:"instance_id"`
	WorkloadName  string `json:"workload_name,omitempty"`
	RuntimeState  string `json:"runtime_state"`
	ReloadSupport string `json:"reload_support"`
	Status        string `json:"status"`
	AckRevision   string `json:"ack_revision,omitempty"`
	AckAt         string `json:"ack_at,omitempty"`
	ErrorCode     string `json:"error_code,omitempty"`
}

// AccountAppSecretResponse is one row in GET /v1/secrets — a sealed
// envelope on a specific app, returned alongside the owning app's
// identifier so the dashboard can render "foo-app / DATABASE_URL"
// without a parallel GET /v1/apps round-trip (issue #393).
//
// Ciphertext here is the age-sealed Envelope (base64). Plaintext
// NEVER appears in this struct, on the wire, or in logs — the same
// invariant that the per-app endpoint upholds (AppSecretResponse
// above). The handler is the only place that maps state → this DTO,
// and the mapping deliberately drops the per-row plaintext path:
// only the host X25519 recipient key unwraps, and that key never
// leaves the host.
//
// Scope is always populated (ADR-092) because the account-wide
// list crosses scopes — a customer with prod + staging rows needs
// to render "scope: prod" alongside the (app_slug, key) pair.
type AccountAppSecretResponse struct {
	AppID       string `json:"app_id"`
	AppSlug     string `json:"app_slug"`
	Key         string `json:"key"`
	Scope       string `json:"scope"`
	SecretClass string `json:"secret_class"`
	Ciphertext  string `json:"ciphertext"`
	// ValueHash — see AppSecretResponse.ValueHash (ADR-117 PR-C).
	// Empty for rows sealed before migration 00296.
	ValueHash string `json:"value_hash,omitempty"`
	CreatedAt string `json:"created_at"`
	UpdatedAt string `json:"updated_at"`
	// ValueChangedAt is when the value last changed: a reseal or the same
	// value set again does not count. Absent from older servers.
	ValueChangedAt string `json:"value_changed_at,omitempty"`
	// Managed marks a credential the platform rotates (managed Postgres,
	// object storage). Rotation reports leave it out.
	Managed bool `json:"managed,omitempty"`
}

// ListSecretsForAccountResponse is the page shape for GET /v1/secrets.
// Cursor is (app_slug, key) — pair-encoded as "<slug>|<key>" by the
// handler (the pgstore splits it back via split_part). Same JSON
// convention as InvoiceListResponse: empty NextBefore means the page
// is the end.
type ListSecretsForAccountResponse struct {
	Secrets    []AccountAppSecretResponse `json:"secrets"`
	NextBefore string                     `json:"next_before,omitempty"`
}

// ValidateSecretKey returns nil when key matches ^[A-Za-z][A-Za-z0-9_]*$ and is
// within MaxSecretKeyLen bytes; otherwise it returns the api.Problem-shaped
// CodeSecretInvalidKey. Returns *Problem directly (not error) so call sites
// can pass it straight to api.WriteProblem without an AsProblem unwrap — the
// key validation branch is hot enough that we want to skip the type assert.
//
// Mirror of the SQL CHECK constraint so upstream validation rejects bad keys
// before they reach the DB.
func ValidateSecretKey(key string) *Problem {
	if key == "" {
		return ErrSecretInvalidKey("key is required")
	}
	if len(key) > MaxSecretKeyLen {
		return ErrSecretInvalidKey(fmt.Sprintf("key length %d exceeds max %d", len(key), MaxSecretKeyLen))
	}
	re := regexp.MustCompile(SecretKeyPattern)
	if !re.MatchString(key) {
		return ErrSecretInvalidKey("must start with a letter and contain only letters, digits and underscore")
	}
	return nil
}

// RotateAppSecretRequest is the body of POST /v1/apps/{slug}/secrets/{key}
// /rotate (ADR-089). Same wire shape as PutAppSecretRequest — a single
// plaintext VALUE field. The byte cap is enforced here AND inside
// pkg/secretbox.SealOne (defense in depth — see PutAppSecretRequest).
//
// The "rotate" verb is intentionally distinct from PUT. Both endpoints
// write-or-replace the (app_id, key) row, but rotate is gated behind
// admin scope + MFA (matching secrets:write) and emits the secret.rotated
// audit kind when the row already had a value. PUT emits secret.set
// unconditionally. Dashboards filtering on kind='secret.rotated' see
// rotation events but not first-time sets.
type RotateAppSecretRequest struct {
	Value string `json:"value"`
}

// Validate enforces the byte cap against maxBytes. Same contract as
// PutAppSecretRequest.Validate so the rotate and PUT paths share the
// pre-seal cap enforcement.
func (r RotateAppSecretRequest) Validate(maxBytes int) *Problem {
	if r.Value == "" {
		return errEmptySecretValue()
	}
	// A process environment cannot carry a NUL: the app would fail to start.
	if strings.IndexByte(r.Value, 0) >= 0 {
		return ErrNULValue("secret value")
	}
	if maxBytes > 0 && len(r.Value) > maxBytes {
		return ErrSecretValueTooLarge(Limits{SecretValueMaxBytes: maxBytes}, len(r.Value))
	}
	return nil
}

// RotateAppSecretResponse is the success envelope for POST /v1/apps/{slug}
// /secrets/{key}/rotate. Returns the rotated key, RFC3339 timestamp, and
// the kid of the host identity that sealed the new envelope.
//
// kid lets dashboards render "rotated under <kid>" without a follow-up
// GET. Empty string means the row was rotated but the kid was not yet
// stampable (rare — happens only if apid started without host.age.pub,
// which the handler returns a 503 for instead).
type RotateAppSecretResponse struct {
	Key       string `json:"key"`
	RotatedAt string `json:"rotated_at"`
	Kid       string `json:"kid,omitempty"`
}

// Secret entry lets an agent ask the account owner for a secret without the
// value passing through the agent (ADR-20261026174727). The owner types it on
// a one-time page in a signed-in Gregale session; the requester learns only
// whether it was set.
const (
	SecretEntryPending = "pending"
	SecretEntrySet     = "set"
)

// SecretEntryRequest names the secret to collect and why.
type SecretEntryRequest struct {
	Key string `json:"key"`
	// Scope is the env scope; empty means the default scope.
	Scope string `json:"scope,omitempty"`
	// Reason is shown to the owner on the entry page; at most 280 characters.
	Reason string `json:"reason"`
}

// SecretEntryResponse is private to the requesting bridge. Ticket and
// ExchangeCode check the request's status; they must never reach a model.
// EntryURL is safe to show: it works only in the owner's signed-in session.
type SecretEntryResponse struct {
	EntryURL     string `json:"entry_url"`
	Ticket       string `json:"ticket"`
	ExchangeCode string `json:"exchange_code"`
	ExpiresAt    string `json:"expires_at"`
}

// SecretEntryStatusRequest carries the private material from the response.
type SecretEntryStatusRequest struct {
	Ticket       string `json:"ticket"`
	ExchangeCode string `json:"exchange_code"`
}

// SecretEntryStatus never includes the value.
type SecretEntryStatus struct {
	// Status is pending or set. An expired or unknown request is 410.
	Status    string `json:"status"`
	App       string `json:"app"`
	Key       string `json:"key"`
	Scope     string `json:"scope"`
	ExpiresAt string `json:"expires_at"`
}

// SecretValueChangedAt formats when a sealed value last changed, using
// updated for a value last written before the time was kept
// (ADR-20261205144951).
func SecretValueChangedAt(changed, updated time.Time) string {
	if changed.IsZero() {
		changed = updated
	}
	if changed.IsZero() {
		return ""
	}
	return changed.UTC().Format(time.RFC3339)
}
