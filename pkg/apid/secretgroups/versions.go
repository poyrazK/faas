// adr: 20261130214124
package secretgroups

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Versions lists a key's retained earlier values, newest first
// (ADR-20261130214124 §7). Values are never returned.
func (s Service) Versions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	name, key := r.PathValue("name"), r.PathValue("key")
	groups, versions, ok := s.versionStores(w, key)
	if !ok {
		return
	}
	current, found, err := currentValue(r, groups, owner, name, key)
	if err != nil {
		writeStoreProblem(w, err, name, "")
		return
	}
	list, err := versions.ListSecretGroupValueVersions(r.Context(), owner.ID, name, key)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read retained secret versions"))
		return
	}
	out := api.SecretGroupValueVersionsResponse{Group: name, Key: key, Versions: make([]api.SecretGroupValueVersion, 0, len(list))}
	if found {
		value := s.valueToAPI(owner, current)
		out.Current = &value
	}
	for _, v := range list {
		out.Versions = append(out.Versions, s.versionToAPI(owner, v))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// Undo restores the newest retained value of a key that differs from its
// current one, so every app the group reaches gets it on its next boot. The
// stored envelope is copied back; nothing is opened. The replaced value is
// itself retained, so a second undo swaps back to it: undo toggles between
// the last two values, and `history` plus a set reaches older ones.
func (s Service) Undo(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	name, key := r.PathValue("name"), r.PathValue("key")
	groups, versions, ok := s.versionStores(w, key)
	if !ok {
		return
	}
	// A key a sync owns changes only in the provider, whatever it retains.
	if problem := s.syncedKeyProblem(r.Context(), owner, name, key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	current, found, err := currentValue(r, groups, owner, name, key)
	if err != nil {
		writeStoreProblem(w, err, name, "")
		return
	}
	list, err := versions.ListSecretGroupValueVersions(r.Context(), owner.ID, name, key)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read retained secret versions"))
		return
	}
	pick, ok := undoTarget(list, current, found)
	if !ok {
		api.WriteProblem(w, api.ErrSecretVersionNotRetained(key).WithHint("Set the value again with `gregale secret-group set`."))
		return
	}
	if gate, ok := s.Host.(SealedKeyGate); ok && !found {
		// Restoring an unset key adds it back, as a set does.
		exists := func(ctx context.Context) (bool, error) { return keyExists(ctx, groups, owner, name, key) }
		if problem := gate.SealedKeyProblem(r.Context(), exists, key); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	max := owner.Limits.SecretGroupKeyCountMax
	stored, err := groups.SetSecretGroupValue(r.Context(), name, state.SecretGroupValue{AccountID: owner.ID, Key: key,
		Ciphertext: pick.Ciphertext, Kid: pick.Kid, ValueHash: pick.ValueHash}, max)
	if errors.Is(err, state.ErrSecretGroupKeyLimit) {
		api.WriteProblem(w, api.ErrPlanLimitSecretGroupKeys(owner.Limits, keyCount(r.Context(), groups, owner, name, max)))
		return
	}
	if errors.Is(err, state.ErrConflict) {
		// The kept envelope is copied as stored; once its sealing key is
		// retired no retry can store it again.
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Earlier value cannot be restored",
			"the earlier value of "+key+" is sealed under a retired key and can no longer be restored").
			WithHint("Set the value again with `gregale secret-group set`."))
		return
	}
	if err != nil {
		writeStoreProblem(w, err, name, "")
		return
	}
	s.audit(r.Context(), "secret_group.value_undone", owner, name, map[string]any{
		"key": key, "version": stored.SecretVersion, "restored_version": pick.SecretVersion, "kid": stored.Kid,
	})
	httpkit.WriteJSON(w, http.StatusOK, api.SecretGroupValueUndoResponse{Group: name, Value: s.valueToAPI(owner, stored),
		Restored: s.versionToAPI(owner, pick)})
}

// undoTarget is the newest retained version whose value differs from the
// current one; with the key unset, the newest retained version.
func undoTarget(list []state.SecretGroupValueVersion, current state.SecretGroupValue, found bool) (state.SecretGroupValueVersion, bool) {
	for _, v := range list {
		if !found || v.ValueHash != current.ValueHash {
			return v, true
		}
	}
	return state.SecretGroupValueVersion{}, false
}

// currentValue reads the key's live value; a missing group is ErrNotFound,
// a missing key is found=false.
func currentValue(r *http.Request, groups state.SecretGroupStore, owner Owner, name, key string) (state.SecretGroupValue, bool, error) {
	values, err := groups.ListSecretGroupValues(r.Context(), owner.ID, name)
	if err != nil {
		return state.SecretGroupValue{}, false, err
	}
	for _, v := range values {
		if v.Key == key {
			return v, true, nil
		}
	}
	return state.SecretGroupValue{}, false, nil
}

func (s Service) versionStores(w http.ResponseWriter, key string) (state.SecretGroupStore, state.SecretGroupVersionStore, bool) {
	if problem := api.ValidateSecretKey(key); problem != nil {
		api.WriteProblem(w, problem)
		return nil, nil, false
	}
	groups, ok := s.store(w)
	if !ok {
		return nil, nil, false
	}
	versions, ok := s.Host.Store().(state.SecretGroupVersionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("secret history is unavailable"))
	}
	return groups, versions, ok
}

func (s Service) versionToAPI(owner Owner, v state.SecretGroupValueVersion) api.SecretGroupValueVersion {
	return api.SecretGroupValueVersion{Version: v.SecretVersion, Kid: v.Kid, ValueHash: s.Host.DisplayValueHash(owner.ID, v.ValueHash),
		ReplacedBy: v.ReplacedBy, ReplacedAt: v.ReplacedAt.UTC().Format(time.RFC3339Nano)}
}

// PurgeHistory serves DELETE …/values/{key}/versions (ADR-20261128195037,
// amendment 2026-12-07): it destroys every retained earlier value of a key
// and leaves the current value, so a leaked value goes without unsetting the
// key linked apps still read.
func (s Service) PurgeHistory(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	name, key := r.PathValue("name"), r.PathValue("key")
	groups, versions, ok := s.versionStores(w, key)
	if !ok {
		return
	}
	if !groupExists(r, groups, owner, name) {
		writeStoreProblem(w, state.ErrNotFound, name, "")
		return
	}
	purged, err := versions.PurgeSecretGroupValueVersions(r.Context(), owner.ID, name, key)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not purge the key's retained versions; retry"))
		return
	}
	s.audit(r.Context(), "secret_group.history_purged", owner, name, map[string]any{"key": key, "versions": purged})
	httpkit.WriteJSON(w, http.StatusOK, api.SecretHistoryPurgeResponse{Group: name, Key: key, Purged: purged})
}
