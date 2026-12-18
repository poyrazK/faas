package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
)

// CloneProductionHostsForTest maps the project's production hosts to apps.
func (s *server) CloneProductionHostsForTest(ctx context.Context, op state.ProjectEnvironmentCloneOperation) (map[string]string, error) {
	return s.cloneProductionHosts(ctx, op)
}

// CloneValueFingerprintForTest fingerprints a value as app secrets are.
func CloneValueFingerprintForTest(value string) (string, error) {
	return secretbox.ValueFingerprint([]byte(value), hostHMACKeyBytes())
}
