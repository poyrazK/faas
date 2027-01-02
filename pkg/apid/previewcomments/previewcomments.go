// Package previewcomments puts the notes reviewers write on a preview's pages
// on its pull request (ADR-20270101170000).
package previewcomments

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/previewtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// Store is what the worker reads and records.
type Store interface {
	state.PreviewCommentStore
	AppByID(ctx context.Context, id string) (state.App, error)
}

// Worker writes the comments. Every apid runs one; the claim keeps them apart.
type Worker struct {
	Store Store
	// Account is the app's owner, whose GitHub installation comments.
	Account func(ctx context.Context, app state.App) (state.Account, error)
	// Comment writes or replaces the one comment with the marker, and is
	// previewtest.ErrNoRepository without a connected repository. Notes of
	// different apps are written at the same time.
	Comment func(ctx context.Context, acct state.Account, app state.App, number int, marker, body string) (string, error)
	Log     *slog.Logger
	Now     func() time.Time

	cleanedAt time.Time
}

// Tick writes what is due and deletes what is too old.
func (w *Worker) Tick(ctx context.Context) {
	now := w.Now()
	if now.Sub(w.cleanedAt) >= time.Hour {
		w.cleanedAt = now
		_, links := w.Store.DeleteExpiredPreviewCommentLinks(ctx, now)
		_, comments := w.Store.DeleteOldPreviewComments(ctx, now.AddDate(0, 0, -api.PreviewCommentRetentionDays))
		if err := errors.Join(links, comments); err != nil && ctx.Err() == nil {
			w.Log.Warn("preview comments: delete old ones", "err", err)
		}
	}
	claimed, err := w.Store.ClaimPreviewComments(ctx, now, now.Add(api.PreviewCommentLeaseSecs*time.Second), api.PreviewCommentBatch, api.PreviewCommentPerAppBatch)
	if err != nil {
		if ctx.Err() == nil {
			w.Log.Warn("preview comments: claim", "err", err)
		}
		return
	}
	byApp := map[string][]state.PreviewComment{}
	for _, c := range claimed {
		byApp[c.AppID] = append(byApp[c.AppID], c)
	}
	// One at a time for each app, because GitHub limits how fast an
	// installation may comment. A slow repository delays only its own app.
	var apps sync.WaitGroup
	for _, notes := range byApp {
		apps.Go(func() {
			for _, c := range notes {
				if ctx.Err() != nil {
					return
				}
				w.write(ctx, c)
			}
		})
	}
	apps.Wait()
}

func (w *Worker) write(ctx context.Context, c state.PreviewComment) {
	address, err := w.comment(ctx, c)
	due := false
	switch {
	case err == nil:
		c.GitHubURL = address
	case errors.Is(err, previewtest.ErrNoRepository), errors.Is(err, state.ErrNotFound):
	default:
		due = w.Now().Sub(c.ChangedAt) < api.PreviewCommentGitHubHours*time.Hour
		w.Log.Warn("preview comments: write on the pull request", "comment", c.ID, "again", due, "err", err)
	}
	err = w.Store.FinishPreviewCommentGitHub(ctx, c, due, w.Now().Add(api.PreviewCommentRetrySecs*time.Second))
	// ErrNotFound: somebody resolved the note meanwhile, so it is due again.
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		w.Log.Warn("preview comments: record the pull request comment", "comment", c.ID, "err", err)
	}
}

func (w *Worker) comment(ctx context.Context, c state.PreviewComment) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, api.PreviewCommentWriteSecs*time.Second)
	defer cancel()
	app, err := w.Store.AppByID(ctx, c.AppID)
	if err != nil {
		return "", fmt.Errorf("read app: %w", err)
	}
	acct, err := w.Account(ctx, app)
	if err != nil {
		return "", fmt.Errorf("read account: %w", err)
	}
	view := View(c, app.Slug)
	// The pull request can be public.
	view.ResolvedBy = DisplayName(view.ResolvedBy)
	return w.Comment(ctx, acct, app, c.PullRequest, "preview-comment-"+c.ID, view.Markdown())
}

// DisplayName is how reviewers and a pull request see the actor: without the
// domain of an email address or the ID of a key.
func DisplayName(actor string) string {
	if strings.HasPrefix(actor, "api_key:") {
		return "an API key"
	}
	name, _, email := strings.Cut(actor, "@")
	if !email || name == "" {
		return "a team member"
	}
	return name
}

// View is c for the API.
func View(c state.PreviewComment, app string) api.PreviewComment {
	return api.PreviewComment{ID: c.ID, App: app, PullRequest: c.PullRequest, State: c.State, Body: c.Body, Author: c.Author, External: c.External, Page: c.Page,
		Selector: c.Selector, ElementText: c.ElementText, XPercent: float64(c.X) / 100, YPercent: float64(c.Y) / 100, ViewportWidth: c.ViewportWidth,
		DeploymentID: c.DeploymentID, CommitSHA: c.CommitSHA, GitHubURL: c.GitHubURL, CreatedAt: c.CreatedAt, ResolvedBy: c.ResolvedBy, ResolvedAt: c.ResolvedAt}
}
