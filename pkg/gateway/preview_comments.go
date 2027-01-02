package gateway

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/previewaccess"
	"github.com/onebox-faas/faas/pkg/state"
)

// Comments on preview pages (ADR-20270101170000). A page on the preview's own
// host shows the preview in a frame, so it can read which element a reviewer
// clicked and nothing is added to the app's pages.

var (
	//go:embed preview_comments.html
	previewCommentsHTML string
	//go:embed preview_comments.js
	previewCommentsJS string
	//go:embed preview_comments.css
	previewCommentsCSS string

	previewCommentsPage = strings.NewReplacer("{{style}}", previewCommentsCSS, "{{script}}", previewCommentsJS).Replace(previewCommentsHTML)
	previewCommentsCSP  = "default-src 'none'; script-src 'sha256-" + cspHash(previewCommentsJS) + "'; style-src 'sha256-" + cspHash(previewCommentsCSS) +
		"'; connect-src 'self'; frame-src 'self'; frame-ancestors 'none'; form-action 'none'; base-uri 'none'"
)

func cspHash(s string) string {
	digest := sha256.Sum256([]byte(s))
	return base64.StdEncoding.EncodeToString(digest[:])
}

// WithPreviewComments lets reviewers comment on previews.
func (h *Handler) WithPreviewComments(gate state.PreviewCommentGate) *Handler {
	h.previewComments = gate
	return h
}

func isPreviewCommentsPath(path string) bool {
	rest, ok := strings.CutPrefix(path, previewaccess.CommentsPath)
	return ok && (rest == "" || rest == "/session" || rest == "/comments")
}

// previewCommentsHost says whether r asks for one release at its own address.
func previewCommentsHost(r *http.Request, app App) bool {
	_, slug, ok := hostidentity.DeploymentScopeFromHost(hostidentity.DeploySuffix(), hostname(r.Host))
	return ok && slug == app.Slug && app.PinnedDeploymentID != "" &&
		api.NormalizeAppVisibility(app.Visibility) == api.AppVisibilityPublic && app.AppProtocol != api.AppProtocolGRPC
}

func (h *Handler) servePreviewComments(w http.ResponseWriter, r *http.Request, app App, token string) {
	setPreviewBrowserHeaders(w.Header())
	rest := strings.TrimPrefix(r.URL.Path, previewaccess.CommentsPath)
	switch {
	case h.previewComments == nil:
		api.WriteProblem(w, api.ErrCapacity("preview comments are unavailable"))
	case !previewCommentsHost(r, app):
		api.WriteProblem(w, api.ErrPreviewCommentLinkInvalid())
	case rest == "" && (r.Method == http.MethodGet || r.Method == http.MethodHead):
		w.Header().Set("Content-Security-Policy", previewCommentsCSP)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, previewCommentsPage)
		}
	case rest == "/session" && r.Method == http.MethodPost:
		h.openPreviewComments(w, r, app)
	case rest == "/comments" && r.Method == http.MethodGet:
		h.listPreviewComments(w, r, app, token)
	case rest == "/comments" && r.Method == http.MethodPost:
		h.addPreviewComment(w, r, app, token)
	default:
		api.WriteProblem(w, api.NewProblem(http.StatusMethodNotAllowed, api.CodeMethodNotAllowed, "Method not allowed", "open the comment link in a browser"))
	}
}

// previewCommentLink answers the link token belongs to, or writes why not.
func (h *Handler) previewCommentLink(w http.ResponseWriter, r *http.Request, app App, token string) (state.PreviewCommentLink, bool) {
	digest := previewaccess.TokenDigest(token)
	if digest == "" {
		api.WriteProblem(w, api.ErrPreviewCommentLinkInvalid())
		return state.PreviewCommentLink{}, false
	}
	link, err := h.previewComments.AuthorizePreviewCommentLink(r.Context(), app.ID, app.PinnedDeploymentID, digest, time.Now().UTC())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrPreviewCommentLinkInvalid())
		return link, false
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not check the comment link"))
		return link, false
	}
	return link, true
}

// decodePreviewComment reads a JSON body the preview's own page sent.
func decodePreviewComment(w http.ResponseWriter, r *http.Request, v any) bool {
	origin := r.Header.Get("Origin")
	if origin != "" && origin != "https://"+r.Host || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		api.WriteProblem(w, api.ErrPreviewCommentLinkInvalid())
		return false
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		api.WriteProblem(w, api.ErrValidation("the request is not valid JSON"))
		return false
	}
	return true
}

// openPreviewComments trades the link's token for a cookie. A preview behind
// Gregale's own gate also gets the browser cookie, which opens it for GET and
// HEAD only.
func (h *Handler) openPreviewComments(w http.ResponseWriter, r *http.Request, app App) {
	var body struct {
		Token string `json:"token"`
	}
	if !decodePreviewComment(w, r, &body) {
		return
	}
	link, ok := h.previewCommentLink(w, r, app, body.Token)
	if !ok {
		return
	}
	names := []string{previewaccess.CommentCookieName}
	if previewaccess.SupportsAppGate(app.RequireAuthn, app.PublicAuth.Mode) {
		names = append(names, previewaccess.CookieName)
	}
	for _, name := range names {
		http.SetCookie(w, &http.Cookie{Name: name, Value: body.Token, Path: "/", Expires: link.ExpiresAt, Secure: true, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	}
	w.WriteHeader(http.StatusNoContent)
}

// previewCommentView is a comment as its page shows it.
type previewCommentView struct {
	ID       string  `json:"id"`
	Body     string  `json:"body"`
	Author   string  `json:"author"`
	External bool    `json:"external"`
	Page     string  `json:"page"`
	Selector string  `json:"selector"`
	X        float64 `json:"x_percent"`
	Y        float64 `json:"y_percent"`
}

func viewPreviewComment(c state.PreviewComment) previewCommentView {
	return previewCommentView{ID: c.ID, Body: c.Body, Author: c.Author, External: c.External, Page: c.Page, Selector: c.Selector, X: float64(c.X) / 100, Y: float64(c.Y) / 100}
}

func writePreviewComments(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (h *Handler) listPreviewComments(w http.ResponseWriter, r *http.Request, app App, token string) {
	link, ok := h.previewCommentLink(w, r, app, token)
	if !ok {
		return
	}
	comments, err := h.previewComments.PreviewComments(r.Context(), link.AppID, link.PullRequest, api.PreviewCommentOpen, api.PreviewCommentListMax)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read the comments"))
		return
	}
	views := make([]previewCommentView, 0, len(comments))
	for _, c := range comments {
		views = append(views, viewPreviewComment(c))
	}
	writePreviewComments(w, http.StatusOK, map[string]any{"pull_request": link.PullRequest, "external": link.External, "author": link.Author, "comments": views})
}

func (h *Handler) addPreviewComment(w http.ResponseWriter, r *http.Request, app App, token string) {
	link, ok := h.previewCommentLink(w, r, app, token)
	if !ok {
		return
	}
	var draft api.PreviewCommentDraft
	if !decodePreviewComment(w, r, &draft) {
		return
	}
	if err := draft.Normalize(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	author := link.Author
	if link.External {
		if author = draft.Author; author == "" {
			api.WriteProblem(w, api.ErrValidation("write your name, so the team knows who commented"))
			return
		}
	}
	place := state.PreviewCommentPlace{Page: draft.Page, Selector: draft.Selector, ElementText: draft.ElementText,
		X: int(math.Round(draft.XPercent * 100)), Y: int(math.Round(draft.YPercent * 100)), ViewportWidth: draft.ViewportWidth}
	c, err := h.previewComments.CreatePreviewComment(r.Context(), link, place, author, draft.Body, time.Now().UTC())
	switch {
	case errors.Is(err, state.ErrPreviewCommentsFull):
		api.WriteProblem(w, api.ErrPreviewCommentsFull())
	case err != nil:
		api.WriteProblem(w, api.ErrCapacity("could not save the comment"))
	default:
		writePreviewComments(w, http.StatusCreated, viewPreviewComment(c))
	}
}

// previewCommentFrame says whether r loads a page of the preview into the
// comment page's frame. Only the preview's own host can ask for that.
func previewCommentFrame(r *http.Request, commentCookie bool) bool {
	return commentCookie && r.Header.Get("Sec-Fetch-Dest") == "iframe" && r.Header.Get("Sec-Fetch-Site") == "same-origin"
}

// allowPreviewCommentFrame lets the preview's own host frame a page that
// forbids every frame. Other sites still cannot.
func allowPreviewCommentFrame(h http.Header) {
	if h.Get("X-Frame-Options") != "" {
		h.Set("X-Frame-Options", "SAMEORIGIN")
	}
	for i, line := range h.Values("Content-Security-Policy") {
		policies := strings.Split(line, ",")
		for j, policy := range policies {
			directives := strings.Split(policy, ";")
			for k, directive := range directives {
				if fields := strings.Fields(directive); len(fields) > 0 && strings.EqualFold(fields[0], "frame-ancestors") {
					directives[k] = " frame-ancestors 'self'"
				}
			}
			policies[j] = strings.Join(directives, ";")
		}
		h["Content-Security-Policy"][i] = strings.Join(policies, ",")
	}
}
