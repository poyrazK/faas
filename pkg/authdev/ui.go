package authdev

import (
	"io/fs"
	"net/http"
	"strings"
)

// pages are the hosted page routes; each serves index.html, whose script
// picks the page from the path (templates/auth/server.mjs).
var pages = map[string]bool{"/ui": true, "/ui/": true, "/ui/sign-in": true, "/ui/sign-up": true, "/ui/forgot-password": true,
	"/ui/reset-password": true, "/ui/invitation": true, "/ui/phone": true, "/ui/sso": true, "/ui/consent": true, "/ui/account": true}

var assets = map[string]string{"/ui/app.js": "text/javascript; charset=utf-8", "/ui/style.css": "text/css; charset=utf-8"}

// pagePolicy is the hosted pages' CSP without branding or CAPTCHA, which
// the emulator does not serve.
const pagePolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

func (s *Server) serveUI(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, problem(405, "method_not_allowed"))
		return
	}
	h := w.Header()
	h.Set("Content-Security-Policy", pagePolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	path := r.URL.Path
	switch {
	case path == "/ui/config.json":
		writeJSON(w, http.StatusOK, map[string]any{"site_url": s.opts.SiteURL, "redirect_urls": s.redirects(), "app": s.opts.App,
			"logo_url": nil, "captcha": nil, "web3": map[string]bool{"ethereum": false, "solana": false}})
	case path == "/ui/brand.css":
		h.Set("Content-Type", "text/css; charset=utf-8")
	case assets[path] != "":
		s.serveFile(w, strings.TrimPrefix(path, "/ui/"), assets[path])
	case pages[path]:
		s.serveFile(w, "index.html", "text/html; charset=utf-8")
	default:
		writeJSON(w, http.StatusNotFound, problem(404, "not_found"))
	}
}

func (s *Server) serveFile(w http.ResponseWriter, name, contentType string) {
	if s.opts.UI == nil {
		writeJSON(w, http.StatusNotFound, problem(404, "not_found"))
		return
	}
	raw, err := fs.ReadFile(s.opts.UI, name)
	if err != nil {
		writeJSON(w, http.StatusNotFound, problem(404, "not_found"))
		return
	}
	w.Header().Set("Content-Type", contentType)
	_, _ = w.Write(raw)
}

func (s *Server) redirects() []string {
	if s.opts.RedirectURLs == nil {
		return []string{}
	}
	return s.opts.RedirectURLs
}

// publicSettings is what /settings/v1 reports on a real Auth app, with
// emulator: true and the features the emulator has.
func (s *Server) publicSettings() map[string]any {
	off := map[string]any{"enabled": false}
	return map[string]any{
		"emulator": true, "app": s.opts.App, "site_url": s.opts.SiteURL, "redirect_urls": s.redirects(),
		"signup":           map[string]any{"enabled": true, "autoconfirm": true, "access": "open", "allowed_domains": nil, "block_disposable": false, "blocked_domains": 0},
		"providers":        []string{},
		"password":         map[string]any{"min_length": minPassword, "required": []string{}, "leaked_password_check": false},
		"mfa":              map[string]bool{"totp": true, "phone": false, "recovery_codes": false},
		"email":            map[string]any{"configured": true, "provider": "gregale-auth-dev", "from": nil},
		"events":           map[string]bool{"lifecycle": false},
		"activity":         map[string]any{"retention_days": nil},
		"anonymous":        map[string]any{"enabled": false, "retention_days": nil},
		"sessions":         map[string]any{"max_age_minutes": nil, "idle_minutes": nil, "single_per_user": false},
		"identity_linking": false, "self_deletion": true, "organization_claims": s.opts.OrgClaims, "impersonation": false,
		"service_accounts":     map[string]any{"enabled": false, "token_endpoint": nil},
		"web3":                 map[string]bool{"ethereum": false, "solana": false},
		"organization_domains": map[string]bool{"enabled": false, "joining": false},
		"passkeys":             map[string]any{"enabled": false, "rp_id": "localhost", "origins": []string{}},
		"branding":             map[string]any{"name": s.opts.App, "color": nil, "logo_url": nil},
		"captcha":              nil,
		"phone":                map[string]any{"enabled": true, "provider": "gregale-auth-dev", "countries": []string{}},
		"sso":                  off, "oauth": off,
		"test_users": map[string]any{"enabled": true, "test_app": true},
		"keys":       map[string]any{"signing": s.st.KeyID, "verifying": []string{}},
	}
}
