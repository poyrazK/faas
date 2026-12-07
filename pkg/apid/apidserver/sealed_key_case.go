package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/envvars"
)

// sealedKeyCaseProblem applies envvars.SealedKeyCaseProblem with the hot
// runtime flag mixed_case_secret_keys_enabled (ADR-20261128195037).
func (s *server) sealedKeyCaseProblem(ctx context.Context, exists func(context.Context) (bool, error), key string) *api.Problem {
	return envvars.SealedKeyCaseProblem(ctx, s.runtimeBool(runtimeConfigMixedCaseSecretKeys, false), exists, key)
}

// newAppSealedKeyProblem applies sealedKeyCaseProblem to an app scope.
func (s *server) newAppSealedKeyProblem(ctx context.Context, accountID, appID, scope, key string) *api.Problem {
	return s.sealedKeyCaseProblem(ctx, func(ctx context.Context) (bool, error) {
		return s.secretExistsInScope(ctx, accountID, appID, scope, key)
	}, key)
}
