package consumersignup

import (
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Consumer email (ADR-20261209184217 §5). The seller turns it on per app;
// Gregale then mails the app's consumers at addresses their OAuth issuer
// verified. Every email links to an unsubscribe page whose token names the
// app and consumer; it unsubscribes that consumer from that app's email and
// grants nothing else.

const unsubscribeTokenPrefix = "ceu1"

// GetConsumerEmail answers the app's consumer email setting.
func (s *Service) GetConsumerEmail(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.consumerEmailRoute(w, r, acct)
	if !ok {
		return
	}
	on, err := store.APIConsumerEmailEnabled(r.Context(), acct.ID, app.ID)
	if !s.consumerEmailAnswered(w, err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.MCPConsumerEmailResponse{App: app.Slug, Enabled: on})
}

// PutConsumerEmail turns the app's consumer email on or off. Turning it
// on needs the server status release; turning it off never does.
func (s *Service) PutConsumerEmail(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, app, ok := s.consumerEmailRoute(w, r, acct)
	if !ok {
		return
	}
	var req api.PutMCPConsumerEmailRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || req.Enabled == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "send {\"enabled\": true|false}"))
		return
	}
	released, err := s.Host.ServerStatusReleased(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("consumer email"))
		return
	}
	if *req.Enabled && !released {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Consumer email unavailable",
			"consumer email is not enabled for this account").
			WithHint("An operator releases consumer email with MCP server status, account by account. Your credentials are not the cause."))
		return
	}
	if !s.consumerEmailAnswered(w, store.SetAPIConsumerEmail(r.Context(), acct.ID, app.ID, *req.Enabled)) {
		return
	}
	s.Host.Audit(r.Context(), "api_consumer.email_setting_set", acct.ID, map[string]any{"app_id": app.ID, "enabled": *req.Enabled})
	httpkit.WriteJSON(w, http.StatusOK, api.MCPConsumerEmailResponse{App: app.Slug, Enabled: *req.Enabled})
}

func (s *Service) consumerEmailRoute(w http.ResponseWriter, r *http.Request, acct state.Account) (state.APIConsumerEmailStore, state.App, bool) {
	store, ok := s.Host.Store().(state.APIConsumerEmailStore)
	if !ok {
		httpkit.NoSuchRoute(w)
		return nil, state.App{}, false
	}
	app, ok := s.Host.AppRoute(w, r, acct)
	return store, app, ok
}

func (s *Service) consumerEmailAnswered(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, state.ErrNotFound):
		httpkit.NotFound(w, "sign-up is not set up for this app; set it up with gregale consumers signup set first")
		return false
	case err != nil:
		api.WriteProblem(w, api.ErrInternal("could not read or save the consumer email setting"))
		return false
	}
	return true
}

// UnsubscribeURL is the link an email to consumerID of app carries, both in
// its body and in its List-Unsubscribe header (RFC 8058).
func (s *Service) UnsubscribeURL(app state.App, consumerID string, now time.Time) (string, error) {
	token, err := s.signUpgrade(unsubscribeTokenPrefix, upgradeClaims{AppID: app.ID, ConsumerID: consumerID,
		Expires: now.Add(api.ConsumerEmailUnsubscribeTTL).Unix()})
	if err != nil {
		return "", err
	}
	return s.Host.PublicOrigin() + "/v1/consumer-email/" + url.PathEscape(app.Slug) + "/unsubscribe?t=" + url.QueryEscape(token), nil
}

var unsubscribePage = template.Must(template.New("unsubscribe").Parse(`<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex"><title>Email from {{.Server}}</title></head>
<body style="font-family: system-ui, sans-serif; max-width: 32rem; margin: 3rem auto; padding: 0 1rem">
{{if .Done}}<h1>You are unsubscribed</h1>
<p>Gregale will not email you about {{.Server}} again. Your access to it has not changed.</p>
{{else if .Invalid}}<h1>This link does not work</h1>
<p>The unsubscribe link is invalid or expired. Use the link in a newer email from {{.Server}}.</p>
{{else}}<h1>Stop email about {{.Server}}?</h1>
<p>Gregale emails you when {{.Server}} changes its tools in ways that can break your calls.</p>
<form method="post"><input type="hidden" name="t" value="{{.Token}}"><button type="submit">Unsubscribe</button></form>
{{end}}</body></html>
`))

type unsubscribeView struct {
	Server, Token string
	Done, Invalid bool
}

// UnsubscribePage shows the unsubscribe button; it changes nothing, so a
// mail scanner that follows the link does not unsubscribe anyone.
func (s *Service) UnsubscribePage(w http.ResponseWriter, r *http.Request) {
	app, token, _, ok := s.unsubscribeRequest(w, r)
	if !ok {
		return
	}
	writeUnsubscribePage(w, http.StatusOK, unsubscribeView{Server: app.Slug, Token: token})
}

// Unsubscribe records the consumer's opt-out. A mail client's one-click
// POST (RFC 8058) and the page's button both land here.
func (s *Service) Unsubscribe(w http.ResponseWriter, r *http.Request) {
	app, _, claims, ok := s.unsubscribeRequest(w, r)
	if !ok {
		return
	}
	store := s.Host.Store().(state.APIConsumerEmailStore)
	err := store.OptOutAPIConsumerEmail(r.Context(), app.ID, claims.ConsumerID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		http.Error(w, "Could not unsubscribe; try again", http.StatusServiceUnavailable)
		return
	}
	// A consumer deleted since the email has nothing left to unsubscribe.
	if err == nil {
		s.Host.Audit(r.Context(), "api_consumer.email_unsubscribed", app.AccountID, map[string]any{"app_id": app.ID,
			"consumer_id": claims.ConsumerID})
	}
	writeUnsubscribePage(w, http.StatusOK, unsubscribeView{Server: app.Slug, Done: true})
}

// unsubscribeRequest verifies the token from the query or the form and
// resolves the app it names. The link lives for a year and apps can be
// renamed, so the app comes from the signed token; the slug in the path is
// only for people reading the link. Unsubscribing works whatever the app's
// sign-up or release state.
func (s *Service) unsubscribeRequest(w http.ResponseWriter, r *http.Request) (state.App, string, upgradeClaims, bool) {
	if _, ok := s.Host.Store().(state.APIConsumerEmailStore); !ok {
		httpkit.NoSuchRoute(w)
		return state.App{}, "", upgradeClaims{}, false
	}
	shown := r.PathValue("slug")
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	token := r.URL.Query().Get("t")
	if r.Method == http.MethodPost {
		if err := r.ParseForm(); err == nil && r.PostForm.Get("t") != "" {
			token = r.PostForm.Get("t")
		}
	}
	invalid := func() (state.App, string, upgradeClaims, bool) {
		writeUnsubscribePage(w, http.StatusBadRequest, unsubscribeView{Server: shown, Invalid: true})
		return state.App{}, "", upgradeClaims{}, false
	}
	if token == "" || len(token) > 1024 {
		return invalid()
	}
	claims, err := s.verifyUpgrade(unsubscribeTokenPrefix, token, time.Now())
	if err != nil {
		return invalid()
	}
	app, err := s.Host.Store().AppByID(r.Context(), claims.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return invalid()
	}
	if err != nil {
		http.Error(w, "Could not unsubscribe; try again", http.StatusServiceUnavailable)
		return state.App{}, "", upgradeClaims{}, false
	}
	return app, token, claims, true
}

func writeUnsubscribePage(w http.ResponseWriter, status int, v unsubscribeView) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'; base-uri 'none'; "+
		"form-action 'self'")
	w.WriteHeader(status)
	_ = unsubscribePage.Execute(w, v)
}
