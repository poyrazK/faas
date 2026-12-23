package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/projectsecrets"
	"github.com/onebox-faas/faas/pkg/state"
)

// projectSecretsHost adapts *server to projectsecrets.Host (ADR-1139). It
// reads server fields at call time, so tests that swap s.store behave as
// they do for the other surfaces.
type projectSecretsHost struct{ s *server }

var _ projectsecrets.Host = projectSecretsHost{}

func (h projectSecretsHost) Store() state.Store { return h.s.store }

func (h projectSecretsHost) EmitAudit(ctx context.Context, kind string, accountID *string, data map[string]any) {
	h.s.audit.Emit(ctx, kind, accountID, data)
}

func (h projectSecretsHost) Seal(accountID, key, value string, maxBytes int) (projectsecrets.Sealed, *api.Problem) {
	ciphertext, kid, valueHash, problem := h.s.sealSecretValue("project secret", accountID, key, value, maxBytes)
	return projectsecrets.Sealed{Ciphertext: ciphertext, Kid: kid, ValueHash: valueHash}, problem
}

// DisplayValueHash re-keys a stored fingerprint per owner for responses
// (bug hunt 2026-10-28 H37).
func (h projectSecretsHost) DisplayValueHash(ownerID, stored string) string {
	return displayValueHash(ownerID, stored)
}

// ProtectedConfigProblem refuses a shared-secret value written into a
// protected environment other than production (ADR-20261019071733
// amendment 11).
func (h projectSecretsHost) ProtectedConfigProblem(ctx context.Context, accountID, projectID, environment string) *api.Problem {
	return protectedEnvironmentConfigProblem(ctx, h.s.store, accountID, projectID, environment)
}

var _ projectsecrets.ProtectedConfigGuard = projectSecretsHost{}

// SealedKeyProblem refuses a new lower-case sealed key until the runtime
// rollout flag is on (ADR-20261128195037).
func (h projectSecretsHost) SealedKeyProblem(ctx context.Context, exists func(context.Context) (bool, error), key string) *api.Problem {
	return h.s.sealedKeyCaseProblem(ctx, exists, key)
}

var _ projectsecrets.SealedKeyGate = projectSecretsHost{}

// SyncedKeyProblem refuses a hand edit of a key a secret sync owns in the
// environment (ADR-20261218082208 §4).
func (h projectSecretsHost) SyncedKeyProblem(ctx context.Context, environmentID, key string) *api.Problem {
	return h.s.secretSyncedTargetProblem(ctx, state.SecretSyncProjectEnvironmentTarget(environmentID), key)
}

var _ projectsecrets.SyncedKeyGuard = projectSecretsHost{}

// SyncedKeys names the environment's synced keys for list's synced_by.
func (h projectSecretsHost) SyncedKeys(ctx context.Context, environmentID string) map[string]string {
	return h.s.secretSyncedTargetKeys(ctx, state.SecretSyncProjectEnvironmentTarget(environmentID))
}

var _ projectsecrets.SyncedKeyLister = projectSecretsHost{}

func (s *server) projectSecrets() projectsecrets.Service {
	return projectsecrets.Service{Host: projectSecretsHost{s}}
}
