package apidserver

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/secretgroups"
	"github.com/onebox-faas/faas/pkg/state"
)

// secretGroupsHost adapts *server to secretgroups.Host (ADR-20261130214124).
// It reads server fields at call time, so tests that swap s.store behave as
// they do for the other surfaces.
type secretGroupsHost struct{ s *server }

var (
	_ secretgroups.Host          = secretGroupsHost{}
	_ secretgroups.SealedKeyGate = secretGroupsHost{}
)

func (h secretGroupsHost) Store() state.Store { return h.s.store }

func (h secretGroupsHost) EmitAudit(ctx context.Context, kind string, accountID *string, data map[string]any) {
	h.s.audit.Emit(ctx, kind, accountID, data)
}

func (h secretGroupsHost) Seal(ownerID, key, value string, maxBytes int) (secretgroups.Sealed, *api.Problem) {
	ciphertext, kid, valueHash, problem := h.s.sealSecretValue("secret group value", ownerID, key, value, maxBytes)
	return secretgroups.Sealed{Ciphertext: ciphertext, Kid: kid, ValueHash: valueHash}, problem
}

func (h secretGroupsHost) DisplayValueHash(ownerID, stored string) string {
	return displayValueHash(ownerID, stored)
}

// SealedKeyProblem refuses a new lower-case sealed key until the runtime
// rollout flag is on (ADR-20261128195037).
func (h secretGroupsHost) SealedKeyProblem(ctx context.Context, exists func(context.Context) (bool, error), key string) *api.Problem {
	return h.s.sealedKeyCaseProblem(ctx, exists, key)
}

// SyncedKeyProblem refuses a hand edit of a key a secret sync owns in the
// group (ADR-20261218082208 §4). A group that does not exist has no synced
// keys; the caller answers its own 404.
func (h secretGroupsHost) SyncedKeyProblem(ctx context.Context, ownerID, name, key string) *api.Problem {
	groups, ok := h.s.store.(state.SecretGroupStore)
	if !ok {
		return nil
	}
	group, err := groups.GetSecretGroup(ctx, ownerID, name)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return api.ErrCapacity("could not read secret syncs")
	}
	return h.s.secretSyncedTargetProblem(ctx, state.SecretSyncGroupTarget(group.ID), key)
}

var _ secretgroups.SyncedKeyGuard = secretGroupsHost{}

// SyncedKeys names the group's synced keys for synced_by.
func (h secretGroupsHost) SyncedKeys(ctx context.Context, groupID string) map[string]string {
	return h.s.secretSyncedTargetKeys(ctx, state.SecretSyncGroupTarget(groupID))
}

var _ secretgroups.SyncedKeyLister = secretGroupsHost{}

// registerSecretGroupRoutes mounts the personal and organization secret group
// routes; secretgroups.Access resolves the owner for both.
func (s *server) registerSecretGroupRoutes(mux *http.ServeMux) {
	svc := secretgroups.Service{Host: secretGroupsHost{s}}
	read := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesReadSurface...)(s.secretGroupAccess(h))))
	}
	write := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesSecretsWriteSurface...)(s.secretGroupAccess(h))))
	}
	mux.HandleFunc("GET /v1/secret-groups", read(svc.List))
	mux.HandleFunc("POST /v1/secret-groups", write(svc.Create))
	mux.HandleFunc("GET /v1/secret-groups/{name}", read(svc.Get))
	mux.HandleFunc("DELETE /v1/secret-groups/{name}", write(svc.Delete))
	mux.HandleFunc("PUT /v1/secret-groups/{name}/values/{key}", write(svc.SetValue))
	mux.HandleFunc("POST /v1/secret-groups/{name}/values/{key}/rotate", write(svc.RotateValue))
	mux.HandleFunc("DELETE /v1/secret-groups/{name}/values/{key}", write(svc.DeleteValue))
	mux.HandleFunc("GET /v1/secret-groups/{name}/values/{key}/versions", read(svc.Versions))
	mux.HandleFunc("DELETE /v1/secret-groups/{name}/values/{key}/versions", write(svc.PurgeHistory))
	mux.HandleFunc("POST /v1/secret-groups/{name}/values/{key}/undo", write(svc.Undo))
	mux.HandleFunc("GET /v1/secret-groups/{name}/links", read(svc.Links))
	mux.HandleFunc("GET /v1/secret-groups/{name}/reach", read(svc.Reach))
	mux.HandleFunc("POST /v1/secret-groups/{name}/links", write(svc.Link))
	mux.HandleFunc("DELETE /v1/secret-groups/{name}/links/{link}", write(svc.Unlink))
	mux.HandleFunc("GET /v1/orgs/{organization}/secret-groups", read(svc.List))
	mux.HandleFunc("POST /v1/orgs/{organization}/secret-groups", write(svc.Create))
	mux.HandleFunc("GET /v1/orgs/{organization}/secret-groups/{name}", read(svc.Get))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/secret-groups/{name}", write(svc.Delete))
	mux.HandleFunc("PUT /v1/orgs/{organization}/secret-groups/{name}/values/{key}", write(svc.SetValue))
	mux.HandleFunc("POST /v1/orgs/{organization}/secret-groups/{name}/values/{key}/rotate", write(svc.RotateValue))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/secret-groups/{name}/values/{key}", write(svc.DeleteValue))
	mux.HandleFunc("GET /v1/orgs/{organization}/secret-groups/{name}/values/{key}/versions", read(svc.Versions))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/secret-groups/{name}/values/{key}/versions", write(svc.PurgeHistory))
	mux.HandleFunc("POST /v1/orgs/{organization}/secret-groups/{name}/values/{key}/undo", write(svc.Undo))
	mux.HandleFunc("GET /v1/orgs/{organization}/secret-groups/{name}/links", read(svc.Links))
	mux.HandleFunc("GET /v1/orgs/{organization}/secret-groups/{name}/reach", read(svc.Reach))
	mux.HandleFunc("POST /v1/orgs/{organization}/secret-groups/{name}/links", write(svc.Link))
	mux.HandleFunc("DELETE /v1/orgs/{organization}/secret-groups/{name}/links/{link}", write(svc.Unlink))
}

func (s *server) secretGroupAccess(next accountHandler) accountHandler {
	return accountHandler(secretgroups.Access(s.store, loadOrgAuditFrom(s.audit), func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		next(w, r, acct)
	}))
}
