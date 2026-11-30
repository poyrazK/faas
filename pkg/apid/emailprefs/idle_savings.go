// adr: 20261107122928 — amendment 10: the weekly idle-savings email's
// one-click unsubscribe (RFC 8058) and its way back.
//
// Package emailprefs serves the links in Gregale's own emails that change
// what a billing subject receives. The token in the link is the only
// credential: it is random, kept only as its sha256 with the week meterd
// sent it, and forgotten after api.IdleSavingDigestRetentionWeeks.
package emailprefs

import (
	"context"
	"errors"
	"html/template"
	"io"
	"log/slog"
	"net/http"
	"regexp"

	"github.com/onebox-faas/faas/pkg/state"
)

// Routes, outside OpenAPI: browsers and mailbox providers call them.
const (
	UnsubscribePath = "/v1/email/idle-savings/unsubscribe"
	ResubscribePath = "/v1/email/idle-savings/resubscribe"
)

// tokenPattern is meterd's 32 random bytes, unpadded base64url.
var tokenPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)

// maxBody bounds a one-click POST body ("List-Unsubscribe=One-Click").
const maxBody = 1024

// Store is what the handlers read and write.
type Store interface {
	OptOutIdleSavingDigestByToken(ctx context.Context, token string) (string, error)
	IdleSavingDigestSubjectByToken(ctx context.Context, token string) (string, error)
	SetIdleSavingDigestOptOut(ctx context.Context, subjectID string, optOut bool) error
}

// IdleSavings serves the idle-savings email's links.
type IdleSavings struct {
	Store Store
	Log   *slog.Logger
}

type page struct {
	Title, Text, Action, Button, Token string
}

var pageTemplate = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>{{.Title}}</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:32rem;margin:4rem auto;padding:0 1rem;color:#1a1a1a}button{font:inherit;padding:.5rem 1rem}</style>
</head><body><h1>{{.Title}}</h1><p>{{.Text}}</p>
{{if .Action}}<form method="post" action="{{.Action}}?token={{.Token}}"><button type="submit">{{.Button}}</button></form>{{end}}
</body></html>
`))

// Confirm is GET UnsubscribePath: a page that asks before stopping, since
// mail scanners open links.
func (h *IdleSavings) Confirm(w http.ResponseWriter, r *http.Request) {
	token, ok := tokenFrom(w, r)
	if !ok {
		return
	}
	renderPage(w, http.StatusOK, page{Title: "Stop the weekly idle-savings email?",
		Text:   "Gregale emails you once a week when an app could bill less by sleeping while idle or with less RAM.",
		Action: UnsubscribePath, Button: "Stop these emails", Token: token})
}

// Unsubscribe is POST UnsubscribePath: the mailbox's one-click POST or the
// confirm page's button. It turns the email off for the subject.
func (h *IdleSavings) Unsubscribe(w http.ResponseWriter, r *http.Request) {
	token, ok := tokenFrom(w, r)
	if !ok {
		return
	}
	_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxBody))
	if _, err := h.Store.OptOutIdleSavingDigestByToken(r.Context(), token); err != nil {
		h.failed(w, err)
		return
	}
	renderPage(w, http.StatusOK, page{Title: "You will not get these emails any more",
		Text:   "The weekly idle-savings email is off. `gregale debug status <app>` still shows what keeps an app awake and its memory peak.",
		Action: ResubscribePath, Button: "Send them again", Token: token})
}

// Resubscribe is POST ResubscribePath: the button on the page Unsubscribe
// shows.
func (h *IdleSavings) Resubscribe(w http.ResponseWriter, r *http.Request) {
	token, ok := tokenFrom(w, r)
	if !ok {
		return
	}
	_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxBody))
	subject, err := h.Store.IdleSavingDigestSubjectByToken(r.Context(), token)
	if err == nil {
		err = h.Store.SetIdleSavingDigestOptOut(r.Context(), subject, false)
	}
	if err != nil {
		h.failed(w, err)
		return
	}
	renderPage(w, http.StatusOK, page{Title: "The weekly idle-savings email is on",
		Text: "You will get it again when an app could bill less."})
}

func tokenFrom(w http.ResponseWriter, r *http.Request) (string, bool) {
	q := r.URL.Query()
	token := q.Get("token")
	if len(q["token"]) != 1 || !tokenPattern.MatchString(token) {
		renderPage(w, http.StatusNotFound, expired)
		return "", false
	}
	return token, true
}

var expired = page{Title: "This link has expired", Text: "Links in the idle-savings email work for a few weeks. The next email carries a fresh one."}

func (h *IdleSavings) failed(w http.ResponseWriter, err error) {
	if errors.Is(err, state.ErrNotFound) {
		renderPage(w, http.StatusNotFound, expired)
		return
	}
	if h.Log != nil {
		h.Log.Warn("idle saving email preference", "err", err)
	}
	renderPage(w, http.StatusServiceUnavailable, page{Title: "Something went wrong", Text: "Try the link again in a minute."})
}

func renderPage(w http.ResponseWriter, status int, p page) {
	hdr := w.Header()
	hdr.Set("Content-Type", "text/html; charset=utf-8")
	hdr.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	hdr.Set("Referrer-Policy", "no-referrer")
	hdr.Set("Cache-Control", "no-store")
	hdr.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = pageTemplate.Execute(w, p)
}
