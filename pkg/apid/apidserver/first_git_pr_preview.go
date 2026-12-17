package apidserver

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// Pin the current PR preview row. A fresh review can reopen a row that has
// expired, or reserve a different ID when its hostname is held by a tombstone.
// Older operation IDs keep their original row and cannot recover another release.
func (s *server) pinFirstGitPRPreview(ctx context.Context, p *firstGitPreviewPlan) *api.Problem {
	readBySlug := s.store.AppBySlug
	if store, ok := s.store.(interface {
		AppBySlugIncludingDeleted(context.Context, string) (state.App, error)
	}); ok {
		readBySlug = store.AppBySlugIncludingDeleted
	}
	app, err := readBySlug(ctx, p.Receipt.PreviewApp)
	if errors.Is(err, state.ErrNotFound) {
		// The prior tombstone's hostname can already be released while its
		// row still holds the initial deterministic ID.
		id := p.previewID()
		if _, err := s.store.AppByID(ctx, id.String()); errors.Is(err, state.ErrNotFound) {
			return nil
		} else if err != nil {
			return api.ErrCapacity("could not review the private pull request preview")
		}
		replacement := uuid.NewSHA1(id, []byte("pull-attempt/"+p.AttemptID))
		p.PRPreviewID = &replacement
		return nil
	}
	if err != nil {
		return api.ErrCapacity("could not review the private pull request preview")
	}
	id, err := uuid.Parse(app.ID)
	if err != nil || !p.ownsPreviewApp(app) || (!app.PreviewPrivate && id != p.previewID()) {
		return api.ErrSourceRefStale("the private preview hostname is in use by another app")
	}
	if app.Status == state.AppDeleted {
		replacement := uuid.NewSHA1(id, fmt.Appendf(nil, "pull-replacement/%d", p.PR))
		p.PRPreviewID = &replacement
		return nil
	}
	p.PRPreviewID = &id
	if !p.matchesPreviewIdentity(app) || !canReopenFirstGitPRPreview(app) {
		return api.ErrSourceRefStale("the private preview is unavailable; review again after its cleanup completes")
	}
	p.ReopenPRPreview = !firstGitPreviewOpen(app, time.Now())
	return nil
}

func canReopenFirstGitPRPreview(app state.App) bool {
	return app.PreviewPrNumber > 0 && (app.PreviewPrState == state.PreviewPrStateOpen ||
		app.PreviewPrState == state.PreviewPrStateClosed || app.PreviewPrState == state.PreviewPrStateStale)
}
