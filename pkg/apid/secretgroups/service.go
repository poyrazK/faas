// Package secretgroups is apid's surface for secret groups (ADR-20261130214124):
// named sets of sealed values an owner (personal account or organization)
// shares across projects and apps. It creates, lists, reads and deletes
// groups, writes their values and links them to project environments and app
// scopes; values are write-only and every response carries metadata only.
//
// adr: 20261130214124
package secretgroups

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Sealed is one value sealed for the fleet: a single-key age envelope, the
// recipient that sealed it and the value's HMAC fingerprint.
type Sealed struct {
	Ciphertext     []byte
	Kid, ValueHash string
}

// Owner is the resource namespace a request acts on: the caller's personal
// account, or an organization that owns its resources (see Access). Limits
// are the owner's plan limits; ActorID is who acts, for audit.
type Owner struct {
	ID, ActorID string
	Limits      api.Limits
}

func ownerOf(r *http.Request, acct state.Account) Owner {
	return Owner{ID: acct.ID, ActorID: actorID(r, acct), Limits: api.MustLimitsFor(acct.Plan)}
}

// Host is what the secret groups surface needs from apid.
type Host interface {
	Store() state.Store
	EmitAudit(ctx context.Context, kind string, accountID *string, data map[string]any)
	// Seal seals key's value under ownerID, or returns the problem to answer
	// with (sealing unavailable, value over maxBytes).
	Seal(ownerID, key, value string, maxBytes int) (Sealed, *api.Problem)
	// DisplayValueHash re-keys a stored fingerprint per owner.
	DisplayValueHash(ownerID, stored string) string
}

// SealedKeyGate is the optional Host seam that refuses a sealed value under a
// new key the platform cannot deliver yet (ADR-20261128195037). exists
// reports whether the key already holds a value.
type SealedKeyGate interface {
	SealedKeyProblem(ctx context.Context, exists func(context.Context) (bool, error), key string) *api.Problem
}

// SyncedKeyGuard is the optional Host seam that refuses a hand edit of a key
// a secret sync owns in the group (ADR-20261218082208 §4).
type SyncedKeyGuard interface {
	SyncedKeyProblem(ctx context.Context, ownerID, group, key string) *api.Problem
}

// SyncedKeyLister is the optional Host seam that names the keys secret
// syncs own in a group, each with its sync's source, for synced_by.
type SyncedKeyLister interface {
	SyncedKeys(ctx context.Context, groupID string) map[string]string
}

// syncedKeyProblem asks the SyncedKeyGuard, if the Host has one.
func (s Service) syncedKeyProblem(ctx context.Context, owner Owner, group, key string) *api.Problem {
	if guard, ok := s.Host.(SyncedKeyGuard); ok {
		return guard.SyncedKeyProblem(ctx, owner.ID, group, key)
	}
	return nil
}

// Service is the secret groups surface.
type Service struct{ Host Host }

// maxBodyBytes bounds a write body: the largest plan value plus JSON framing.
const maxBodyBytes = 64 << 10

func (s Service) List(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	groups, ok := s.store(w)
	if !ok {
		return
	}
	rows, err := groups.ListSecretGroups(r.Context(), owner.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list secret groups"))
		return
	}
	out := make([]api.SecretGroup, 0, len(rows))
	for _, row := range rows {
		out = append(out, groupToAPI(row))
	}
	httpkit.WriteJSON(w, http.StatusOK, api.SecretGroupsResponse{Groups: out, Limit: owner.Limits.SecretGroupCountMax})
}

func (s Service) Create(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	var req api.CreateSecretGroupRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBodyBytes) {
		return
	}
	if !state.ValidSecretGroupName(req.Name) {
		api.WriteProblem(w, api.ErrValidation("name must be 1-40 lower-case letters, digits or dashes, starting and ending with a letter or digit"))
		return
	}
	groups, ok := s.store(w)
	if !ok {
		return
	}
	max := owner.Limits.SecretGroupCountMax
	group, err := groups.CreateSecretGroup(r.Context(), state.SecretGroup{AccountID: owner.ID, Name: req.Name, CreatedBy: owner.ActorID}, max)
	switch {
	case errors.Is(err, state.ErrSecretGroupLimit):
		observed := max
		if list, err := groups.ListSecretGroups(r.Context(), owner.ID); err == nil {
			observed = len(list)
		}
		api.WriteProblem(w, api.ErrPlanLimitSecretGroups(owner.Limits, observed))
		return
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Secret group exists", "a secret group named "+req.Name+" already exists"))
		return
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not create secret group"))
		return
	}
	s.audit(r.Context(), "secret_group.created", owner, group.Name, nil)
	httpkit.WriteJSON(w, http.StatusCreated, groupToAPI(group))
}

func (s Service) Get(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	groups, ok := s.store(w)
	if !ok {
		return
	}
	name := r.PathValue("name")
	group, err := groups.GetSecretGroup(r.Context(), owner.ID, name)
	if err != nil {
		writeStoreProblem(w, err, name, "")
		return
	}
	values, err := groups.ListSecretGroupValues(r.Context(), owner.ID, name)
	if err != nil {
		writeStoreProblem(w, err, name, "")
		return
	}
	var synced map[string]string
	if lister, ok := s.Host.(SyncedKeyLister); ok {
		synced = lister.SyncedKeys(r.Context(), group.ID)
	}
	out := make([]api.SecretGroupValue, 0, len(values))
	for _, value := range values {
		item := s.valueToAPI(owner, value)
		item.SyncedBy = synced[value.Key]
		out = append(out, item)
	}
	httpkit.WriteJSON(w, http.StatusOK, api.SecretGroupResponse{
		Group: groupToAPI(group), Values: out, KeyLimit: owner.Limits.SecretGroupKeyCountMax,
	})
}

// Delete removes a group and its values. A group that still has links is
// refused, so no app loses keys it reads unannounced.
func (s Service) Delete(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	groups, ok := s.store(w)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if err := groups.DeleteSecretGroup(r.Context(), owner.ID, name); err != nil {
		writeStoreProblem(w, err, name, "")
		return
	}
	s.audit(r.Context(), "secret_group.deleted", owner, name, nil)
	w.WriteHeader(http.StatusNoContent)
}

// SetValue creates the key or replaces its value.
func (s Service) SetValue(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.write(w, r, ownerOf(r, acct), false)
}

// RotateValue replaces an existing key's value; an unknown key is 404.
func (s Service) RotateValue(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.write(w, r, ownerOf(r, acct), true)
}

func (s Service) write(w http.ResponseWriter, r *http.Request, owner Owner, rotate bool) {
	name, key := r.PathValue("name"), r.PathValue("key")
	if problem := validKey(key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var req api.SetSecretGroupValueRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, maxBodyBytes) {
		return
	}
	if req.Value == "" {
		api.WriteProblem(w, api.ErrValidation("value is required"))
		return
	}
	groups, ok := s.store(w)
	if !ok {
		return
	}
	exists := func(ctx context.Context) (bool, error) { return keyExists(ctx, groups, owner, name, key) }
	if !s.admitKey(w, r, groups, owner, exists, name, key, rotate) {
		return
	}
	if problem := s.syncedKeyProblem(r.Context(), owner, name, key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	sealed, problem := s.Host.Seal(owner.ID, key, req.Value, owner.Limits.SecretValueMaxBytes)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	max := owner.Limits.SecretGroupKeyCountMax
	stored, err := groups.SetSecretGroupValue(r.Context(), name, state.SecretGroupValue{
		AccountID: owner.ID, Key: key, Ciphertext: sealed.Ciphertext, Kid: sealed.Kid, ValueHash: sealed.ValueHash,
		MustExist: rotate,
	}, max)
	if errors.Is(err, state.ErrSecretGroupKeyLimit) {
		api.WriteProblem(w, api.ErrPlanLimitSecretGroupKeys(owner.Limits, keyCount(r.Context(), groups, owner, name, max)))
		return
	}
	if err != nil {
		// A rotate whose key was unset after admitKey is a missing key.
		missing := ""
		if rotate && groupExists(r, groups, owner, name) {
			missing = key
		}
		writeStoreProblem(w, err, name, missing)
		return
	}
	kind := "secret_group.value_set"
	if rotate {
		kind = "secret_group.value_rotated"
	}
	s.audit(r.Context(), kind, owner, name, map[string]any{"key": key, "version": stored.SecretVersion, "kid": stored.Kid})
	httpkit.WriteJSON(w, http.StatusOK, api.SecretGroupValueResponse{Group: name, Value: s.valueToAPI(owner, stored)})
}

// admitKey answers 404 for a rotate of an unknown key (or group), and asks
// the sealed key gate before a set.
func (s Service) admitKey(w http.ResponseWriter, r *http.Request, groups state.SecretGroupStore, owner Owner, exists func(context.Context) (bool, error), name, key string, rotate bool) bool {
	if rotate {
		found, err := exists(r.Context())
		if err == nil && !found {
			err = state.ErrNotFound
			if _, missing := groups.GetSecretGroup(r.Context(), owner.ID, name); errors.Is(missing, state.ErrNotFound) {
				key = "" // the group itself is missing
			}
		}
		if err != nil {
			writeStoreProblem(w, err, name, key)
			return false
		}
		return true
	}
	if gate, ok := s.Host.(SealedKeyGate); ok {
		if problem := gate.SealedKeyProblem(r.Context(), exists, key); problem != nil {
			api.WriteProblem(w, problem)
			return false
		}
	}
	return true
}

// DeleteValue removes a key; with purge_history=true it also drops every
// retained earlier value, so undo can no longer bring it back. A purge of a
// key already removed (a retry after a failed purge) only purges.
func (s Service) DeleteValue(w http.ResponseWriter, r *http.Request, acct state.Account) {
	owner := ownerOf(r, acct)
	name, key := r.PathValue("name"), r.PathValue("key")
	if problem := api.ValidateSecretKey(key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	groups, ok := s.store(w)
	if !ok {
		return
	}
	if problem := s.syncedKeyProblem(r.Context(), owner, name, key); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	purge := r.URL.Query().Get("purge_history") == "true"
	err := groups.DeleteSecretGroupValue(r.Context(), owner.ID, name, key)
	if err == nil {
		s.audit(r.Context(), "secret_group.value_deleted", owner, name, map[string]any{"key": key})
	} else {
		group := !errors.Is(err, state.ErrNotFound) || groupExists(r, groups, owner, name)
		if !purge || !errors.Is(err, state.ErrNotFound) || !group {
			missing := key
			if !group {
				missing = "" // the group itself is missing
			}
			writeStoreProblem(w, err, name, missing)
			return
		}
	}
	if purge && !s.purgeHistory(w, r, owner, name, key) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// purgeHistory deletes a key's retained versions and audits the purge apart
// from the removal, so a failed purge never hides the removal.
func (s Service) purgeHistory(w http.ResponseWriter, r *http.Request, owner Owner, name, key string) bool {
	versions, ok := s.Host.Store().(state.SecretGroupVersionStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("secret history is unavailable; the key was removed, retry with purge_history=true"))
		return false
	}
	purged, err := versions.PurgeSecretGroupValueVersions(r.Context(), owner.ID, name, key)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("the key was removed but its history could not be purged; retry with purge_history=true"))
		return false
	}
	s.audit(r.Context(), "secret_group.history_purged", owner, name, map[string]any{"key": key, "versions": purged})
	return true
}

// keyCount is the group's key count for a limit error, max when unreadable.
func keyCount(ctx context.Context, groups state.SecretGroupStore, owner Owner, name string, max int) int {
	if values, err := groups.ListSecretGroupValues(ctx, owner.ID, name); err == nil {
		return len(values)
	}
	return max
}

func groupExists(r *http.Request, groups state.SecretGroupStore, owner Owner, name string) bool {
	_, err := groups.GetSecretGroup(r.Context(), owner.ID, name)
	return err == nil
}

func (s Service) store(w http.ResponseWriter) (state.SecretGroupStore, bool) {
	groups, ok := s.Host.Store().(state.SecretGroupStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("secret groups are unavailable"))
	}
	return groups, ok
}

func keyExists(ctx context.Context, groups state.SecretGroupStore, owner Owner, name, key string) (bool, error) {
	values, err := groups.ListSecretGroupValues(ctx, owner.ID, name)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil // the write answers 404 for the group
	}
	if err != nil {
		return false, err
	}
	for _, value := range values {
		if value.Key == key {
			return true, nil
		}
	}
	return false, nil
}

func (s Service) audit(ctx context.Context, kind string, owner Owner, name string, data map[string]any) {
	if data == nil {
		data = map[string]any{}
	}
	data["group"], data["actor_account_id"] = name, owner.ActorID
	s.Host.EmitAudit(ctx, kind, &owner.ID, data)
}

// validKey is the app secret key rule plus the platform identity names, which
// a shared value must never shadow.
func validKey(key string) *api.Problem {
	if problem := api.ValidateSecretKey(key); problem != nil {
		return problem
	}
	if api.IsPlatformIdentityEnvKey(key) {
		return api.ErrSecretInvalidKey(key + " is reserved for platform identity")
	}
	// The store refuses what api.ValidateEnvKey refuses: a mixed-case
	// spelling of a platform-provided name.
	if upper := strings.ToUpper(key); upper != key && api.PlatformProvidedEnvKey(upper) {
		return api.ErrSecretInvalidKey(upper + " is reserved for the platform in any letter case")
	}
	return nil
}

func groupToAPI(group state.SecretGroup) api.SecretGroup {
	return api.SecretGroup{
		Name: group.Name, Keys: group.KeyCount,
		CreatedAt: group.CreatedAt.UTC().Format(time.RFC3339Nano), UpdatedAt: group.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
}

func (s Service) valueToAPI(owner Owner, value state.SecretGroupValue) api.SecretGroupValue {
	return api.SecretGroupValue{
		Key: value.Key, Version: value.SecretVersion, Kid: value.Kid, ValueHash: s.Host.DisplayValueHash(owner.ID, value.ValueHash),
		CreatedAt: value.CreatedAt.UTC().Format(time.RFC3339Nano), UpdatedAt: value.UpdatedAt.UTC().Format(time.RFC3339Nano),
		ValueChangedAt: api.SecretValueChangedAt(value.ValueChangedAt, value.UpdatedAt),
	}
}

func writeStoreProblem(w http.ResponseWriter, err error, name, key string) {
	var conflict *state.SecretGroupKeyConflict
	switch {
	case errors.As(err, &conflict):
		api.WriteProblem(w, api.ErrSecretGroupKeyConflict(conflict.Key, conflict.OtherGroup))
	case errors.Is(err, state.ErrSecretGroupLinked):
		api.WriteProblem(w, api.ErrSecretGroupLinked(name))
	case errors.Is(err, state.ErrNotFound) && key != "":
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Secret group key not found", "no key "+key+" exists in secret group "+name))
	case errors.Is(err, state.ErrNotFound):
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
			"Secret group not found", "no secret group named "+name+" exists"))
	case errors.Is(err, state.ErrInvalidArgument):
		api.WriteProblem(w, api.ErrValidation("the secret group value is not valid"))
	case errors.Is(err, state.ErrConflict):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Secret could not be stored",
			"the sealing key is being retired; retry in a few seconds"))
	default:
		api.WriteProblem(w, api.ErrCapacity("could not store secret group value"))
	}
}
