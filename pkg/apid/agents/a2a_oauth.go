package agents

// ADR-20261218143724 slice 5a-2: A2A callers that sign in with an external
// OAuth issuer named on the listing. Each token subject is an API consumer
// of the app.
import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/edgejwks"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/webhookout"
)

// A2ATokenVerifier discovers an issuer's key set and verifies its tokens.
type A2ATokenVerifier interface {
	// Discover returns the issuer's jwks_uri from its OpenID Connect or
	// OAuth authorization server metadata.
	Discover(ctx context.Context, issuer string) (agentstore.A2AOAuth, error)
	// Verify checks a token's signature, issuer, audience and expiry, and
	// returns its subject.
	Verify(ctx context.Context, token string, o agentstore.A2AOAuth, audience string) (string, error)
}

type a2aOAuthStore interface {
	A2AOAuthIssuer(ctx context.Context, app string) (agentstore.A2AOAuth, string, error)
	A2AOAuthConsumer(ctx context.Context, appID, issuer, subject string, now time.Time) (string, error)
}

var _ a2aOAuthStore = (*agentstore.Store)(nil)

// errA2AOAuthToken is a token of the listing's issuer that does not verify.
var errA2AOAuthToken = errors.New("the token is not valid for this agent")

type jwksTokenVerifier struct {
	hc    *http.Client
	cache edgejwks.Cache
	v     edgejwks.Verifier
}

// NewA2ATokenVerifier verifies with keys fetched through hc, which must
// refuse private addresses (the issuer URL is customer input).
func NewA2ATokenVerifier(hc *http.Client) A2ATokenVerifier {
	cache := edgejwks.NewCache(edgejwks.Options{HTTPClient: hc})
	return &jwksTokenVerifier{hc: hc, cache: cache, v: edgejwks.NewVerifier(cache, edgejwks.DefaultSkew)}
}

var (
	a2aOAuthOnce    sync.Once
	a2aOAuthDefault A2ATokenVerifier
)

func (h *Handler) a2aOAuth() A2ATokenVerifier {
	if h.A2AOAuth != nil {
		return h.A2AOAuth
	}
	a2aOAuthOnce.Do(func() {
		c := *webhookout.SharedHTTPClient()
		c.Timeout = edgejwks.DefaultFetchTimeout
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		a2aOAuthDefault = NewA2ATokenVerifier(&c)
	})
	return a2aOAuthDefault
}

// a2aIssuerURL checks an issuer or key-set URL: https, a host, no
// credentials, query or fragment.
func a2aIssuerURL(raw string, max int) bool {
	u, err := url.Parse(raw)
	return err == nil && len(raw) <= max && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func (v *jwksTokenVerifier) Discover(ctx context.Context, issuer string) (agentstore.A2AOAuth, error) {
	base := strings.TrimSuffix(issuer, "/")
	var last error
	for _, path := range []string{"/.well-known/openid-configuration", "/.well-known/oauth-authorization-server"} {
		o, err := v.metadata(ctx, base+path, base)
		if err == nil {
			return o, nil
		}
		last = err
	}
	return agentstore.A2AOAuth{}, last
}

func (v *jwksTokenVerifier) metadata(ctx context.Context, rawURL, issuer string) (agentstore.A2AOAuth, error) {
	ctx, cancel := context.WithTimeout(ctx, edgejwks.DefaultFetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return agentstore.A2AOAuth{}, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := v.hc.Do(req)
	if err != nil {
		return agentstore.A2AOAuth{}, fmt.Errorf("issuer metadata: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != http.StatusOK {
		return agentstore.A2AOAuth{}, fmt.Errorf("issuer metadata: status %d", res.StatusCode)
	}
	var doc struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&doc); err != nil {
		return agentstore.A2AOAuth{}, fmt.Errorf("issuer metadata: %w", err)
	}
	if strings.TrimSuffix(doc.Issuer, "/") != issuer {
		return agentstore.A2AOAuth{}, errors.New("issuer metadata names a different issuer")
	}
	if !a2aIssuerURL(doc.JWKSURI, 2048) {
		return agentstore.A2AOAuth{}, errors.New("issuer metadata has no https jwks_uri")
	}
	// Tokens carry the issuer exactly as it is written here, slash included.
	if !a2aIssuerURL(doc.Issuer, 512) {
		return agentstore.A2AOAuth{}, errors.New("issuer metadata names an invalid issuer")
	}
	return agentstore.A2AOAuth{Issuer: doc.Issuer, JWKSURL: doc.JWKSURI}, nil
}

func (v *jwksTokenVerifier) Verify(ctx context.Context, token string, o agentstore.A2AOAuth, audience string) (string, error) {
	if _, ok, _ := v.cache.Get(ctx, o.JWKSURL, ""); !ok {
		if err := v.cache.Register(o.JWKSURL); err != nil {
			return "", err
		}
	}
	claims, err := v.v.Verify(ctx, token, edgejwks.VerifierRule{JWKSURL: o.JWKSURL, Issuer: o.Issuer, Audience: []string{audience},
		Algorithms: []string{"RS256", "RS384", "RS512", "ES256", "ES384", "ES512"}, RequireExpiry: true})
	if err != nil {
		return "", err
	}
	if claims.Subject == "" {
		return "", errors.New("token has no subject")
	}
	return claims.Subject, nil
}

// a2aTokenIssuer reads the iss claim of an unverified JWT, to tell a token
// of the listing's issuer from any other bearer.
func a2aTokenIssuer(token string) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return ""
	}
	var c struct {
		Issuer string `json:"iss"`
	}
	if json.Unmarshal(payload, &c) != nil {
		return ""
	}
	return c.Issuer
}

// A2AOAuthCaller resolves a bearer token of the app listing's external
// OAuth issuer to its API consumer. handled is false when the app has no
// issuer or the token is not one of its tokens; the caller then tries its
// other credentials. A token of the issuer that fails verification is
// errA2AOAuthToken.
func (h *Handler) A2AOAuthCaller(ctx context.Context, app, token string) (caller agentstore.A2ACaller, handled bool, err error) {
	store, ok := h.Store.(a2aOAuthStore)
	iss := a2aTokenIssuer(token)
	if !ok || iss == "" {
		return caller, false, nil
	}
	o, appID, err := store.A2AOAuthIssuer(ctx, app)
	if errors.Is(err, agentstore.ErrNotFound) || err == nil && strings.TrimSuffix(iss, "/") != strings.TrimSuffix(o.Issuer, "/") {
		return caller, false, nil
	}
	if err != nil {
		return caller, true, err
	}
	audience := o.Audience
	if audience == "" {
		audience = h.a2aBase(app)
	}
	// The verifier compares iss exactly; a token must carry the issuer as
	// the listing has it.
	sub, err := h.a2aOAuth().Verify(ctx, token, o, audience)
	if err != nil {
		return caller, true, errA2AOAuthToken
	}
	consumer, err := store.A2AOAuthConsumer(ctx, appID, o.Issuer, sub, h.now())
	if errors.Is(err, agentstore.ErrNotFound) {
		return caller, true, errA2AOAuthToken
	}
	if err != nil {
		return caller, true, err
	}
	return agentstore.A2ACaller{Consumer: consumer}, true, nil
}

// IsA2AOAuthRefusal reports a token of the issuer that did not verify, or
// a revoked consumer: answer 401.
func IsA2AOAuthRefusal(err error) bool { return errors.Is(err, errA2AOAuthToken) }
