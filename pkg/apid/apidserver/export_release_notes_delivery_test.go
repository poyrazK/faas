package apidserver

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// SendDueReleaseNotes runs one pass of the release notes delivery worker.
func SendDueReleaseNotes(ctx context.Context, e TestEnv, now time.Time) {
	e.s.sendDueReleaseNotes(ctx, e.s.store.(state.ReleaseNotesDeliveryStore), now)
}
