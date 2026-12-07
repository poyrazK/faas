package envvars

import (
	"context"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// SealedKeyCaseProblem refuses a sealed value under a new key with
// lower-case letters until an operator turns on mixed_case_secret_keys_enabled
// (passed as enabled; ADR-20261128195037 review rounds 5 and 6): release N-1 runtime units refuse to open
// such an envelope. Only new keys are refused, so a key that already exists
// can still be rotated, undone or removed with the flag off.
func SealedKeyCaseProblem(ctx context.Context, enabled bool, exists func(context.Context) (bool, error), key string) *api.Problem {
	if enabled || !strings.ContainsFunc(key, unicode.IsLower) {
		return nil
	}
	found, err := exists(ctx)
	if err != nil {
		return api.ErrCapacity("could not read the existing secrets")
	}
	if found {
		return nil
	}
	return api.ErrSecretInvalidKey("lower-case letters in new sealed keys are not enabled on this platform yet; use upper case, or store the value with --plain")
}

// UndoTarget picks the newest retained version of key whose value differs
// from current, and the config revision that recorded it (§2). Newest
// first: the first differing value a retained revision recorded wins, so an
// older value still restores when the newest one's revision has aged out of
// the window.
func UndoTarget(ctx context.Context, versions state.SecretVersionStore, revisions state.ConfigRevisionStore, accountID, appID, scope, key, current string) (*state.SecretVersion, int64, *api.Problem) {
	list, err := versions.ListAppSecretVersions(ctx, accountID, appID, scope, key)
	if err != nil {
		return nil, 0, api.ErrCapacity("could not read retained secret versions")
	}
	recorded, err := revisions.ListConfigRevisions(ctx, appID, scope, api.ConfigRevisionsRetained)
	if err != nil {
		return nil, 0, api.ErrCapacity("could not read config history")
	}
	for i := range list {
		if list[i].ValueHash == "" || list[i].ValueHash == current {
			continue
		}
		for _, rev := range recorded {
			if rev.Secrets[key].ValueHash == list[i].ValueHash {
				return &list[i], rev.Revision, nil
			}
		}
	}
	return nil, 0, api.ErrSecretVersionNotRetained(key)
}

// SweepInterval is how often RunSweeper deletes expired versions.
const SweepInterval = time.Hour

// RunSweeper deletes retained secret versions older than
// state.SecretVersionRetention every SweepInterval until ctx ends (§2). The
// recording trigger keeps at most 10 per key; this bounds their age,
// including keys that never change again.
func RunSweeper(ctx context.Context, store state.SecretVersionStore, warn func(string, ...any)) {
	ticker := time.NewTicker(SweepInterval)
	defer ticker.Stop()
	for {
		Sweep(ctx, store, time.Now().UTC(), warn)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Sweep deletes expired versions in batches until a batch comes back short.
func Sweep(ctx context.Context, store state.SecretVersionStore, now time.Time, warn func(string, ...any)) {
	before := now.Add(-state.SecretVersionRetention)
	for ctx.Err() == nil {
		n, err := store.SweepSecretVersions(ctx, before)
		if err != nil {
			if ctx.Err() == nil {
				warn("secret version sweep failed", "err", err)
			}
			return
		}
		if n < 1000 {
			return
		}
	}
}
