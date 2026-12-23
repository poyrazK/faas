// Package tenantoauth signs a seller's customers in to other companies'
// MCP servers (ADR-20261027090017 amendment 1). apid sends the browser to
// the provider and seals the code it brings back; outboundd exchanges the
// code and seals the tokens. Providers are presets in code, so a seller
// cannot point a provider's code or token at another host.
package tenantoauth

import (
	"context"
	"fmt"
	"net/http"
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
	// ours is a choice the provider has no scope for: it is not sent, and
	// stands alone.
	ours bool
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
	// resource is the RFC 8707 resource, when the provider wants one.
	resource string
	// namesScopes means a grant without scopes has none, where RFC 6749
	// has it mean all that were asked for.
	namesScopes bool
	// spent are the provider's own words for invalid_grant.
	spent []string
	// revoke builds the request that ends a grant; RFC 7009's when nil.
	revoke func(context.Context, Provider, Tokens) (*http.Request, error)
	// revokeWithClient seals the client's secret with the tokens: revoking
	// needs it, and the client may be deleted by then.
	revokeWithClient bool
	// family are the providers whose grants to one client a revocation
	// ends together.
	family []string
}

// Only the providers' documents and public metadata were read for these, on
// 2026-12-23. None has been signed in to yet (ADR-20261027090017 amendment 1).
var providers = []Provider{{
	ID: "linear", Name: "Linear",
	AuthorizeURL: "https://linear.app/oauth/authorize", TokenURL: "https://api.linear.app/oauth/token", RevokeURL: "https://api.linear.app/oauth/revoke", MCPURL: "https://mcp.linear.app/mcp",
	Scopes: []Scope{
		{Name: "read", Allows: "Read your workspace's issues, projects and comments"},
		{Name: "write", Allows: "Create and change issues, projects and comments"},
		{Name: "issues:create", Allows: "Create issues"},
		{Name: "comments:create", Allows: "Write comments"},
	},
	RequiredScope: "read", scopeSeparator: ",",
	// Without consent, a browser that approved this seller before would
	// connect without being asked again.
	authorizeParams: map[string]string{"actor": "user", "prompt": "consent"},
}, {
	ID: "github", Name: "GitHub",
	AuthorizeURL: "https://github.com/login/oauth/authorize", TokenURL: "https://github.com/login/oauth/access_token",
	RevokeURL: "https://api.github.com/applications/{client_id}/token", MCPURL: "https://api.githubcopilot.com/mcp/",
	Scopes: []Scope{
		// A GitHub App's permissions are set on the app, and GitHub's own
		// page shows them. An OAuth App asks with scopes.
		{Name: "app_permissions", Allows: "Use the permissions of this seller's GitHub App, in the repositories you give it", ours: true},
		{Name: "repo", Allows: "Read and change code, issues and pull requests in all your repositories, private ones included"},
		{Name: "read:org", Allows: "Read your organizations and teams"},
		{Name: "read:user", Allows: "Read your profile"},
		{Name: "project", Allows: "Read and change your projects"},
		{Name: "notifications", Allows: "Read and change your notifications"},
	},
	SecretRequired: true, namesScopes: true, scopeSeparator: " ",
	authorizeParams: map[string]string{"prompt": "select_account"},
	spent:           []string{"bad_refresh_token", "bad_verification_code"},
	revoke:          revokeGitHub, revokeWithClient: true,
}, {
	ID: "slack", Name: "Slack",
	AuthorizeURL: "https://slack.com/oauth/v2_user/authorize", TokenURL: "https://slack.com/api/oauth.v2.user.access", RevokeURL: "https://slack.com/api/auth.revoke", MCPURL: "https://mcp.slack.com/mcp",
	Scopes: []Scope{
		{Name: "search:read.public", Allows: "Search public channels"},
		{Name: "search:read.private", Allows: "Search private channels you are in"},
		{Name: "search:read.im", Allows: "Search your direct messages"},
		{Name: "search:read.mpim", Allows: "Search your group messages"},
		{Name: "search:read.files", Allows: "Search files"},
		{Name: "search:read.users", Allows: "Search people"},
		{Name: "channels:read", Allows: "List public channels and their members"},
		{Name: "groups:read", Allows: "List private channels you are in and their members"},
		{Name: "channels:history", Allows: "Read public channels"},
		{Name: "groups:history", Allows: "Read private channels you are in"},
		{Name: "im:history", Allows: "Read your direct messages"},
		{Name: "mpim:history", Allows: "Read your group messages"},
		{Name: "users:read", Allows: "Read people's profiles"},
		{Name: "users:read.email", Allows: "Read people's email addresses"},
		{Name: "files:read", Allows: "Read files"},
		{Name: "canvases:read", Allows: "Read canvases"},
		{Name: "canvases:write", Allows: "Create and change canvases"},
		{Name: "reactions:write", Allows: "Add reactions as you"},
		{Name: "chat:write", Allows: "Send messages as you"},
	},
	SecretRequired: true, scopeSeparator: ",",
	spent:  []string{"invalid_code", "code_already_used", "invalid_refresh_token", "token_revoked"},
	revoke: revokeSlack,
}, {
	ID: "google_drive", Name: "Google Drive",
	AuthorizeURL: googleAuthorize, TokenURL: googleToken, RevokeURL: googleRevoke, MCPURL: "https://drivemcp.googleapis.com/mcp/v1",
	Scopes: []Scope{
		{Name: "https://www.googleapis.com/auth/drive.readonly", Allows: "Read all your Drive files"},
		{Name: "https://www.googleapis.com/auth/drive.file", Allows: "Create files, and read and change those it created or you opened with it"},
	},
	SecretRequired: true, scopeSeparator: " ", authorizeParams: googleParams, family: googleFamily,
}, {
	ID: "gmail", Name: "Gmail",
	AuthorizeURL: googleAuthorize, TokenURL: googleToken, RevokeURL: googleRevoke, MCPURL: "https://gmailmcp.googleapis.com/mcp/v1",
	Scopes: []Scope{
		{Name: "https://www.googleapis.com/auth/gmail.readonly", Allows: "Read all your mail"},
		{Name: "https://www.googleapis.com/auth/gmail.compose", Allows: "Write drafts and send mail as you"},
		{Name: "https://www.googleapis.com/auth/gmail.modify", Allows: "Read, write, send and label your mail, and move it to the trash"},
	},
	SecretRequired: true, scopeSeparator: " ", authorizeParams: googleParams, family: googleFamily,
}, {
	ID: "notion", Name: "Notion",
	// The metadata names the token endpoint for revocation too.
	AuthorizeURL: "https://mcp.notion.com/authorize", TokenURL: "https://mcp.notion.com/token", RevokeURL: "https://mcp.notion.com/token", MCPURL: "https://mcp.notion.com/mcp",
	Scopes:         []Scope{{Name: "default", Allows: "Read and change what you can in the workspace you choose"}},
	scopeSeparator: " ", resource: "https://mcp.notion.com/mcp",
	authorizeParams: map[string]string{"prompt": "consent"},
	revoke:          revokeWithClientForm, revokeWithClient: true,
}}

const (
	googleAuthorize = "https://accounts.google.com/o/oauth2/v2/auth"
	googleToken     = "https://oauth2.googleapis.com/token"
	googleRevoke    = "https://oauth2.googleapis.com/revoke"
)

var (
	// Google gives a refresh token only for offline access, and only once
	// unless the customer is asked again.
	googleParams = map[string]string{"access_type": "offline", "prompt": "consent"}
	googleFamily = []string{"google_drive", "gmail"}
)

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
		if p.ours(s) && len(scopes) > 1 {
			return fmt.Errorf("scope %q stands alone", s)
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

func (p Provider) ours(scope string) bool {
	return slices.ContainsFunc(p.Scopes, func(known Scope) bool { return known.ours && known.Name == scope })
}

// asked are the scopes the provider itself knows.
func (p Provider) asked(scopes []string) []string {
	return slices.DeleteFunc(slices.Clone(scopes), p.ours)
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
	q := url.Values{"client_id": {clientID}, "redirect_uri": {redirectURI}, "response_type": {"code"},
		"state": {state}, "code_challenge": {challenge}, "code_challenge_method": {oauthpkce.MethodS256}}
	if asked := p.asked(scopes); len(asked) > 0 {
		q.Set("scope", strings.Join(asked, p.scopeSeparator))
	}
	if p.resource != "" {
		q.Set("resource", p.resource)
	}
	for k, v := range p.authorizeParams {
		q.Set(k, v)
	}
	return p.AuthorizeURL + "?" + q.Encode()
}
