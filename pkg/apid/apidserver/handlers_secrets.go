// handlers_secrets.go — apid handlers for customer secrets (spec §11/G2).
//
// Routes (registered in server.go::handler):
//
//	GET    /v1/apps/{slug}/secrets              → listSecrets
//	PUT    /v1/apps/{slug}/secrets/{key}        → setSecret
//	DELETE /v1/apps/{slug}/secrets/{key}        → deleteSecret
//
// Trust model
//
//   - Plaintext VALUE arrives over TLS via PUT body, lives transiently in
//     this handler, and is sealed by pkg/secretbox.SealOne against the
//     host age recipient before it lands in PG. The ciphertext flows back
//     out of apid only via schedd → vmmd at wake time.
//   - s.recipient is the *agekey.Recipient loaded at startup from
//     /etc/faas/secrets/host.age.pub. apid refuses to start if the file
//     is missing — a misconfigured box must NOT silently accept plaintext
//     it has nowhere to seal to.
//   - No log line ever contains the plaintext VALUE. Key names are public
//     per spec §11 and flow freely.

package apidserver

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/apid/previewconfig"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// stdctx is the alias we use internally for handlers that take ctx directly
// (avoids the `ctx` shadowing the local variable pattern in some handlers).
type stdctx = context.Context

// setSecretRecipient is the host age recipient apid loads once at
// startup. Held as a *agekey.Recipient because SealOne doesn't need the
// private half — only vmmd holds that (pkg/fcvm loads host.age at boot).
//
// Setting this is the responsibility of cmd/apid/main.go's run path. The
// nil-default makes tests that don't seal pass without plumbing; a
// production apid that forgets to load the recipient will surface a clear
// 503 from every PUT (no silent accept-and-drop).
var setSecretRecipient func() *agekey.Recipient

// hostHMACKey is the per-host HMAC key that secretbox.ValueFingerprint
// uses to compute the trustworthy value-equality discriminator on the
// sealed envelope (ADR-117 env-diff matrix, PR-C). Loaded once at
// apid startup from /etc/faas/secrets/host.hmac.key (32 bytes,
// mode 0o400 OR 0o440) and held as a func() []byte seam that
// mirrors setSecretRecipient.
//
// Write-time only: sealAndPersist (PUT + rotate paths) and the
// rekey worker (pkg/rekey/rekey.go) consult hostHMACKey at
// write time. The diff endpoint reads value_hash off the row
// directly and never needs the HMAC key. A missing key causes
// the apid to refuse to start (cmd/apid/main.go) — see
// ADR-117 D2 + D9.
//
// Setting this is the responsibility of cmd/apid/main.go's run path.
// Tests that don't seal pass without plumbing.
var hostHMACKey func() []byte

// hostSecretRecipient is setSecretRecipient's value, or nil when apid started
// without a host recipient. Callers answer 503 on nil; calling the nil
// setSecretRecipient directly panicked instead.
func hostSecretRecipient() *agekey.Recipient {
	if setSecretRecipient == nil {
		return nil
	}
	return setSecretRecipient()
}

// hostHMACKeyBytes is hostHMACKey's value, or nil when apid started without
// a host HMAC key.
func hostHMACKeyBytes() []byte {
	if hostHMACKey == nil {
		return nil
	}
	return hostHMACKey()
}

// displayValueHash is the value_hash a response shows for a secret owned by
// ownerID: the stored fingerprint re-keyed per owner, so fingerprints cannot
// be compared across tenants (bug hunt 2026-10-28 H37).
func displayValueHash(ownerID, stored string) string {
	return secretbox.OwnerValueFingerprint(stored, ownerID, hostHMACKeyBytes())
}

// listSecrets returns every secret on the app, key + timestamps only.
// Ciphertext never leaves apid except via schedd → vmmd. Quota info is
// included so the CLI can show "3/25 secrets" without a separate call.
//
// `?scope=__all__` returns a nested `secrets_by_scope` map shape
// (ADR-092, mirror of ADR-090 D3's env_by_scope); the flat `secrets`
// array is empty. All other scopes return the flat `secrets` array as
// before. The count + quota fields count across ALL scopes (the
// per-app SecretCountMax is unchanged across scopes per ADR-090 D6 —
// see the pkg/api/limits.go comment block).
func (s *server) listSecrets(w http.ResponseWriter, r *http.Request, acct state.Account) {
	slug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	scope, isAll, prob := s.appScopeFromQuery(r, app, true /* allowAll */)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limits := api.MustLimitsFor(acct.Plan)

	if isAll {
		// `?scope=__all__` returns the nested map shape. Read every
		// row on the app via the scope-agnostic store path. The
		// all-scope read is rare (operator-only) and the per-app
		// row count is capped at Limits.SecretCountMax.
		rows, err := s.store.ListAllAppSecrets(r.Context(), acct.ID, app.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not list secrets"))
			return
		}
		observations, err := s.listSecretRuntimeReloadObservations(r.Context(), acct.ID, app.ID, "")
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not list secret runtime status"))
			return
		}
		writeSecretListAll(w, rows, limits.SecretCountMax, observations, s.secretSyncedKeysByScope(r.Context(), app, rows))
		return
	}
	s.listSecretsInScope(w, r, acct, app, scope, limits)
}

// listSecretsInScope renders the per-scope flat arm of the GET
// response. Extracted from listSecrets (handlers_secrets.go:62) so
// the routing handler stays under the 50-line cap (CLAUDE.md).
// The cross-scope Count is queried explicitly so the CLI stamp and
// dashboard render a single "N / SecretCountMax" bar regardless of
// which scope the customer is currently inspecting (ADR-090 D6 /
// ADR-092 D6 posture).
func (s *server) listSecretsInScope(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, scope string, limits api.Limits) {
	rows, err := s.store.ListAppSecretsInScope(r.Context(), acct.ID, app.ID, scope)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list secrets"))
		return
	}
	observations, err := s.listSecretRuntimeReloadObservations(r.Context(), acct.ID, app.ID, scope)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list secret runtime status"))
		return
	}
	synced := s.secretSyncedKeys(r.Context(), app, scope)
	out := make([]api.AppSecretResponse, 0, len(rows))
	for _, row := range rows {
		out = append(out, api.AppSecretResponse{
			Key: row.Key, Scope: row.Scope, SecretClass: row.SecretClass,
			CreatedAt: row.CreatedAt.UTC().Format(time.RFC3339), UpdatedAt: row.UpdatedAt.UTC().Format(time.RFC3339),
			ValueChangedAt: api.SecretValueChangedAt(row.ValueChangedAt, row.UpdatedAt),
			Kid:            row.Kid, ValueHash: displayValueHash(row.AccountID, row.ValueHash),
			DeliveryVersion: row.DeliveryVersion, DeliveredVersion: row.DeliveredVersion,
			DeliveryStatus:               string(row.DeliveryStatus),
			LastDeliveryAttemptAt:        formatOptionalSecretTime(row.LastDeliveryAttemptAt),
			LastDeliveredAt:              formatOptionalSecretTime(row.LastDeliveredAt),
			LastDeliveryErrorCode:        row.LastDeliveryErrorCode,
			LastDeliveredWakeID:          row.LastDeliveredWakeID,
			LastDeliveredInstanceID:      row.LastDeliveredInstanceID,
			LastRuntimeReloadVersion:     row.LastRuntimeReloadVersion,
			LastRuntimeReloadProjection:  string(row.LastRuntimeReloadProjection),
			LastRuntimeReloadSignal:      string(row.LastRuntimeReloadSignal),
			LastRuntimeReloadAt:          formatOptionalSecretTime(row.LastRuntimeReloadAt),
			LastRuntimeReloadErrorCode:   row.LastRuntimeReloadErrorCode,
			LastRuntimeReloadInstanceID:  row.LastRuntimeReloadInstanceID,
			RuntimeReloadObservations:    observations[secretObservationKey{Scope: row.Scope, Key: row.Key}],
			RuntimeReloadTargetsComplete: true,
			SyncedBy:                     synced[row.Key],
		})
	}
	totalCount, err := s.store.CountAppSecrets(r.Context(), acct.ID, app.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not count secrets"))
		return
	}
	writeJSON(w, http.StatusOK, api.AppSecretListResponse{
		Secrets: out,
		Quota:   limits.SecretCountMax,
		Count:   totalCount,
	})
}

// writeSecretListAll renders the nested `secrets_by_scope` response
// shape for `?scope=__all__`. The flat `secrets` array is empty; the
// map keys are scope names. Rows are grouped by scope and the
// per-scope slice is sorted by key ASC to match the flat response.
// Count is the row total (cross-scope); Quota is unchanged.
//
// Mirror of writeEnvListAll (handlers_env.go:209) — the env route
// already uses this discriminated-union shape (ADR-090 PR-B), and
// secrets deliberately re-use the same rendering rule for symmetry.
func writeSecretListAll(w http.ResponseWriter, rows []state.AppSecret, quota int, observations map[secretObservationKey][]api.SecretRuntimeReloadObservation, synced map[string]map[string]string) {
	bucket := map[string][]api.ScopedAppSecretResponse{}
	for _, r := range rows {
		bucket[r.Scope] = append(bucket[r.Scope], api.ScopedAppSecretResponse{
			Scope: r.Scope, Key: r.Key, SecretClass: r.SecretClass,
			CreatedAt: r.CreatedAt.UTC().Format(time.RFC3339), UpdatedAt: r.UpdatedAt.UTC().Format(time.RFC3339),
			ValueChangedAt: api.SecretValueChangedAt(r.ValueChangedAt, r.UpdatedAt),
			Kid:            r.Kid, ValueHash: displayValueHash(r.AccountID, r.ValueHash),
			DeliveryVersion: r.DeliveryVersion, DeliveredVersion: r.DeliveredVersion,
			DeliveryStatus:               string(r.DeliveryStatus),
			LastDeliveryAttemptAt:        formatOptionalSecretTime(r.LastDeliveryAttemptAt),
			LastDeliveredAt:              formatOptionalSecretTime(r.LastDeliveredAt),
			LastDeliveryErrorCode:        r.LastDeliveryErrorCode,
			LastDeliveredWakeID:          r.LastDeliveredWakeID,
			LastDeliveredInstanceID:      r.LastDeliveredInstanceID,
			LastRuntimeReloadVersion:     r.LastRuntimeReloadVersion,
			LastRuntimeReloadProjection:  string(r.LastRuntimeReloadProjection),
			LastRuntimeReloadSignal:      string(r.LastRuntimeReloadSignal),
			LastRuntimeReloadAt:          formatOptionalSecretTime(r.LastRuntimeReloadAt),
			LastRuntimeReloadErrorCode:   r.LastRuntimeReloadErrorCode,
			LastRuntimeReloadInstanceID:  r.LastRuntimeReloadInstanceID,
			RuntimeReloadObservations:    observations[secretObservationKey{Scope: r.Scope, Key: r.Key}],
			RuntimeReloadTargetsComplete: true,
			SyncedBy:                     synced[r.Scope][r.Key],
		})
	}
	for scope := range bucket {
		sort.Slice(bucket[scope], func(i, j int) bool {
			return bucket[scope][i].Key < bucket[scope][j].Key
		})
	}
	scopes := make([]string, 0, len(bucket))
	for scope := range bucket {
		scopes = append(scopes, scope)
	}
	sort.Strings(scopes)
	ordered := make(api.SecretByScope, len(bucket))
	for _, scope := range scopes {
		ordered[scope] = bucket[scope]
	}
	writeJSON(w, http.StatusOK, api.AppSecretListResponse{
		Secrets:        nil, // discriminated union: empty in the __all__ arm
		SecretsByScope: ordered,
		Quota:          quota,
		Count:          len(rows),
	})
}

type secretObservationKey struct {
	Scope string
	Key   string
}

func (s *server) listSecretRuntimeReloadObservations(ctx context.Context, accountID, appID, scope string) (map[secretObservationKey][]api.SecretRuntimeReloadObservation, error) {
	rows, err := s.store.ListAppSecretRuntimeReloadTargets(ctx, accountID, appID, scope)
	if err != nil {
		return nil, err
	}
	out := make(map[secretObservationKey][]api.SecretRuntimeReloadObservation, len(rows))
	for _, row := range rows {
		key := secretObservationKey{Scope: row.Scope, Key: row.Key}
		observation := api.SecretRuntimeReloadObservation{
			InstanceID: row.InstanceID, WorkloadName: row.WorkloadName, RuntimeState: row.RuntimeState,
			ReloadSupport: row.ReloadSupport, Reported: row.Reported,
			ErrorCode:             row.ErrorCode,
			ApplicationAckVersion: row.ApplicationAckVersion, ApplicationAck: string(row.ApplicationAck),
			ApplicationAckAt: formatOptionalSecretTime(row.ApplicationAckAt), ApplicationAckErrorCode: row.ApplicationAckErrorCode,
		}
		if row.Reported {
			observation.Version = row.Version
			observation.Projection = string(row.Projection)
			observation.Signal = string(row.Signal)
			observation.ObservedAt = formatOptionalSecretTime(row.ObservedAt)
		}
		out[key] = append(out[key], observation)
	}
	return out, nil
}

func formatOptionalSecretTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

// setSecret seals the plaintext VALUE and upserts the (app_id, key) row.
// Quota is enforced before the seal so an over-cap request is rejected
// before any seal work happens. Idempotent: re-PUT replaces ciphertext +
// bumps updated_at.
//
// Hand-rolled phases, not a helper, because the line budget here is well
// under the §Conventions 50-line cap and the phase order matters for
// auditing (validate key → resolve app → validate body → check quota →
// seal → persist → log).
func (s *server) setSecret(w http.ResponseWriter, r *http.Request, acct state.Account) {
	slug := r.PathValue("slug")
	key := r.PathValue("key")
	if prob := singleSupabaseBindingWriteProblem(key); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := api.ValidateSecretKey(key); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	scope, _, prob := s.appScopeFromQuery(r, app, false /* allowAll */)
	if prob == nil {
		prob = protectedEnvironmentConfigProblem(r.Context(), s.store, app.AccountID, app.ProjectID, scope)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var req api.PutAppSecretRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid JSON body"))
		return
	}
	replaceKind, prob := envvars.KindCheck(r.Context(), s.store, app, scope, key, false, replaceKindRequested(r))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	receipt, prob := s.setAppSecret(r, acct, app, scope, key, req)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if replaceKind {
		if err := s.envKeyKindReplace(r, acct, app, scope, key, false); err != nil {
			api.WriteProblem(w, api.ErrCapacity("the sealed value was saved, but the plain value of the key could not be removed; remove it with `gregale env unset --plain`"))
			return
		}
	}
	writeJSON(w, http.StatusOK, struct {
		Key          string                   `json:"key"`
		ConfigChange *api.ConfigChangeReceipt `json:"config_change,omitempty"`
	}{Key: key, ConfigChange: receipt})
}

// setAppSecret is shared by the secret PUT route and project apply. Both paths
// enforce quota, seal at rest, record a config revision, invalidate snapshots,
// and emit runtime/audit events.
func (s *server) setAppSecret(r *http.Request, acct state.Account, app state.App, scope, key string, req api.PutAppSecretRequest) (*api.ConfigChangeReceipt, *api.Problem) {
	ctx := r.Context()
	safeAppSlug := strings.NewReplacer("\n", "", "\r", "").Replace(logsanitize.Field(app.Slug))
	safeScope := strings.NewReplacer("\n", "", "\r", "").Replace(logsanitize.Field(scope))
	limits := api.MustLimitsFor(acct.Plan)
	// Byte cap: enforced here AND inside secretbox.SealOne. Defense in
	// depth — if a future refactor drops one of the two, the other still
	// protects.
	if prob := req.Validate(limits.SecretValueMaxBytes); prob != nil {
		return nil, prob
	}
	if prob := s.secretSyncedKeyProblem(ctx, app, scope, key); prob != nil {
		return nil, prob
	}
	if prob := s.checkSecretQuota(ctx, acct, app, scope, key, limits); prob != nil {
		return nil, prob
	}
	change := s.beginConfigChange(r, acct, app, scope, key)
	if prob := s.sealAndPersist(ctx, acct, app, scope, key, req.Value, req.SecretClass, limits); prob != nil {
		s.abandonConfigChange(ctx, change)
		return nil, prob
	}
	revision := s.finishConfigChange(ctx, change, state.ConfigSourceSecretSet, key, false)
	invalidated, err := s.invalidateAppSnapshots(ctx, app.ID)
	if err != nil {
		s.log.Error("secret set: invalidate snapshots", "app", safeAppSlug, "err", err)
		s.audit.Emit(ctx, "secret.snapshot_invalidation_failed", &acct.ID, map[string]any{
			"app_id": app.ID, "scope": scope, "name": key, "operation": "set",
		})
		return nil, api.ErrCapacity("could not invalidate application snapshots")
	}
	// Audit + log. VALUE never reaches slog. logsanitize.RedactValue is
	// used defensively even though we never log req.Value directly — a
	// future refactor that adds a "request echo" log line won't leak.
	s.log.Info("secret set",
		"app", safeAppSlug,
		"key", logsanitize.Field(key),
		"scope", safeScope,
		"account", acct.ID,
		"value_bytes", logsanitize.RedactValue(req.Value),
	)
	// IAM-4 (ADR-035): record the secret set. NEVER carry the
	// plaintext value in the audit row — same posture as slog.
	// data.app_id lets the audit log filter by app; data.name is
	// the secret key (not the value); data.scope is the env-scope
	// the row was written to (ADR-092 PR-B).
	s.audit.Emit(ctx, "secret.set", &acct.ID, map[string]any{
		"app_id":                 app.ID,
		"name":                   key,
		"scope":                  scope,
		"secret_class_requested": req.SecretClass,
		"snapshots_invalidated":  invalidated,
	})
	s.notifyRuntimeConfigChange(ctx, db.NotifySecretRotated, acct, app, "set", scope, key)
	return configChangeReceipt(change, revision), nil
}

// sealAndPersist runs the "no-recipient / seal / persist" portion of
// setSecret. Pulled out so the handler itself reads as a sequence of
// guards, each calling a single check. Returns nil on success or a
// ready-to-write *api.Problem on failure.
//
// ADR-089 PR-A added app_secrets.kid; PR-C discovered that the PUT
// path was leaving kid = NULL because it called UpsertAppSecret
// (no-kid) instead of UpsertAppSecretWithKid. The rotate handler
// reads kid back via GetAppSecret, and pgx v5 cannot scan NULL
// into a Go string — so a row written by the PUT path 500s the
// rotate handler. This helper now stamps kid alongside ciphertext
// so the PUT path is self-consistent with the rotate path and
// pkg/rekey.Replayer can reseal rows without first unsealing NULL.
//
// ADR-117 PR-C widens the row with value_hash (HMAC-SHA256 over
// the PLAINTEXT, keyed by hostHMACKey, truncated to 16 hex). The
// hash is computed BEFORE SealOne because age X25519 +
// ChaCha20-Poly1305 is probabilistically non-deterministic — two
// calls over the same plaintext produce byte-different ciphertexts,
// so a ciphertext-derived hash would diverge for every row and the
// env-diff discriminator would be useless. The plaintext variant
// is the only one that produces the "same hash across scopes =
// same plaintext" property the env-diff endpoint relies on.
//
// The kid is the string form of the recipient the value is sealed to
// (ADR 20261022111812); without a recipient we refuse to seal (same
// posture as the rotate handler — a typo'd env var shouldn't
// silently degrade to "no kid, no problem"). Same refuses-to-start
// posture for the host HMAC key — apid boots without one ONLY in
// the env-disabled path; calling sealAndPersist without a host
// HMAC key is a misconfiguration that must surface as a 5xx, not
// a silently empty value_hash.
func (s *server) sealAndPersist(c stdctx, acct state.Account, app state.App, scope, key, value, secretClass string, limits api.Limits) *api.Problem {
	if problem := s.newAppSealedKeyProblem(c, acct.ID, app.ID, scope, key); problem != nil {
		return problem
	}
	ciphertext, kid, valueHash, problem := s.sealSecretValue("app secret", app.AccountID, key, value, limits.SecretValueMaxBytes)
	if problem != nil {
		return problem
	}
	// ADR-092 PR-B: scope-aware upsert. PK is now (app_id, scope, key)
	// (PR-A migration 00217). The flat UpsertAppSecretWithKid is kept
	// as a sibling interface for legacy callers; new callers MUST
	// thread the scope from `?scope=` through scopeFromQuery →
	// sealAndPersist.
	//
	// ADR-117 PR-C: value_hash is the value-hash discriminator the
	// env-diff endpoint reads. Stamped alongside ciphertext so the
	// row is usable by the diff surface immediately.
	if err := s.store.UpsertAppSecretWithClassInScope(c, acct.ID, app.ID, scope, key, kid, valueHash, secretClass, ciphertext); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return s.managedSecretConflictProblem(c, acct.ID, app.ID, scope, key)
		}
		return api.ErrCapacity("could not persist secret")
	}
	return nil
}

// sealSecretValue seals one key's value to the fleet recipient as a
// single-key envelope and returns it with its kid and value fingerprint.
// noun names the secret kind in logs ("app secret", "project secret").
// accountID is the account whose workloads receive the value; the envelope
// is bound to it once runtime binding is on (ADR-20261023173624).
func (s *server) sealSecretValue(noun, accountID, key, value string, maxBytes int) ([]byte, string, string, *api.Problem) {
	unavailable := func(operation string, err error) *api.Problem {
		return customerCapacityProblem(s.log, operation, "Secret storage temporarily unavailable",
			"Gregale could not securely store this value.",
			"Retry in a few seconds; if it still fails, contact support.", err)
	}
	recipient := runtimeSecretRecipient()
	if recipient == nil {
		return nil, "", "", unavailable("store "+noun, nil)
	}
	hmacKey := hostHMACKeyBytes()
	if len(hmacKey) == 0 {
		// ADR-117 PR-C: defensible refuse-to-seal for the case where
		// env-driven secrets are enabled but the per-host HMAC key
		// didn't load. apid startup catches this earlier (503 at boot),
		// but a unit test that bypasses main's loader must not be
		// able to silently write a row with value_hash = ''.
		return nil, "", "", unavailable("store "+noun, nil)
	}
	// The kid names the recipient the value is sealed to (ADR 20261022111812):
	// it is a property of the public key, so sealing needs no private identity.
	kid := recipient.String()
	valueHash, err := secretbox.ValueFingerprint([]byte(value), hmacKey)
	if err != nil {
		// Empty plaintext is a 400 from the handler chain (limits /
		// SecretValueMaxBytes >= 1) — ValueFingerprint's empty-input
		// error only fires for the empty-string edge case the
		// handler didn't catch. Treat as a 5xx capacity problem
		// (misconfiguration: handler let an empty value through).
		return nil, "", "", unavailable("fingerprint "+noun+" value", err)
	}
	ciphertext, err := secretbox.SealOneBound(recipient, runtimeSecretBinding(accountID), key, value, maxBytes)
	if err != nil {
		// SealOne may return an api.Problem (over-cap) — surface it directly.
		if prob := api.AsProblem(err); prob != nil {
			return nil, "", "", prob
		}
		return nil, "", "", unavailable("encrypt "+noun, err)
	}
	return ciphertext, kid, valueHash, nil
}

// checkSecretQuota returns nil when a PUT for (app, scope, key) is
// allowed under the per-plan SecretCountMax, or a ready-to-write
// *api.Problem otherwise. Re-PUTs of an existing (scope, key) are
// not new rows and so don't count against the quota — the
// (count - 1) for the row being replaced is implicit.
//
// Per ADR-090 D6 (and the parallel ADR-092 posture in
// pkg/api/limits.go::SecretCountMax), the quota counts across every
// scope the customer has minted — a customer's "staging" rows
// count toward the same SecretCountMax as their "default" rows.
// secretExistsInScope's per-scope check subtracts 1 only when the
// (scope, key) being PUT already exists.
//
// A nil *api.Problem means "proceed"; a non-nil one means "refuse, with
// this problem envelope". This shape keeps setSecret itself readable: it
// reads as a sequence of guards, each calling a single check.
func (s *server) checkSecretQuota(c stdctx, acct state.Account, app state.App, scope, key string, limits api.Limits) *api.Problem {
	n, err := s.store.CountAppSecrets(c, acct.ID, app.ID)
	if err != nil {
		return api.ErrCapacity("could not count secrets")
	}
	already, err := s.secretExistsInScope(c, acct.ID, app.ID, scope, key)
	if err != nil {
		return api.ErrCapacity("could not check secret")
	}
	if !already && n >= limits.SecretCountMax {
		return api.ErrPlanLimitSecrets(limits, n)
	}
	return nil
}

// deleteSecret removes the (app_id, scope, key) row. 400
// CodeSecretNotFound when the (scope, key) pair isn't set — distinct
// from 404 because the URL resource IS the secret name.
//
// `?scope=` selects which scope to delete from; the reserved sentinel
// `__all__` is rejected (400 env_scope_reserved) because it has no
// meaning on a single-row write. Omitted scope means
// `scope=default` — pre-PR-B callers see no behaviour change.
func (s *server) deleteSecret(w http.ResponseWriter, r *http.Request, acct state.Account) {
	slug := r.PathValue("slug")
	key := r.PathValue("key")
	if prob := api.ValidateSecretKey(key); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	app, ok := s.loadApp(w, r, acct, slug)
	if !ok {
		return
	}
	scope, _, prob := s.appScopeFromQuery(r, app, false /* allowAll */)
	if prob == nil {
		prob = s.secretSyncedKeyProblem(r.Context(), app, scope, key)
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	previewRemoval, removesPreviewCopy := s.pendingPRPreviewRemoval(r.Context(), app, scope, key, true)
	change := s.beginConfigChange(r, acct, app, scope, "")
	revocation, err := s.store.DeleteAppSecretInScopeWithRevocation(r.Context(), acct.ID, app.ID, scope, key)
	if err != nil {
		s.abandonConfigChange(r.Context(), change)
		if errors.Is(err, state.ErrNotFound) {
			s.deleteMissingSecret(w, r, acct, app, scope, key)
			return
		}
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, s.managedSecretConflictProblem(r.Context(), acct.ID, app.ID, scope, key))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not delete secret"))
		return
	}
	// ADR-1451: deletion is revocation; a guard never restores it.
	s.finishConfigChange(r.Context(), change, state.ConfigSourceSecretDelete, key, true)
	if err := s.afterSecretRevocation(r.Context(), acct, app, scope, key, revocation.ID, previewRemoval, removesPreviewCopy); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not invalidate application snapshots"))
		return
	}
	// Purge last, so a failure here never skips the revocation's snapshot
	// and preview cleanup above.
	if err := s.purgeSecretHistory(r, acct, app, scope, key); err != nil {
		api.WriteProblem(w, api.ErrCapacity("secret deleted, but its retained versions could not be purged; retry the delete with purge_history=true"))
		return
	}
	if prefersSecretRevocationRepresentation(r.Header.Get("Prefer")) {
		w.Header().Set("Preference-Applied", "return=representation")
		writeJSON(w, http.StatusOK, secretRevocationResponse(revocation))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// deleteMissingSecret answers a delete of a key that is not set: a key
// removed earlier can still have its history purged after a leak
// (ADR-20261128195037 §2.5); otherwise it is secret_not_found.
func (s *server) deleteMissingSecret(w http.ResponseWriter, r *http.Request, acct state.Account, app state.App, scope, key string) {
	if wantsSecretHistoryPurge(r) {
		s.purgeRemovedSecretHistory(w, r, acct, app, scope, key)
		return
	}
	api.WriteProblem(w, api.ErrSecretNotFound(key))
}

// afterSecretRevocation runs what every removal of a sealed value needs once
// the row is revoked: the PR preview copies go, Data API access is forgotten
// with its URL, the app's snapshots are invalidated, and the revocation is
// recorded. deleteSecret and a replace_kind write share it.
func (s *server) afterSecretRevocation(ctx context.Context, acct state.Account, app state.App, scope, key, revocationID string, previewRemoval previewconfig.Removal, removesPreviewCopy bool) error {
	if removesPreviewCopy {
		s.removeFromPRPreviews(ctx, acct, app, previewRemoval)
	}
	if key == "DATA_API_USAGE_URL" {
		s.forgetDataAPIAccess(ctx, acct.ID, app.ID)
	}
	invalidated, err := s.invalidateAppSnapshots(ctx, app.ID)
	if err != nil {
		s.log.Error("secret delete: invalidate snapshots", "app", logsanitize.Field(app.Slug), "err", err)
		s.audit.Emit(ctx, "secret.snapshot_invalidation_failed", &acct.ID, map[string]any{
			"app_id": app.ID, "scope": scope, "name": key, "operation": "delete",
		})
		return err
	}
	s.recordSecretDeleteEvents(ctx, acct, app, scope, key, invalidated, revocationID)
	return nil
}

func (s *server) recordSecretDeleteEvents(ctx context.Context, acct state.Account, app state.App, scope, key string, invalidated int, revocationID string) {
	safeAppSlug := logsanitize.Field(app.Slug)
	safeAppSlug = strings.ReplaceAll(safeAppSlug, "\n", "")
	safeAppSlug = strings.ReplaceAll(safeAppSlug, "\r", "")
	safeScope := logsanitize.Field(scope)
	safeScope = strings.ReplaceAll(safeScope, "\n", "")
	safeScope = strings.ReplaceAll(safeScope, "\r", "")
	s.log.Info("secret deleted",
		"app", safeAppSlug,
		"key", logsanitize.Field(key),
		"scope", safeScope,
		"account", acct.ID,
	)
	// IAM-4 (ADR-035): record the secret delete. data.scope is the
	// env-scope the row was deleted from (ADR-092 PR-B).
	s.audit.Emit(ctx, "secret.deleted", &acct.ID, map[string]any{
		"app_id": app.ID, "name": key, "scope": scope,
		"snapshots_invalidated": invalidated, "revocation_id": revocationID,
	})
	s.notifyRuntimeConfigChange(ctx, db.NotifySecretRotated, acct, app, "delete", scope, key)
}

func prefersSecretRevocationRepresentation(prefer string) bool {
	for _, preference := range strings.Split(prefer, ",") {
		if strings.TrimSpace(preference) == "return=representation" {
			return true
		}
	}
	return false
}

func (s *server) getSecretRevocation(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id := r.PathValue("revocation_id")
	revocation, err := s.store.GetAppSecretRevocation(r.Context(), acct.ID, app.ID, id)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrSecretRevocationNotFound(id))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read secret revocation status"))
		return
	}
	writeJSON(w, http.StatusOK, secretRevocationResponse(revocation))
}

func secretRevocationResponse(revocation state.AppSecretRevocation) api.AppSecretRevocationResponse {
	status, acknowledged, pending := revocation.Progress()
	out := api.AppSecretRevocationResponse{
		ID: revocation.ID, Scope: revocation.Scope, Key: revocation.Key,
		CreatedAt: revocation.CreatedAt.UTC().Format(time.RFC3339Nano), Status: status,
		TargetCount: len(revocation.Targets), AcknowledgedCount: acknowledged, PendingCount: pending,
		Targets: make([]api.SecretRevocationTarget, 0, len(revocation.Targets)),
	}
	for _, target := range revocation.Targets {
		out.Targets = append(out.Targets, api.SecretRevocationTarget{
			InstanceID: target.InstanceID, WorkloadName: target.WorkloadName, RuntimeState: target.RuntimeState,
			ReloadSupport: target.ReloadSupport, Status: target.Status, AckRevision: target.AckRevision,
			AckAt: formatOptionalSecretTime(target.AckAt), ErrorCode: target.ErrorCode,
		})
	}
	return out
}

func (s *server) managedSecretConflictProblem(ctx stdctx, accountID, appID, scope, key string) *api.Problem {
	if pinned, ok := s.store.(state.ProjectReleaseSecretsStore); ok {
		if yes, err := pinned.ReleaseSecretsPinned(ctx, accountID, appID, scope); err == nil && yes {
			return api.NewProblem(http.StatusConflict, "project_release_secrets_pinned", "Secret versions are release-bound", "Change these secrets through an atomic verified project release.")
		}
	}
	row, err := s.store.GetAppSecretInScope(ctx, accountID, appID, scope, key)
	if err == nil && row != nil && row.ManagedObjectStorageCredentialID != "" {
		return api.ErrManagedObjectStorageSecretConflict()
	}
	return api.ErrManagedSecretConflict()
}

// secretExistsInScope checks if a (app_id, scope, key) row exists for
// the account. Used by setSecret to subtract 1 from the quota count
// when an upsert is replacing an existing row.
//
// Mirror of envExistsInScope (handlers_env.go:458). The check is
// O(secret count) per scope, not O(secrets total) — bounded by
// Limits.SecretCountMax (≤ 100 across plans), so even a linear
// scan is trivially fast. We don't add a dedicated Store method to
// avoid a fifth interface surface; ListAppSecretsInScope already
// returns the keys for the scope.
func (s *server) secretExistsInScope(c stdctx, accountID, appID, scope, key string) (bool, error) {
	rows, err := s.store.ListAppSecretsInScope(c, accountID, appID, scope)
	if err != nil {
		return false, err
	}
	for _, r := range rows {
		if r.Key == key {
			return true, nil
		}
	}
	return false, nil
}
