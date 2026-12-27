package agentoffers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Signing in with the seller's Auth app (ADR-20261227203000 §5). The app only
// proves an address: the browser then gets the link an email would carry.

var (
	accessToken = regexp.MustCompile(`^[A-Za-z0-9._-]{1,8192}$`)
	// errAuthUser means the Auth app did not vouch for an address.
	errAuthUser = errors.New("agent offers: the Auth app vouches for no address")
)

// authURL is the Auth app's sign-in page, which returns to the public page;
// empty without one.
func (s *Service) authURL(ctx context.Context, acct state.Account, page agentstore.PublicPage, look state.AgentSellerPage) string {
	if page.AuthApp == "" {
		return ""
	}
	origin, err := s.Host.AuthOrigin(ctx, acct, page.AuthApp)
	if err != nil {
		s.Host.Log().Warn("agent sign-up: the page's Auth app cannot be used", "account_id", acct.ID, "err", err)
		return ""
	}
	return origin + "/ui/sign-in?redirect_to=" + url.QueryEscape(s.publicURL(look, page))
}

// SignupAuth handles POST /v1/customer-agents/signup/auth.
func (s *Service) SignupAuth(w http.ResponseWriter, r *http.Request) {
	store, ok := s.pageStore(w, r)
	if !ok {
		return
	}
	if !s.pages.opens.allow(s.Host.ClientIP(r), api.AgentCustomerPageOpensPerIPPerMinute) {
		pageTooMany(w)
		return
	}
	var body api.AgentSignupAuthRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	page, acct, ok := s.publicSeller(w, r, store, body.Seller)
	if !ok {
		return
	}
	email, err := s.authEmail(r.Context(), acct, page.AuthApp, body.AccessToken)
	if err != nil {
		if !errors.Is(err, errAuthUser) {
			s.Host.Log().Warn("agent sign-up: ask the Auth app", "account_id", acct.ID, "err", err)
		}
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeAgentSignupAuth, "Not signed in",
			"your account did not confirm a verified email address; verify it there and try again, or ask for a link by email"))
		return
	}
	secret := pageSecret()
	_, err = store.CreateSignupLink(r.Context(), acct.ID, agentstore.SignupLink{Secret: secret, Email: email, Subject: signupSubject(email),
		TTL: api.AgentSignupLinkTTLSec * time.Second, Vouched: true})
	if err != nil {
		s.signupFailed(w, r, acct.ID, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentSignupTicket{Link: secret})
}

// authEmail asks the seller's Auth app whose token it is, and returns the
// address it verified.
func (s *Service) authEmail(ctx context.Context, acct state.Account, app, token string) (string, error) {
	if app == "" || !accessToken.MatchString(token) {
		return "", errAuthUser
	}
	origin, err := s.Host.AuthOrigin(ctx, acct, app)
	if err != nil {
		return "", fmt.Errorf("find the Auth app: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, api.ProductControlAuthTimeoutSeconds*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/auth/v1/user", nil)
	if err != nil {
		return "", fmt.Errorf("ask the Auth app: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("ask the Auth app: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	switch {
	case res.StatusCode >= 400 && res.StatusCode < 500:
		return "", errAuthUser
	case res.StatusCode != http.StatusOK:
		return "", fmt.Errorf("the Auth app answered %d", res.StatusCode)
	}
	var user struct {
		Email            string `json:"email"`
		EmailConfirmedAt string `json:"email_confirmed_at"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, api.ProductControlAuthResponseBytes)).Decode(&user); err != nil {
		return "", fmt.Errorf("read the Auth app's answer: %w", err)
	}
	email, _, prob := signupAddress(user.Email)
	if prob != nil || user.EmailConfirmedAt == "" {
		return "", errAuthUser
	}
	return email, nil
}
