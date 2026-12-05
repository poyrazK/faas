// Package envvars holds apid's one-variable-model rules (ADR-20261128195037),
// lifted out of apidserver per ADR-982: one kind per key, the restore quota,
// the sealed-key case gate, `env exec`'s values and scope checks, the secret
// undo target and the retained-version sweeper. Handlers, middleware, audit
// and config-change bookkeeping stay in apidserver.
//
// adr: 20261128195037
package envvars

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is the part of the state store the key-kind rules read.
type Store interface {
	GetAppSecretInScope(ctx context.Context, accountID, appID, scope, key string) (*state.AppSecret, error)
	ListAppEnvInScope(ctx context.Context, accountID, appID, scope string) ([]state.AppEnv, error)
	CountAppSecrets(ctx context.Context, accountID, appID string) (int, error)
}

// OtherKind reports whether key exists in a scope in the kind not being
// written (§1.3): a sealed value when writingPlain, otherwise a plain one.
// A sealed value a managed resource owns does not count.
func OtherKind(ctx context.Context, store Store, accountID, appID, scope, key string, writingPlain bool) (bool, error) {
	if writingPlain {
		secret, err := store.GetAppSecretInScope(ctx, accountID, appID, scope, key)
		if errors.Is(err, state.ErrNotFound) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if secret == nil {
			return false, nil
		}
		return secret.ManagedPostgresBindingID == "" && secret.ManagedObjectStorageCredentialID == "", nil
	}
	rows, err := store.ListAppEnvInScope(ctx, accountID, appID, scope)
	if err != nil {
		return false, err
	}
	for _, row := range rows {
		if row.Key == key {
			return true, nil
		}
	}
	return false, nil
}

// KindCheck returns the 409 env_key_kind_conflict when key exists in the
// other kind and replaceKind is not set, or whether the other kind must be
// removed after the write.
func KindCheck(ctx context.Context, store Store, app state.App, scope, key string, writingPlain, replaceKind bool) (replace bool, prob *api.Problem) {
	exists, err := OtherKind(ctx, store, app.AccountID, app.ID, scope, key, writingPlain)
	if err != nil {
		return false, api.ErrCapacity("could not read config")
	}
	if !exists {
		return false, nil
	}
	if !replaceKind {
		return false, api.ErrEnvKeyKindConflict(key, writingPlain)
	}
	return true, nil
}

// BatchKindCheck refuses a batch that sets a key held sealed: a batch cannot
// change a key's kind (§1.3); the single-key route with replace_kind=true can.
func BatchKindCheck(ctx context.Context, store Store, app state.App, scope string, request api.EnvBatchRequest) *api.Problem {
	for _, key := range slices.Sorted(maps.Keys(request.Values)) {
		sealed, err := OtherKind(ctx, store, app.AccountID, app.ID, scope, key, true)
		if err != nil {
			return api.ErrCapacity("could not read config")
		}
		if sealed {
			return api.ErrEnvKeyKindConflict(key, true)
		}
	}
	return nil
}

// RestoreOneKindPerKey keeps a rollback or undo from leaving a key in both
// kinds (§1.3): a restored sealed value removes the key's plain variable,
// and a restored plain variable removes the key's sealed value unless a
// managed resource owns it. variables and secrets are the scope's current
// state.
//
// target holds the sealed keys of the revision being restored (nil for an
// undo). A revision from before one kind per key may hold a key in both
// kinds; the sealed value is what ran then, so its plain value is not
// restored and the key's current sealed value is kept (reported as not
// restored when the old one is gone). Only when the key holds no sealed
// value now and the old one cannot be restored does the plain value return,
// so the key is not left unset.
func RestoreOneKindPerKey(ctx context.Context, store Store, app state.App, scope string, restore *state.ConfigRestore, variables map[string]string, secrets, target map[string]state.ConfigSecretFingerprint) error {
	restoring := map[string]bool{}
	for _, sec := range restore.Secrets {
		if sec.Existed {
			restoring[sec.Key] = true
		}
	}
	kept := restore.Variables[:0]
	for _, v := range restore.Variables {
		// A key the revision held sealed keeps a sealed value: the restored
		// one, or else the current one, which is never revoked for a plain
		// value that did not run then.
		_, heldSealed := target[v.Key]
		_, sealedNow := secrets[v.Key]
		if heldSealed && !v.Delete && (restoring[v.Key] || sealedNow) {
			continue
		}
		kept = append(kept, v)
	}
	restore.Variables = kept
	touchedVar := map[string]bool{}
	for _, v := range restore.Variables {
		touchedVar[v.Key] = true
	}
	touchedSecret := map[string]bool{}
	for _, sec := range restore.Secrets {
		touchedSecret[sec.Key] = true
	}
	for _, sec := range restore.Secrets {
		if _, plain := variables[sec.Key]; sec.Existed && plain && !touchedVar[sec.Key] {
			restore.Variables = append(restore.Variables, state.ConfigVariableRestore{Key: sec.Key, Delete: true})
			touchedVar[sec.Key] = true
		}
	}
	for _, v := range restore.Variables {
		if _, sealed := secrets[v.Key]; v.Delete || !sealed || touchedSecret[v.Key] {
			continue
		}
		other, err := OtherKind(ctx, store, app.AccountID, app.ID, scope, v.Key, true)
		if err != nil {
			return err
		}
		if other {
			restore.Secrets = append(restore.Secrets, state.ConfigGuardSecret{Key: v.Key})
			touchedSecret[v.Key] = true
		}
	}
	return nil
}

// RestoreSecretQuota refuses a rollback or undo that would re-create sealed
// keys beyond the plan's SecretCountMax, as setting them would.
func RestoreSecretQuota(ctx context.Context, store Store, acct state.Account, app state.App, restore state.ConfigRestore, current map[string]state.ConfigSecretFingerprint) *api.Problem {
	net := 0
	for _, sec := range restore.Secrets {
		_, exists := current[sec.Key]
		switch {
		case sec.Existed && !exists:
			net++
		case !sec.Existed && exists:
			net--
		}
	}
	if net <= 0 {
		return nil
	}
	limits := api.MustLimitsFor(acct.Plan)
	n, err := store.CountAppSecrets(ctx, acct.ID, app.ID)
	if err != nil {
		return api.ErrCapacity("could not count secrets")
	}
	if n+net > limits.SecretCountMax {
		return api.ErrPlanLimitSecrets(limits, n+net)
	}
	return nil
}
