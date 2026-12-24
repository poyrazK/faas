// OAuth sign-in to the product's customer MCP server (ADR-20261223083954):
// a workspace member signs in with the product's own Application Auth app,
// and the agent's token then stands for that member in one workspace.
package product

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/productcontrol"
	"github.com/onebox-faas/faas/pkg/state"
)

// mcpOAuthCaller is the workspace the MCP route verified from an OAuth
// token. The customer routes its tools call accept it from the request
// context, which only this package can set, in place of a credential they
// would not take.
type mcpOAuthCaller struct {
	slug      string
	workspace customerWorkspace
}

type mcpOAuthCallerKey struct{}

func (s *Service) customerMCPServed(realm customerRealm) bool {
	return s.customerMCPOn() && productcontrol.UsesCustomerMCP(realm.catalog.Spec) && s.Dispatch != nil
}

// customerMCPRealm resolves the product an MCP request names. A product
// that serves no MCP server answers as a missing route; a failure to find
// that out answers as a failure, so a client retries instead of taking the
// server for gone.
func (s *Service) customerMCPRealm(w http.ResponseWriter, r *http.Request) (customerRealm, bool) {
	realm, err := s.customerRealm(r)
	switch {
	case errors.Is(err, state.ErrNotFound), errors.Is(err, state.ErrProductAccess), err == nil && !s.customerMCPServed(realm):
		writeUnreleased(w)
	case err != nil:
		customerError(w, err)
	default:
		return realm, true
	}
	return realm, false
}

// customerMCPAddress is the server's OAuth resource, the address an agent
// connects to, and where its resource metadata is served. The host is the
// one the request came to; the path on a product app's domain is the
// catalog's, which the public edge confirms.
func customerMCPAddress(r *http.Request, realm customerRealm) (resource, metadata string) {
	origin := "https://" + mcpPublicHost(r.Host)
	if path := productcontrol.MCPPath(realm.catalog.Spec.MCP); r.Header.Get(api.ProductMCPPublicPathHeader) == path {
		return origin + path, origin + api.ProductMCPResourceMetadataPrefix + path
	}
	base := origin + "/v1/product-control/customer/" + url.PathEscape(realm.app.Slug)
	return base + "/mcp", base + "/mcp-resource"
}

// mcpPublicHost writes a request's Host the way a URL names it: lower case,
// no trailing dot and no default port, so the address matches the one a
// client asked its token for.
func mcpPublicHost(raw string) string {
	if strings.ContainsAny(raw, "\"\\, \t") {
		return ""
	}
	host := strings.ToLower(raw)
	if name, port, err := net.SplitHostPort(host); err == nil {
		if name = strings.TrimSuffix(name, "."); port != "443" {
			return net.JoinHostPort(name, port)
		}
		host = name
		if strings.Contains(name, ":") {
			host = "[" + name + "]"
		}
	}
	return strings.TrimSuffix(host, ".")
}

// mcpCORS lets a browser-based MCP client call the server from its own
// origin. The wildcard carries no cookie: such a client sends its bearer
// credential, and a request with the portal's session stays same-origin.
func mcpCORS(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Expose-Headers", "WWW-Authenticate, Mcp-Session-Id")
}

// CustomerMCPPreflight answers a browser's preflight for the server and
// its resource metadata.
func (s *Service) CustomerMCPPreflight(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.customerMCPRealm(w, r); !ok {
		return
	}
	mcpCORS(w)
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Accept, Mcp-Protocol-Version, Mcp-Session-Id, Last-Event-ID")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

// CustomerMCPResourceMetadata tells an MCP client which authorization
// server signs members in (RFC 9728): the product's Application Auth app.
func (s *Service) CustomerMCPResourceMetadata(w http.ResponseWriter, r *http.Request) {
	realm, ok := s.customerMCPRealm(w, r)
	if !ok {
		return
	}
	resource, _ := customerMCPAddress(r, realm)
	mcpCORS(w)
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusOK, api.ProductMCPResourceMetadata{Resource: resource, AuthorizationServers: []string{realm.origin + "/auth/v1"},
		BearerMethodsSupported: []string{"header"}, ResourceName: realm.app.Slug})
}

// customerMCPChallenge answers 401 with where to sign in, as MCP clients
// expect (RFC 9728 section 5.1).
func customerMCPChallenge(w http.ResponseWriter, r *http.Request, realm customerRealm, refused bool) {
	_, metadata := customerMCPAddress(r, realm)
	challenge := fmt.Sprintf("Bearer resource_metadata=%q", metadata)
	detail := "connect with a customer API key, or sign in to this product when your MCP client asks"
	if refused {
		challenge += `, error="invalid_token"`
		detail = "the sign-in has expired or is for another address; sign in to this product again"
	}
	w.Header().Set("WWW-Authenticate", challenge)
	api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, "product_customer_auth", "Sign-in required", detail))
}

// CustomerMCPNoCredential reports a request that presents nothing to sign
// in with: no Authorization header and no cookie. Its 401 only tells an MCP
// client where to sign in.
func CustomerMCPNoCredential(r *http.Request) bool {
	return r.Header.Get("Authorization") == "" && r.Header.Get("Cookie") == ""
}

// CustomerMCPAccess admits a caller to the MCP route: a customer API key,
// the portal's session, or an OAuth token a member's MCP client obtained
// from the product's Auth app for this server.
func (s *Service) CustomerMCPAccess(next httpkit.AccountHandler) http.HandlerFunc {
	keyOrSession := s.CustomerOrKey("", next)
	return func(w http.ResponseWriter, r *http.Request) {
		realm, ok := s.customerMCPRealm(w, r)
		if !ok {
			return
		}
		mcpCORS(w)
		token, bearer := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		_, cookieErr := r.Cookie(realm.cookieName("access"))
		switch {
		case bearer && strings.HasPrefix(token, api.ProductCustomerKeyPrefix), !bearer && cookieErr == nil:
			keyOrSession(w, r)
		case !bearer:
			customerMCPChallenge(w, r, realm, false)
		default:
			s.customerMCPOAuth(w, r, realm, token, next)
		}
	}
}

// customerMCPOAuth admits an OAuth token. The token must be a client's,
// issued for this server's address; the Auth app then verifies it and
// lists the member's organizations, which it does only for an address its
// owner named. Membership and role are read live on every request.
func (s *Service) customerMCPOAuth(w http.ResponseWriter, r *http.Request, realm customerRealm, token string, next httpkit.AccountHandler) {
	resource, _ := customerMCPAddress(r, realm)
	if !validCookieToken(token) || !mcpOAuthTokenFor(token, resource) {
		customerMCPChallenge(w, r, realm, true)
		return
	}
	workspaces, err := s.customerWorkspacesFor(r.Context(), realm, token)
	var failure customerAuthFailure
	if errors.As(err, &failure) && failure.status == http.StatusUnauthorized {
		customerMCPChallenge(w, r, realm, true)
		return
	}
	if errors.As(err, &failure) && failure.status == http.StatusForbidden {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeProductCustomerMCPSignInUnavailable, "Sign-in is not set up for this address",
			"this product's sign-in service does not accept sign-ins for "+resource+" yet; use a customer API key, or ask the product team to allow this address"))
		return
	}
	if err != nil {
		customerError(w, err)
		return
	}
	selected, problem := mcpWorkspace(workspaces, r.URL.Query().Get("workspace"), resource)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if selected.TenantID == "" {
		customerError(w, state.ErrProductAccess)
		return
	}
	ctx := context.WithValue(r.Context(), mcpOAuthCallerKey{}, mcpOAuthCaller{slug: realm.app.Slug, workspace: selected})
	*r = *r.WithContext(authmw.WithProductCustomer(ctx, realm.account, realm.workspaceIdentity(selected)))
	next(w, r, realm.account)
}

// mcpOAuthTokenFor reads a token's claims before the Auth app verifies it:
// only a client's token whose one audience is this server passes. A
// member's own session token, or a token for another server, never does.
func mcpOAuthTokenFor(token, resource string) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return false
	}
	var claims struct {
		ClientID string          `json:"client_id"`
		Audience json.RawMessage `json:"aud"`
	}
	if json.Unmarshal(payload, &claims) != nil || claims.ClientID == "" {
		return false
	}
	var one string
	var many []string
	if json.Unmarshal(claims.Audience, &one) != nil {
		if json.Unmarshal(claims.Audience, &many) != nil || len(many) != 1 {
			return false
		}
		one = many[0]
	}
	return one == resource
}

// mcpWorkspace picks the member's workspace: the one the address names
// with ?workspace=, or the only one. With several and none named it
// refuses and lists them. A member with no workspace here, or not in the
// one named, gets none.
func mcpWorkspace(workspaces []customerWorkspace, named, resource string) (customerWorkspace, *api.Problem) {
	if named != "" {
		for _, workspace := range workspaces {
			if workspace.OrganizationID == named {
				return workspace, nil
			}
		}
	}
	if named != "" || len(workspaces) == 0 {
		return customerWorkspace{}, nil
	}
	if len(workspaces) == 1 {
		return workspaces[0], nil
	}
	choices := make([]string, 0, len(workspaces))
	for i, workspace := range workspaces {
		if i == api.ProductControlMCPWorkspaceChoices {
			choices = append(choices, "…")
			break
		}
		choices = append(choices, fmt.Sprintf("%s (%s?workspace=%s)", workspace.Name, resource, workspace.OrganizationID))
	}
	return customerWorkspace{}, api.NewProblem(http.StatusBadRequest, api.CodeProductCustomerMCPWorkspaceRequired, "Choose a workspace",
		"you belong to several workspaces; connect to the address of one: "+strings.Join(choices, ", "))
}

func (realm customerRealm) workspaceIdentity(workspace customerWorkspace) authmw.ProductCustomerIdentity {
	return authmw.ProductCustomerIdentity{TenantID: workspace.TenantID, OrganizationID: workspace.OrganizationID, AuthApp: realm.authApp.Slug,
		AuthAppID: realm.authApp.ID, ProductSlug: realm.app.Slug, Access: workspace.Access}
}

// customerMCPVerified serves a customer route to the caller the MCP route
// verified, with the route's own permission and run checks.
func (s *Service) customerMCPVerified(w http.ResponseWriter, r *http.Request, caller mcpOAuthCaller, permission api.ProductPermission, next httpkit.AccountHandler) {
	realm, err := s.customerRealm(r)
	if err == nil && realm.app.Slug != caller.slug {
		err = state.ErrProductAccess
	}
	if err != nil {
		customerError(w, err)
		return
	}
	if !customerPermissionAllowed(w, caller.workspace.Access.Permissions, permission) || !s.customerOperationAllowed(w, r, realm, caller.workspace.TenantID) {
		return
	}
	*r = *r.WithContext(authmw.WithProductCustomer(r.Context(), realm.account, realm.workspaceIdentity(caller.workspace)))
	next(w, r, realm.account)
}
