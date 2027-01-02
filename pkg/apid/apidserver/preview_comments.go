// adr: 20270101170000 — reviewers comment on the pages of a preview.
package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/previewcomments"
	"github.com/onebox-faas/faas/pkg/apid/visualcheck"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

func (s *server) registerPreviewCommentRoutes(mux *http.ServeMux) {
	read := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireScope(api.ScopesReadSurface...)(h))
	}
	admin := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesAdminOnly...)(h)))
	}
	deploy := func(h accountHandler) http.HandlerFunc {
		return s.authLimited(s.requireMFA(s.requireScope(api.ScopesDeployWriteSurface...)(h)))
	}
	mux.HandleFunc("POST /v1/apps/{slug}/preview-comment-links", deploy(s.createPreviewCommentLink(false)))
	mux.HandleFunc("POST /v1/apps/{slug}/preview-comment-links/external", admin(s.createPreviewCommentLink(true)))
	mux.HandleFunc("DELETE /v1/apps/{slug}/preview-comment-links", deploy(s.revokePreviewCommentLinks))
	mux.HandleFunc("GET /v1/apps/{slug}/preview-comments", read(s.listPreviewComments))
	mux.HandleFunc("PATCH /v1/apps/{slug}/preview-comments/{id}", deploy(s.updatePreviewComment))
}

func (s *server) previewCommentsApp(w http.ResponseWriter, r *http.Request, acct state.Account) (state.PreviewCommentStore, state.App, bool) {
	store, ok := optional.As[state.PreviewCommentStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("preview comments are unavailable"))
		return nil, state.App{}, false
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	return store, app, ok
}

func (s *server) previewCommentsFailure(w http.ResponseWriter, operation string, err error) {
	logCustomerFailure(s.log, operation, err)
	api.WriteProblem(w, api.ErrInternal("Gregale could not read or change the preview comments.").WithHint("Retry in a moment."))
}

// pullRequestQuery reads ?pull_request=, which is 0 when absent.
func pullRequestQuery(w http.ResponseWriter, r *http.Request) (int, bool) {
	q := r.URL.Query().Get("pull_request")
	if q == "" {
		return 0, true
	}
	n, err := strconv.ParseInt(q, 10, 32)
	if err != nil || n < 1 {
		api.WriteProblem(w, api.ErrValidation("pull_request must be the number of a pull request"))
		return 0, false
	}
	return int(n), true
}

// createPreviewCommentLink serves POST /v1/apps/{slug}/preview-comment-links,
// and with external its .../external sibling.
func (s *server) createPreviewCommentLink(external bool) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		store, app, ok := s.previewCommentsApp(w, r, acct)
		if !ok {
			return
		}
		var req api.CreatePreviewCommentLinkRequest
		if !decodeJSONLimit(w, r, &req, 4<<10) {
			return
		}
		if req.PullRequest < 1 || req.PullRequest > 1<<31-1 {
			api.WriteProblem(w, api.ErrValidation("pull_request must be the number of a pull request"))
			return
		}
		actor := releaseApprovalActorLabel(r, acct)
		link := state.PreviewCommentLink{AppID: app.ID, AccountID: app.AccountID, PullRequest: req.PullRequest, External: external, CreatedBy: actor,
			CreatedByAccountID: actorAccount(r, acct).ID}
		if !external {
			link.Author = previewcomments.DisplayName(actor)
		}
		out, p := s.newPreviewCommentLink(r.Context(), store, link)
		if p != nil {
			api.WriteProblem(w, p)
			return
		}
		s.audit.Emit(r.Context(), "preview_comment_link.created", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
			"app": app.Slug, "pull_request": req.PullRequest, "external": external, "deployment": out.DeploymentID, "actor": actor}))
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, http.StatusCreated, out)
	}
}

// newPreviewCommentLink makes the link for the newest release the pull
// request's preview serves.
func (s *server) newPreviewCommentLink(ctx context.Context, store state.PreviewCommentStore, link state.PreviewCommentLink) (api.PreviewCommentLink, *api.Problem) {
	fail := func(operation string, err error) (api.PreviewCommentLink, *api.Problem) {
		logCustomerFailure(s.log, operation, err)
		return api.PreviewCommentLink{}, api.ErrInternal("Gregale could not make the link.").WithHint("Retry in a moment.")
	}
	previews, ok := optional.As[state.PreviewTesterStore](s.store)
	if !ok || hostidentity.DeploySuffix() == "" {
		return api.PreviewCommentLink{}, api.ErrCapacity("preview comments are not available on this platform yet")
	}
	now := time.Now().UTC()
	release, err := previews.LatestPullRequestPreview(ctx, link.AppID, link.PullRequest, now)
	if errors.Is(err, state.ErrNotFound) {
		return api.PreviewCommentLink{}, api.ErrPreviewNotServing(link.PullRequest)
	} else if err != nil {
		return fail("find preview", err)
	}
	d, err := s.store.DeploymentByID(ctx, release.DeploymentID)
	if err != nil {
		return fail("read preview release", err)
	}
	preview, err := s.store.AppByID(ctx, d.AppID)
	if err != nil {
		return fail("read preview app", err)
	}
	if why := previewCommentsClosed(preview); why != "" {
		return api.PreviewCommentLink{}, api.ErrPreviewCommentsClosed(why)
	}
	address, err := s.mcpReadinessPreview(ctx, preview, d)
	if errors.Is(err, state.ErrConflict) {
		return api.PreviewCommentLink{}, api.ErrPreviewNotServing(link.PullRequest)
	} else if err != nil {
		return fail("resolve preview address", err)
	}
	token := previewaccess.NewToken()
	link.DeploymentID, link.TokenDigest, link.ExpiresAt = d.ID, previewaccess.TokenDigest(token), now.AddDate(0, 0, api.PreviewCommentLinkDays)
	if end := preview.PreviewExpiresAt; end != nil && end.Before(link.ExpiresAt) {
		link.ExpiresAt = end.UTC()
	}
	saved, err := store.CreatePreviewCommentLink(ctx, link, now)
	if err != nil {
		return fail("save preview comment link", err)
	}
	// The token is in the fragment, which browsers do not send to servers.
	return api.PreviewCommentLink{URL: address + previewaccess.CommentsPath + "#" + token, PullRequest: saved.PullRequest, DeploymentID: saved.DeploymentID,
		CommitSHA: release.CommitSHA, External: saved.External, Author: saved.Author, ExpiresAt: saved.ExpiresAt}, nil
}

// previewCommentsClosed says why reviewers' browsers cannot open app. The
// link opens a preview that asks for an API key or a password.
func previewCommentsClosed(app state.App) string {
	if app.AppProtocol == api.AppProtocolGRPC {
		return app.Slug + " serves gRPC, which has no pages"
	}
	if previewaccess.SupportsAppGate(app.RequireAuthn, app.PublicAuthMode) && !app.PlatformTenantRequired {
		app.RequireAuthn, app.PublicAuthMode = false, ""
	}
	return visualcheck.Closed(app)
}

// revokePreviewCommentLinks serves DELETE /v1/apps/{slug}/preview-comment-links.
func (s *server) revokePreviewCommentLinks(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.previewCommentsApp(w, r, acct)
	if !ok {
		return
	}
	number, ok := pullRequestQuery(w, r)
	if !ok {
		return
	}
	n, err := store.DeletePreviewCommentLinks(r.Context(), app.ID, number)
	if err != nil {
		s.previewCommentsFailure(w, "revoke preview comment links", err)
		return
	}
	s.audit.Emit(r.Context(), "preview_comment_link.revoked", &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
		"app": app.Slug, "pull_request": number, "links": n, "actor": releaseApprovalActorLabel(r, acct)}))
	writeJSON(w, http.StatusOK, api.PreviewCommentLinksRevoked{Revoked: n})
}

// listPreviewComments serves GET /v1/apps/{slug}/preview-comments.
func (s *server) listPreviewComments(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.previewCommentsApp(w, r, acct)
	if !ok {
		return
	}
	number, ok := pullRequestQuery(w, r)
	if !ok {
		return
	}
	commentState := r.URL.Query().Get("state")
	if err := (api.UpdatePreviewCommentRequest{State: commentState}).Validate(); commentState != "" && err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	comments, err := store.PreviewComments(r.Context(), app.ID, number, commentState, api.PreviewCommentListMax)
	if err != nil {
		s.previewCommentsFailure(w, "list preview comments", err)
		return
	}
	out := api.PreviewCommentList{Comments: make([]api.PreviewComment, 0, len(comments))}
	for _, c := range comments {
		out.Comments = append(out.Comments, previewcomments.View(c, app.Slug))
	}
	writeJSON(w, http.StatusOK, out)
}

// updatePreviewComment serves PATCH /v1/apps/{slug}/preview-comments/{id}. A
// comment that is in the state already answers as it is.
func (s *server) updatePreviewComment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.previewCommentsApp(w, r, acct)
	if !ok {
		return
	}
	var req api.UpdatePreviewCommentRequest
	if !decodeJSONLimit(w, r, &req, 4<<10) {
		return
	}
	if err := req.Validate(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	actor := releaseApprovalActorLabel(r, acct)
	c, err := store.SetPreviewCommentState(r.Context(), app.ID, r.PathValue("id"), req.State, actor, time.Now())
	if err == nil {
		s.audit.Emit(r.Context(), "preview_comment."+req.State, &acct.ID, appaccess.AuditData(r.Context(), map[string]any{
			"app": app.Slug, "comment": c.ID, "pull_request": c.PullRequest, "actor": actor}))
	} else if errors.Is(err, state.ErrNotFound) {
		c, err = store.PreviewComment(r.Context(), app.ID, r.PathValue("id"))
	}
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "no such preview comment")
		return
	}
	if err != nil {
		s.previewCommentsFailure(w, "change preview comment", err)
		return
	}
	writeJSON(w, http.StatusOK, previewcomments.View(c, app.Slug))
}

// runPreviewComments writes reviewers' notes on their pull requests.
func (s *server) runPreviewComments(ctx context.Context) {
	store, ok := optional.As[state.PreviewCommentStore](s.store)
	if !ok {
		return
	}
	w := &previewcomments.Worker{Store: struct {
		state.PreviewCommentStore
		visualCheckReader
	}{store, s.store}, Comment: s.commentPreviewTest, Log: s.log, Now: time.Now,
		Account: func(ctx context.Context, app state.App) (state.Account, error) {
			return state.AppResourceAccount(ctx, s.store, app)
		}}
	tick := time.NewTicker(api.PreviewCommentIntervalSecs * time.Second)
	defer tick.Stop()
	for {
		w.Tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
