// Package tenantoauth signs a seller's customers in to other companies'
// MCP servers (ADR-20261027090017 amendment 1). apid sends the browser to
// the provider and seals the code it brings back; outboundd exchanges the
// code and seals the tokens. Providers are presets in code, so a seller
// cannot point a provider's code or token at another host.
package tenantoauth

import (
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/oauthpkce"
)

// CallbackPath is the one redirect URI path every seller registers.
const CallbackPath = "/oauth/connections/callback"

// Scope is one permission a connection may ask for.
type Scope struct {
	Name string
	// Allows says what it lets an agent do, on the connect page.
	Allows string
}

// Provider is a preset.
type Provider struct {
	ID, Name                                  string
	AuthorizeURL, TokenURL, RevokeURL, MCPURL string
	Scopes                                    []Scope
	scopeSeparator                            string
	authorizeParams                           map[string]string
	SecretRequired                            bool
	// RequiredScope is one the provider always grants, so a connection
	// has to ask for it and the customer is told.
	RequiredScope string
}

var providers = []Provider{{
	ID: "linear", Name: "Linear",
	AuthorizeURL: "https://linear.app/oauth/authorize", TokenURL: "https://api.linear.app/oauth/token", RevokeURL: "https://api.linear.app/oauth/revoke", MCPURL: "https://mcp.linear.app/mcp",
	Scopes: []Scope{
		{"read", "Read your workspace's issues, projects and comments"},
		{"write", "Create and change issues, projects and comments"},
		{"issues:create", "Create issues"},
		{"comments:create", "Write comments"},
	},
	RequiredScope: "read", scopeSeparator: ",",
	// Without consent, a browser that approved this seller before would
	// connect without being asked again.
	authorizeParams: map[string]string{"actor": "user", "prompt": "consent"},
}}

// ByID finds a preset.
func ByID(id string) (Provider, bool) {
	i := slices.IndexFunc(providers, func(p Provider) bool { return p.ID == id })
	if i < 0 {
		return Provider{}, false
	}
	return providers[i], true
}

// IDs lists the presets.
func IDs() []string {
	out := make([]string, 0, len(providers))
	for _, p := range providers {
		out = append(out, p.ID)
	}
	return out
}

// CheckScopes says what is wrong with the scopes of a connection.
func (p Provider) CheckScopes(scopes []string) error {
	if len(scopes) == 0 {
		return fmt.Errorf("name at least one scope: %s", p.scopeNames())
	}
	for i, s := range scopes {
		if !slices.ContainsFunc(p.Scopes, func(known Scope) bool { return known.Name == s }) {
			return fmt.Errorf("%q is not one of %s's scopes: %s", s, p.Name, p.scopeNames())
		}
		if slices.Contains(scopes[:i], s) {
			return fmt.Errorf("scope %q is named twice", s)
		}
	}
	if p.RequiredScope != "" && !slices.Contains(scopes, p.RequiredScope) {
		return fmt.Errorf("%s always grants %q, so the connection must ask for it", p.Name, p.RequiredScope)
	}
	return nil
}

func (p Provider) scopeNames() string {
	names := make([]string, 0, len(p.Scopes))
	for _, s := range p.Scopes {
		names = append(names, s.Name)
	}
	return strings.Join(names, ", ")
}

// Describe says what scopes let an agent do.
func (p Provider) Describe(scopes []string) []string {
	var out []string
	for _, known := range p.Scopes {
		if slices.Contains(scopes, known.Name) {
			out = append(out, known.Allows)
		}
	}
	return out
}

// Authorize is where the customer's browser goes to sign in.
func (p Provider) Authorize(clientID, redirectURI, state, challenge string, scopes []string) string {
	q := url.Values{"client_id": {clientID}, "redirect_uri": {redirectURI}, "response_type": {"code"}, "scope": {strings.Join(scopes, p.scopeSeparator)},
		"state": {state}, "code_challenge": {challenge}, "code_challenge_method": {oauthpkce.MethodS256}}
	for k, v := range p.authorizeParams {
		q.Set(k, v)
	}
	return p.AuthorizeURL + "?" + q.Encode()
}
