package apidserver

import (
	"context"
	"strings"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
)

// sealedKeyCaseProblem refuses a sealed value under a new key with lower-case
// letters until an operator turns on mixed_case_secret_keys_enabled
// (ADR-20261128195037, review rounds 5 and 6): release N-1 runtime units
// refuse to open such an envelope. Only new keys are refused, so a key that
// already exists can still be rotated, undone or removed with the flag off.
func (s *server) sealedKeyCaseProblem(ctx context.Context, exists func(context.Context) (bool, error), key string) *api.Problem {
	if !strings.ContainsFunc(key, unicode.IsLower) || s.runtimeBool(runtimeConfigMixedCaseSecretKeys, false) {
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

// newAppSealedKeyProblem applies sealedKeyCaseProblem to an app scope.
func (s *server) newAppSealedKeyProblem(ctx context.Context, accountID, appID, scope, key string) *api.Problem {
	return s.sealedKeyCaseProblem(ctx, func(ctx context.Context) (bool, error) {
		return s.secretExistsInScope(ctx, accountID, appID, scope, key)
	}, key)
}
