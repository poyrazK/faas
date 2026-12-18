package consumercreds

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Hosted page links (ADR-20261206150000 §2). The token names the app and
// consumer and expires; it opens only that consumer's credentials page and
// grants no API access. The gateway puts the link in its "credential
// required" refusal, so MCP clients that support URL elicitation open it.

const (
	linkTokenPrefix = "ccr1"
	linkKeyInfo     = "gregale consumer credentials v1"
)

var errLinkToken = errors.New("consumercreds: invalid link token")

// LinkKey derives the link key from secret, apid's session binding key, so
// every apid replica verifies every replica's links.
func LinkKey(secret []byte) ([]byte, error) {
	if len(secret) < 32 {
		return nil, errors.New("consumercreds: link signing secret must be at least 32 bytes")
	}
	return hkdf.Key(sha256.New, secret, nil, linkKeyInfo, 32)
}

type linkClaims struct {
	AppID      string `json:"p"`
	ConsumerID string `json:"c"`
	Expires    int64  `json:"x"`
}

func (s *Service) sign(c linkClaims) (string, error) {
	if len(s.LinkKey) == 0 {
		return "", errors.New("consumercreds: no link key")
	}
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := linkTokenPrefix + "." + base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, s.LinkKey)
	mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (s *Service) verify(token string) (linkClaims, error) {
	parts := strings.Split(token, ".")
	if len(s.LinkKey) == 0 || len(parts) != 3 || parts[0] != linkTokenPrefix {
		return linkClaims{}, errLinkToken
	}
	mac := hmac.New(sha256.New, s.LinkKey)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return linkClaims{}, errLinkToken
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return linkClaims{}, errLinkToken
	}
	var c linkClaims
	if json.Unmarshal(body, &c) != nil || c.AppID == "" || c.ConsumerID == "" || !time.Unix(c.Expires, 0).After(s.now()) {
		return linkClaims{}, errLinkToken
	}
	return c, nil
}

func (s *Service) pageURL(slug string) string {
	return s.Host.PublicOrigin() + "/v1/consumer-signup/" + url.PathEscape(slug) + "/credentials"
}

func (s *Service) link(app state.App, consumerID string) (string, time.Time, error) {
	expires := s.now().Add(api.ConsumerCredentialLinkTTL)
	token, err := s.sign(linkClaims{AppID: app.ID, ConsumerID: consumerID, Expires: expires.Unix()})
	if err != nil {
		return "", time.Time{}, err
	}
	return s.pageURL(app.Slug) + "?token=" + url.QueryEscape(token), expires, nil
}

// Link returns the credentials page URL for an active consumer of app, for
// the gateway's refusal, or "" when the app declares no fields or the
// consumer is not its active customer.
func (s *Service) Link(ctx context.Context, accountID, appID, consumerID string) (string, time.Time, error) {
	st, ok := s.Host.Store().(state.ConsumerCredentialStore)
	if !ok || len(s.LinkKey) == 0 {
		return "", time.Time{}, nil
	}
	app, err := s.Host.Store().AppByID(ctx, appID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && app.AccountID != accountID) {
		return "", time.Time{}, state.ErrNotFound
	}
	if err != nil {
		return "", time.Time{}, err
	}
	fields, err := st.ListConsumerCredentialFields(ctx, accountID, appID)
	if err != nil || len(fields) == 0 {
		return "", time.Time{}, err
	}
	consumer, err := s.Host.Store().GetAPIConsumerByID(ctx, accountID, consumerID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && (consumer.AppID != appID || !consumer.Active())) {
		return "", time.Time{}, nil
	}
	if err != nil {
		return "", time.Time{}, err
	}
	return s.link(app, consumerID)
}

// pageCaller verifies a page token for the route's app. On false it has
// written the problem.
func (s *Service) pageCaller(w http.ResponseWriter, r *http.Request, token string) (caller, bool) {
	if !s.allow("ip:" + s.Host.ClientIP(r)) {
		rateLimited(w)
		return caller{}, false
	}
	ctx := r.Context()
	app, err := s.Host.Store().AppBySlug(ctx, r.PathValue("slug"))
	claims, terr := s.verify(token)
	if err != nil || terr != nil || claims.AppID != app.ID {
		linkInvalid(w)
		return caller{}, false
	}
	consumer, err := s.Host.Store().GetAPIConsumerByID(ctx, app.AccountID, claims.ConsumerID)
	if err != nil || consumer.AppID != app.ID || !consumer.Active() {
		linkInvalid(w)
		return caller{}, false
	}
	return caller{app: app, consumer: consumer}, true
}

func linkInvalid(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Link invalid",
		"this credentials link is invalid or expired; call the tool again for a new one"))
}

//go:embed credentials.html
var pageHTML []byte

//go:embed credentials.js
var pageJS []byte

// Page serves the hosted page. It reads the token from its own URL and talks
// to the JSON endpoints below; the HTML itself names no consumer.
func (s *Service) Page(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; form-action 'none'; frame-ancestors 'none'; base-uri 'none'")
	_, _ = w.Write(pageHTML)
}

// Script serves the page's script.
func (s *Service) Script(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(pageJS)
}

// PageState answers GET /v1/consumer-signup/{slug}/credentials/state?token=.
func (s *Service) PageState(w http.ResponseWriter, r *http.Request) {
	c, ok := s.pageCaller(w, r, r.URL.Query().Get("token"))
	if !ok {
		return
	}
	s.writeStatuses(w, r, c, false)
}

// pageRequest is a page write: the link token, and a value for a put.
type pageRequest struct {
	Token string `json:"token"`
	Value string `json:"value,omitempty"`
}

// PagePut answers PUT /v1/consumer-signup/{slug}/credentials/{name}.
func (s *Service) PagePut(w http.ResponseWriter, r *http.Request) {
	var req pageRequest
	if err := httpkit.DecodeJSONSized(r, &req, requestBodyMax); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "send the link token and the value"))
		return
	}
	c, ok := s.pageCaller(w, r, req.Token)
	if !ok {
		return
	}
	st, ok := s.store(w)
	if !ok || !s.putValue(r.Context(), w, st, c.app, c.consumer, r.PathValue("name"), req.Value) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PageDelete answers DELETE /v1/consumer-signup/{slug}/credentials/{name}.
func (s *Service) PageDelete(w http.ResponseWriter, r *http.Request) {
	var req pageRequest
	if err := httpkit.DecodeJSONSized(r, &req, requestBodyMax); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "send the link token"))
		return
	}
	c, ok := s.pageCaller(w, r, req.Token)
	if !ok {
		return
	}
	st, ok := s.store(w)
	if !ok || !s.deleteValue(r.Context(), w, st, c.app, c.consumer, r.PathValue("name")) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
