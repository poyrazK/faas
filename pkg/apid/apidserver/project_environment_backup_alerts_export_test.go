package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) SweepEnvironmentBackupAlerts(ctx context.Context, now time.Time) {
	s.sweepEnvironmentBackupAlerts(ctx, s.store.(state.ProjectEnvironmentBackupAlertStore), func() time.Time { return now })
}
