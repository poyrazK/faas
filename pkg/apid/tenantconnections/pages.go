package tenantconnections

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	store "github.com/onebox-faas/faas/pkg/state/tenantconnections"
	"github.com/onebox-faas/faas/pkg/tenantoauth"
)

// The customer's side of a sign-in, on the API origin:
//
//	GET  /oauth/connect?link=…           who asks for what, and a button
//	POST /oauth/connect                  uses the link up and goes to the provider
//	GET  /oauth/connections/callback     the provider's answer
//
// The page exists so that a link sent to someone else does not silently
// connect that person's account to the sender's agent. That is also why the
// button takes no cross-site post.

// ConnectPath is the page behind a connection link.
const ConnectPath = "/oauth/connect"

const browserCookie = "gregale_connect"

var pageTemplate = template.Must(template.New("connect").Parse(`<!doctype html>
<html lang="en">
<head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"><meta name="robots" content="noindex"><title>{{if .Seller}}Connect {{.Provider}}{{else}}{{.Title}}{{end}}</title></head>
<body>
<main>
{{if .Seller}}
<h1>Connect {{.Provider}} to {{.Seller}}</h1>
<p><strong>{{.Seller}}</strong> ({{.Site}}) asks to use your {{.Provider}} account for <strong>{{.Tenant}}</strong>. Its AI agents will be able to:</p>
<ul>{{range .Access}}<li>{{.}}</li>{{end}}</ul>
<p>Continue only if you came here from {{.Seller}} yourself. If someone sent you this link, close this page.</p>
<form method="post" action="{{.Action}}">
<input type="hidden" name="link" value="{{.Link}}">
<button type="submit">Continue to {{.Provider}}</button>
</form>
<p>Gregale runs {{.Seller}}'s agents and stores this access encrypted. {{.Seller}} can remove it, and so can you in {{.Provider}}'s settings.</p>
{{else}}
<h1>{{.Title}}</h1>
<p>{{.Message}}</p>
{{end}}
</main>
</body>
</html>
`))

type page struct {
	Title, Message                               string
	Provider, Seller, Site, Tenant, Link, Action string
	Access                                       []string
}

// render writes a page that cannot be framed, cached or run scripts.
// formTo is where the form's redirect may lead, which browsers hold to the
// form-action rule too. A provider may send a signed-out customer on to
// another site at once, so any https site is allowed.
func render(w http.ResponseWriter, status int, p page, formTo string) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", strings.TrimSpace("default-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'self' "+formTo))
	w.WriteHeader(status)
	_ = pageTemplate.Execute(w, p)
}

// ended answers a link or an answer that matches no sign-in.
func ended(w http.ResponseWriter) { invalid(w, http.StatusGone) }

// malformed answers what cannot be a link or an answer. The customer reads
// the same; the status keeps it apart from a guess, which is counted.
func malformed(w http.ResponseWriter) { invalid(w, http.StatusBadRequest) }

// TooMany answers an address that sent too many links that are not valid.
func TooMany(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Retry-After", "60")
	render(w, http.StatusTooManyRequests, page{Title: "Too many attempts",
		Message: "Too many links that are not valid came from your network. Wait a minute, then reload this page."}, "")
}

func invalid(w http.ResponseWriter, status int) {
	render(w, status, page{Title: "This link is no longer valid",
		Message: "It was already used, it expired, or it was opened in another browser. Go back to the site you came from and connect again."}, "")
}

func (h *Handler) unavailable(w http.ResponseWriter, what string, err error) {
	h.Log.Error("tenant connections: "+what, "err", err)
	render(w, http.StatusServiceUnavailable, page{Title: "Connecting is not possible right now",
		Message: "Nothing was connected. Go back to the site you came from and try again in a few minutes."}, "")
}

// validSecret spares the database what cannot be a link, state or cookie.
func validSecret(s string) bool {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	return err == nil && len(raw) == 32
}

// ConnectPage handles GET /oauth/connect. It does not use the link up.
func (h *Handler) ConnectPage(w http.ResponseWriter, r *http.Request) {
	in, provider, ok := h.signIn(w, r, r.URL.Query().Get("link"))
	if !ok {
		return
	}
	render(w, http.StatusOK, page{Provider: provider.Name, Seller: in.SellerName, Site: host(in.ReturnURL), Tenant: tenantLabel(in.TenantName),
		Access: provider.Describe(in.Scopes), Link: r.URL.Query().Get("link"), Action: ConnectPath}, "https:")
}

func (h *Handler) signIn(w http.ResponseWriter, r *http.Request, link string) (store.SignIn, tenantoauth.Provider, bool) {
	if !validSecret(link) {
		malformed(w)
		return store.SignIn{}, tenantoauth.Provider{}, false
	}
	in, err := h.Store.OpenSignIn(r.Context(), link)
	if errors.Is(err, store.ErrLinkUsed) {
		ended(w)
		return store.SignIn{}, tenantoauth.Provider{}, false
	}
	provider, known := tenantoauth.ByID(in.Provider)
	if err == nil && !known {
		err = errors.New("unknown provider " + in.Provider)
	}
	if err != nil {
		h.unavailable(w, "open sign-in", err)
		return store.SignIn{}, tenantoauth.Provider{}, false
	}
	return in, provider, true
}

// Connect handles POST /oauth/connect: the customer agreed.
func (h *Handler) Connect(w http.ResponseWriter, r *http.Request) {
	if err := http.NewCrossOriginProtection().Check(r); err != nil {
		render(w, http.StatusForbidden, page{Title: "Open the link again", Message: "This request came from another site. Open the connection link and use the button on its page."}, "")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	link := r.PostFormValue("link")
	in, provider, ok := h.signIn(w, r, link)
	if !ok {
		return
	}
	// The browser keeps the PKCE verifier: apid could not open a sealed one,
	// and the code is worthless without it.
	verifier, attempt := secret(), secret()
	if err := h.Store.BeginSignIn(r.Context(), link, attempt, verifier); errors.Is(err, store.ErrLinkUsed) {
		ended(w)
		return
	} else if err != nil {
		h.unavailable(w, "begin sign-in", err)
		return
	}
	h.setCookie(w, verifier, api.TenantConnectionStartTTLSec)
	sum := sha256.Sum256([]byte(verifier))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, provider.Authorize(in.ClientID, h.redirectURI(), attempt, base64.RawURLEncoding.EncodeToString(sum[:]), in.Scopes), http.StatusSeeOther)
}

// Callback handles GET /oauth/connections/callback.
func (h *Handler) Callback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	cookie, err := r.Cookie(h.cookieName())
	if err != nil || !validSecret(cookie.Value) || !validSecret(q.Get("state")) {
		malformed(w)
		return
	}
	var back store.Returned
	code := q.Get("code")
	switch {
	case q.Get("error") != "" || code == "":
		// The provider's own words are not kept: anyone can write the URL.
		reason := "provider_error"
		if q.Get("error") == "access_denied" {
			reason = "access_denied"
		}
		back, err = h.Store.RefuseSignIn(r.Context(), q.Get("state"), cookie.Value, reason)
	case len(code) > 4096 || !visible(code):
		back, err = h.Store.RefuseSignIn(r.Context(), q.Get("state"), cookie.Value, "provider_error")
	default:
		back, err = h.receive(r.Context(), q.Get("state"), cookie.Value, code)
	}
	if errors.Is(err, store.ErrLinkUsed) {
		ended(w)
		return
	}
	if err != nil {
		h.unavailable(w, "receive sign-in", err)
		return
	}
	h.setCookie(w, "", -1)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	http.Redirect(w, r, h.returnTo(r.Context(), back), http.StatusSeeOther)
}

func (h *Handler) receive(ctx context.Context, state, verifier, code string) (store.Returned, error) {
	to, err := h.Recipients()
	if err != nil {
		return store.Returned{}, err
	}
	sealed, err := tenantoauth.SealCode(to, tenantoauth.Code{Code: code, Verifier: verifier, RedirectURI: h.redirectURI()})
	if err != nil {
		return store.Returned{}, err
	}
	return h.Store.ReceiveCode(ctx, state, verifier, sealed)
}

// returnTo is the seller's page with the outcome, once outboundd has one.
// The seller should read the connection through the API: a query can be
// forged.
func (h *Handler) returnTo(ctx context.Context, back store.Returned) string {
	wait := h.ReturnWait
	if wait == 0 {
		wait = api.TenantConnectionReturnWaitSec * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	state := store.Pending
	for state == store.Pending {
		c, err := h.Store.Connection(ctx, back.AccountID, back.ConnectionID)
		if err != nil {
			break
		}
		if state = c.State; state != store.Pending {
			break
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait / 40):
			continue
		}
		break
	}
	u, err := url.Parse(back.ReturnURL)
	if err != nil {
		return "/"
	}
	q := u.Query()
	q.Set("connection_id", back.ConnectionID)
	q.Set("connection_state", state)
	u.RawQuery = q.Encode()
	return u.String()
}

func (h *Handler) secure() bool { return strings.HasPrefix(h.Origin, "https://") }

// cookieName is host-only over https: no other host can set a __Host-
// cookie, so nobody can plant a sign-in of their own in the browser.
func (h *Handler) cookieName() string {
	if h.secure() {
		return "__Host-" + browserCookie
	}
	return browserCookie
}

func (h *Handler) setCookie(w http.ResponseWriter, value string, maxAge int) {
	// Lax, not Strict: the provider's redirect has to carry it.
	http.SetCookie(w, &http.Cookie{Name: h.cookieName(), Value: value, Path: "/", HttpOnly: true, Secure: h.secure(), SameSite: http.SameSiteLaxMode, MaxAge: maxAge})
}

// tenantLabel is the customer's name as the seller stored it, made safe to
// read: one line, without characters that hide or reorder the text around
// it. The seller's own name is checked when the client is registered.
func tenantLabel(name string) string {
	name = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case !unicode.IsPrint(r):
			return -1
		}
		return r
	}, safetext.Clean(name))
	if name = strings.Join(strings.Fields(name), " "); name == "" {
		return "your account"
	}
	if short := safetext.TruncateRunes(name, api.TenantOAuthClientNameMaxChars); short != name {
		return short + "…"
	}
	return name
}

func host(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Host
}
