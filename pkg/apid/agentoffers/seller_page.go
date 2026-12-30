package agentoffers

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg" // logo formats
	_ "image/png"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// How the hosted page looks and where it lives (ADR-20261222164500 amendment
// 8): the seller's name, color and logo, and a domain of its own.
//
// The edge gives such a domain wholly to the page. The seller's app never
// answers on it, so the app cannot read the page's session cookie.

var accentColor = regexp.MustCompile(`^#[0-9a-f]{6}$`)

func (s *Service) sellerPages(w http.ResponseWriter, acct state.Account) (state.AgentSellerPageStore, bool) {
	if !s.Host.TenantsAllowed(w, acct) {
		return nil, false
	}
	store := s.Host.SellerPages()
	if store == nil {
		api.WriteProblem(w, api.ErrCapacity("the agents page is unavailable on this control-plane host"))
	}
	return store, store != nil
}

// GetSellerPage handles GET /v1/account/agent-page.
func (s *Service) GetSellerPage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.sellerPages(w, acct)
	if !ok {
		return
	}
	page, err := store.AgentSellerPage(r.Context(), acct.ID)
	if err != nil {
		s.fail(w, acct, "agent_seller_page.get", err)
		return
	}
	s.writeSellerPage(w, r, acct, page)
}

// PutSellerPage handles PUT /v1/account/agent-page.
func (s *Service) PutSellerPage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.sellerPages(w, acct)
	if !ok {
		return
	}
	var body api.AgentSellerPageRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	page, prob := sellerPage(body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if page.Domain != "" && s.Host.PlatformHost(page.Domain) {
		api.WriteProblem(w, sellerPageDomain(page.Domain))
		return
	}
	public, prob := s.checkPublicPage(r.Context(), acct, body.Public)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	page, err := store.PutAgentSellerPage(r.Context(), acct.ID, page)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, sellerPageDomain(body.Domain))
		return
	}
	if err != nil {
		s.fail(w, acct, "agent_seller_page.put", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_seller_page.saved", acct.ID, map[string]any{"domain": page.Domain, "home_url": page.HomeURL})
	if prob := s.savePublicPage(r.Context(), acct, public); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	s.writeSellerPage(w, r, acct, page)
}

func sellerPageDomain(domain string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeAgentPageDomain, "Domain not verified",
		fmt.Sprintf("%q is not a verified custom domain of your apps; add and verify a hostname only for this page, such as agents.example.com", domain))
}

func sellerPage(body api.AgentSellerPageRequest) (state.AgentSellerPage, *api.Problem) {
	page := state.AgentSellerPage{SellerName: body.SellerName, HomeURL: body.HomeURL, AccentColor: strings.ToLower(body.AccentColor),
		Domain: strings.ToLower(strings.TrimSuffix(strings.TrimSpace(body.Domain), "."))}
	if prob := pageSellerName(page.SellerName); prob != nil {
		return page, prob
	}
	if page.AccentColor != "" && !accentColor.MatchString(page.AccentColor) {
		return page, api.ErrValidation("accent_color must be a color such as #1a73e8")
	}
	if len(page.Domain) > 253 || state.IsWildcardCustomDomain(page.Domain) {
		return page, api.ErrValidation("domain must be one hostname, such as agents.example.com, not a wildcard")
	}
	if raw := page.HomeURL; raw != "" {
		u, err := url.Parse(raw)
		if err != nil || len(raw) > api.AgentSellerPageHomeURLMaxBytes || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
			strings.ContainsFunc(raw, func(r rune) bool { return r <= ' ' || r > '~' || r == '\\' }) {
			return page, api.ErrValidation("home_url must be an absolute https URL: the page of yours where customers open their agents")
		}
	}
	return page, nil
}

func (s *Service) sellerPageJSON(p state.AgentSellerPage) api.AgentSellerPage {
	out := api.AgentSellerPage{SellerName: p.SellerName, HomeURL: p.HomeURL, AccentColor: p.AccentColor, Domain: p.Domain, DomainActive: p.DomainLive,
		HasLogo: p.HasLogo, URL: s.lookURL(p)}
	if !p.UpdatedAt.IsZero() {
		out.UpdatedAt = &p.UpdatedAt
	}
	return out
}

// PutSellerLogo handles PUT /v1/account/agent-page/logo.
func (s *Service) PutSellerLogo(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := s.sellerPages(w, acct)
	if !ok {
		return
	}
	var body api.AgentSellerPageLogoRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, api.AgentSellerPageLogoMaxBytes*4/3+requestMaxBytes) {
		return
	}
	if len(body.Image) > api.AgentSellerPageLogoMaxBytes {
		api.WriteProblem(w, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeRequestTooLarge, "Logo too large",
			fmt.Sprintf("a logo may be at most %d bytes", api.AgentSellerPageLogoMaxBytes)).WithLimit(api.AgentSellerPageLogoMaxBytes, int64(len(body.Image))))
		return
	}
	kind, prob := logoType(body.Image)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	s.saveLogo(w, r, acct, store, body.Image, kind)
}

// DeleteSellerLogo handles DELETE /v1/account/agent-page/logo.
func (s *Service) DeleteSellerLogo(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if store, ok := s.sellerPages(w, acct); ok {
		s.saveLogo(w, r, acct, store, nil, "")
	}
}

func (s *Service) saveLogo(w http.ResponseWriter, r *http.Request, acct state.Account, store state.AgentSellerPageStore, raw []byte, kind string) {
	if err := store.PutAgentSellerPageLogo(r.Context(), acct.ID, raw, kind); err != nil {
		s.fail(w, acct, "agent_seller_page.logo", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_seller_page.logo_saved", acct.ID, map[string]any{"bytes": len(raw)})
	w.WriteHeader(http.StatusNoContent)
}

// logoType accepts an image browsers draw and nothing they run: it must
// decode whole as PNG or JPEG, whatever its sender calls it.
func logoType(raw []byte) (string, *api.Problem) {
	bad := api.ErrValidation(fmt.Sprintf("the logo must be a PNG or JPEG image of at most %d by %d pixels", api.AgentSellerPageLogoMaxPixels, api.AgentSellerPageLogoMaxPixels))
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || format != "png" && format != "jpeg" || config.Width < 1 || config.Height < 1 ||
		config.Width > api.AgentSellerPageLogoMaxPixels || config.Height > api.AgentSellerPageLogoMaxPixels {
		return "", bad
	}
	if _, _, err := image.Decode(bytes.NewReader(raw)); err != nil {
		return "", bad
	}
	return "image/" + format, nil
}

// SelfLogo handles GET /v1/customer-agents/self/logo.
func (s *Service) SelfLogo(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store := s.Host.SellerPages()
	if store == nil {
		noLogo(w)
		return
	}
	s.serveLogo(w, r, store, acct.ID)
}

func (s *Service) serveLogo(w http.ResponseWriter, r *http.Request, store state.AgentSellerPageStore, accountID string) {
	raw, kind, err := store.AgentSellerPageLogo(r.Context(), accountID)
	if errors.Is(err, state.ErrNotFound) || err == nil && len(raw) == 0 {
		noLogo(w)
		return
	}
	if err != nil {
		s.pageFailed(w, "agent_page.logo", err)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	_, _ = w.Write(raw)
}

func noLogo(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeAgentPageLogoNotFound, "No logo", "the seller set no logo"))
}

// look reads how the seller's page looks. Without it the page still works,
// so an error only costs the looks.
func (s *Service) look(ctx context.Context, accountID string) state.AgentSellerPage {
	store := s.Host.SellerPages()
	if store == nil {
		return state.AgentSellerPage{}
	}
	page, err := store.AgentSellerPage(ctx, accountID)
	if err != nil {
		s.Host.Log().Warn("agent offers: read the seller's page", "account_id", accountID, "err", err)
	}
	return page
}

func (s *Service) lookURL(p state.AgentSellerPage) string {
	if p.Domain != "" && p.DomainLive {
		return "https://" + p.Domain + PagePath
	}
	return s.Host.PublicOrigin() + PagePath
}

// sellerPageURL is where the seller's customers open the page.
func (s *Service) sellerPageURL(ctx context.Context, accountID string) string {
	return s.lookURL(s.look(ctx, accountID))
}

func hostname(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// hostOwner returns the account whose page alone the request's host serves,
// empty for Gregale's own host. The page works nowhere else: on another host
// its cookie could reach somebody's app. On false it has written the problem.
func (s *Service) hostOwner(w http.ResponseWriter, r *http.Request) (string, bool) {
	host := hostname(r.Host)
	if s.Host.PlatformHost(host) {
		return "", true
	}
	store := s.Host.SellerPages()
	if store == nil {
		httpkit.NoSuchRoute(w)
		return "", false
	}
	hosts, err := store.AgentPageHosts(r.Context(), host)
	if err != nil {
		s.pageFailed(w, "agent_page.host", err)
		return "", false
	}
	owner := hosts[host]
	if owner == "" {
		httpkit.NoSuchRoute(w)
	}
	return owner, owner != ""
}

// requestOrigin is the origin of a page request hostOwner let through.
func (s *Service) requestOrigin(r *http.Request) string {
	if host := hostname(r.Host); !s.Host.PlatformHost(host) {
		return "https://" + host
	}
	return s.Host.PublicOrigin()
}

// sellerName is what emails call the seller.
func sellerName(p state.AgentSellerPage) string { return cmp.Or(p.SellerName, "your agents' seller") }
