package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/apid/envvars"
	"github.com/onebox-faas/faas/pkg/state"
)

// runSecretVersionSweeper deletes retained secret versions older than 30
// days (ADR-20261128195037 §2; envvars.RunSweeper).
func (s *server) runSecretVersionSweeper(ctx context.Context) {
	store, ok := s.store.(state.SecretVersionStore)
	if !ok {
		return
	}
	envvars.RunSweeper(ctx, store, func(msg string, args ...any) {
		if s.log != nil {
			s.log.Warn(msg, args...)
		}
	})
}
