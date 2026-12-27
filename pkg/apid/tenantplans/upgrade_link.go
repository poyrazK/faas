package tenantplans

import (
	"context"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/time/rate"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Tenant upgrade links (ADR-20261219084814 §4). A link's token is an
// HMAC-signed claim of the account, the tenant and an expiry; it opens only
// the hosted plan page for that tenant and grants nothing else. Its key is
// derived from apid's session binding secret with its own label, so every
// replica verifies every replica's links and a consumer upgrade token never
// verifies as a tenant one.

const (
	upgradeTokenPrefix = "tup1"
	upgradeKeyInfo     = "gregale platform tenant upgrade v1"
	// upgradePagePath is the hosted page; its script, style and JSON API
	// sit beside it.
	upgradePagePath = "/v1/platform-tenant-upgrade"
	// Page reads and changes per client address per minute.
	upgradeReadsPerIPPerMinute   = 60
	upgradeChangesPerIPPerMinute = 10
	upgradeLimiterCap            = 10000
)

var errUpgradeToken = errors.New("tenantplans: invalid upgrade token")

//go:embed upgrade.html upgrade.js upgrade.css
var pageFiles embed.FS

// UpgradeKey derives the tenant upgrade-link key from secret, apid's
// session binding key.
func UpgradeKey(secret []byte) ([]byte, error) {
	if len(secret) < 32 {
		return nil, errors.New("tenantplans: upgrade signing secret must be at least 32 bytes")
	}
	return hkdf.Key(sha256.New, secret, nil, upgradeKeyInfo, 32)
}

type upgradeClaims struct {
	AccountID string `json:"a"`
	TenantID  string `json:"t"`
	Expires   int64  `json:"x"`
}

func (s *Service) signUpgrade(c upgradeClaims) (string, error) {
	if len(s.UpgradeKey) == 0 {
		return "", errors.New("tenantplans: no upgrade key")
	}
	body, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := upgradeTokenPrefix + "." + base64.RawURLEncoding.EncodeToString(body)
	mac := hmac.New(sha256.New, s.UpgradeKey)
	mac.Write([]byte(payload))
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

func (s *Service) verifyUpgrade(token string, now time.Time) (upgradeClaims, error) {
	parts := strings.Split(token, ".")
	if len(s.UpgradeKey) == 0 || len(parts) != 3 || parts[0] != upgradeTokenPrefix {
		return upgradeClaims{}, errUpgradeToken
	}
	mac := hmac.New(sha256.New, s.UpgradeKey)
	mac.Write([]byte(parts[0] + "." + parts[1]))
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil || !hmac.Equal(sig, mac.Sum(nil)) {
		return upgradeClaims{}, errUpgradeToken
	}
	body, err := base64.RawURLEncoding.DecodeString(parts[1])
	var c upgradeClaims
	if err != nil || json.Unmarshal(body, &c) != nil || c.AccountID == "" || c.TenantID == "" || now.Unix() >= c.Expires {
		return upgradeClaims{}, errUpgradeToken
	}
	return c, nil
}

// UpgradeLink returns the hosted page link for the tenant, or "" when it
// has no bigger plan to move to or monetization is not released
// (ADR-20261219084814 §5). With features, a bigger plan must include all of
// them (ADR-20261221215854 §5). An unknown tenant is "".
func (s *Service) UpgradeLink(ctx context.Context, accountID, tenantID string, features []string) (string, time.Time, error) {
	if len(s.UpgradeKey) == 0 {
		return "", time.Time{}, nil
	}
	ok, err := s.UpgradeAvailable(ctx, accountID, tenantID, features)
	if err != nil || !ok {
		return "", time.Time{}, err
	}
	return s.mintLink(accountID, tenantID, api.PlatformTenantUpgradeLinkTTL)
}

// PlanLink returns a link that opens for ttl whenever the tenant may choose
// a plan itself, or "" when it may not, for an email (ADR-20261224150000 §6).
func (s *Service) PlanLink(ctx context.Context, accountID, tenantID string, ttl time.Duration) (string, error) {
	if len(s.UpgradeKey) == 0 || !s.Host.Released(accountID) {
		return "", nil
	}
	tenant, err := s.tenant(ctx, accountID, tenantID)
	if err != nil {
		return "", err
	}
	view, err := s.loadSelfServe(ctx, accountID, tenant)
	if err != nil || !view.canChange || len(view.offered) == 0 {
		return "", err
	}
	link, _, err := s.mintLink(accountID, tenantID, ttl)
	return link, err
}

func (s *Service) mintLink(accountID, tenantID string, ttl time.Duration) (string, time.Time, error) {
	expires := time.Now().Add(ttl)
	token, err := s.signUpgrade(upgradeClaims{AccountID: accountID, TenantID: tenantID, Expires: expires.Unix()})
	if err != nil {
		return "", time.Time{}, err
	}
	return s.Host.PublicOrigin() + upgradePagePath + "?token=" + url.QueryEscape(token), expires, nil
}

// MintUpgradeLink answers the owner's
// POST /v1/account/platform-tenants/{id}/upgrade-link: a link for one
// tenant, for an email or the owner's own dashboard. It is minted whenever
// the tenant may change its plan; the page shows what it may pick.
func (s *Service) MintUpgradeLink(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if _, ok := s.store(w, acct); !ok {
		return
	}
	tenant, ok := s.Host.TenantByPath(w, r, acct)
	if !ok {
		return
	}
	if len(s.UpgradeKey) == 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, "platform_tenant_upgrade_links_unavailable",
			"Upgrade links unavailable", "this deployment has no signing key for upgrade links"))
		return
	}
	view, err := s.loadSelfServe(r.Context(), acct.ID, tenant)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not load the tenant's plan"))
		return
	}
	out := api.PlatformTenantUpgradeLinkResponse{}
	if view.canChange && len(view.offered) > 0 {
		link, expires, err := s.mintLink(acct.ID, tenant.ID, api.PlatformTenantUpgradeLinkTTL)
		if err != nil {
			api.WriteProblem(w, api.ErrInternal("could not mint the upgrade link"))
			return
		}
		out.URL, out.ExpiresAt = link, &expires
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// pageLimiter limits the page's calls per client address.
type pageLimiter struct {
	mu    sync.Mutex
	reads map[string]*rate.Limiter
	write map[string]*rate.Limiter
}

func (l *pageLimiter) allow(ip string, change bool) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	m, perMinute := &l.reads, upgradeReadsPerIPPerMinute
	if change {
		m, perMinute = &l.write, upgradeChangesPerIPPerMinute
	}
	if *m == nil || len(*m) >= upgradeLimiterCap {
		*m = map[string]*rate.Limiter{}
	}
	limiter, ok := (*m)[ip]
	if !ok {
		limiter = rate.NewLimiter(rate.Limit(float64(perMinute)/60), perMinute)
		(*m)[ip] = limiter
	}
	return limiter.Allow()
}

// pageCaller verifies the page call's token; on false it has written the
// problem.
func (s *Service) pageCaller(w http.ResponseWriter, r *http.Request, token string, change bool) (state.Account, state.PlatformTenant, bool) {
	if !s.limiter.allow(s.Host.ClientIP(r), change) {
		api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeAPIRateLimited, "Too many requests",
			"too many requests from this address; wait a minute"))
		return state.Account{}, state.PlatformTenant{}, false
	}
	claims, err := s.verifyUpgrade(token, time.Now())
	if err != nil || !s.Host.Released(claims.AccountID) {
		linkInvalid(w)
		return state.Account{}, state.PlatformTenant{}, false
	}
	acct, err := s.Host.AccountByID(r.Context(), claims.AccountID)
	if err != nil || !acct.Plan.APIProductsAllowed() {
		linkInvalid(w)
		return state.Account{}, state.PlatformTenant{}, false
	}
	tenant, err := s.tenant(r.Context(), claims.AccountID, claims.TenantID)
	if err != nil {
		linkInvalid(w)
		return state.Account{}, state.PlatformTenant{}, false
	}
	return acct, tenant, true
}

func linkInvalid(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Upgrade link invalid",
		"this link is invalid or expired; ask your provider for a new one"))
}

// UpgradePlans answers the page's GET /v1/platform-tenant-upgrade/plans.
func (s *Service) UpgradePlans(w http.ResponseWriter, r *http.Request) {
	acct, tenant, ok := s.pageCaller(w, r, r.URL.Query().Get("token"), false)
	if !ok {
		return
	}
	s.writeSelfPlan(w, r, acct, tenant)
}

// UpgradeChange answers the page's POST
// /v1/platform-tenant-upgrade/plan-changes.
func (s *Service) UpgradeChange(w http.ResponseWriter, r *http.Request) {
	var req api.PlatformTenantUpgradePageChangeRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || req.PlanID == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "send the token and a plan_id"))
		return
	}
	acct, tenant, ok := s.pageCaller(w, r, req.Token, true)
	if !ok {
		return
	}
	out, problem := s.changePlan(r.Context(), acct, tenant, req.PlanID, state.PlatformTenantPlanChangeViaLink, time.Now())
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// UpgradePage serves the hosted page; UpgradeAsset its script and style.
func (s *Service) UpgradePage(w http.ResponseWriter, _ *http.Request) {
	servePageFile(w, "upgrade.html", "text/html; charset=utf-8")
}

// UpgradeScript serves the page's script.
func (s *Service) UpgradeScript(w http.ResponseWriter, _ *http.Request) {
	servePageFile(w, "upgrade.js", "text/javascript; charset=utf-8")
}

// UpgradeStyle serves the page's stylesheet.
func (s *Service) UpgradeStyle(w http.ResponseWriter, _ *http.Request) {
	servePageFile(w, "upgrade.css", "text/css; charset=utf-8")
}

func servePageFile(w http.ResponseWriter, name, contentType string) {
	content, err := pageFiles.ReadFile(name)
	if err != nil {
		http.Error(w, "Page unavailable", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; "+
		"frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
	_, _ = w.Write(content)
}
