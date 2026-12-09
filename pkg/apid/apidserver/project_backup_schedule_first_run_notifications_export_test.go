package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) SweepBackupScheduleFirstRunNotifications(ctx context.Context, now time.Time) {
	s.sweepBackupScheduleFirstRunNotifications(ctx, s.store.(state.ProjectBackupScheduleFirstRunNotificationStore), func() time.Time { return now })
}
