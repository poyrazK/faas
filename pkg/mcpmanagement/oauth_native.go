package mcpmanagement

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

type consentApp struct{ Slug string }

func (r *remoteServer) nativeLogin(w http.ResponseWriter, req *http.Request, flow *authorizationRequest, decision string) {
	if r.opts.Onboarding != "browser" || flow.GrantID != "" {
		oauthError(w, 400, "invalid_request", "Browser sign-in is unavailable for this request")
		return
	}
	ctx, cancel := context.WithTimeout(req.Context(), r.opts.Timeout)
	defer cancel()
	client := r.apiClient("")
	if decision == "start-login" {
		r.startNativeLogin(ctx, w, req, flow, client)
		return
	}
	r.finishNativeLogin(ctx, w, req, flow, client, req.PostForm.Get("csrf"))
}

// finishNativeLogin exchanges the approved browser code for the connection's
// key. The key is an mcp-login key, so the grant renews it while used.
func (r *remoteServer) finishNativeLogin(ctx context.Context, w http.ResponseWriter, req *http.Request, flow *authorizationRequest, client *api.Client, csrf string) {
	if flow.NativeCode == "" {
		oauthError(w, 400, "invalid_request", "Start Gregale sign-in first")
		return
	}
	result, err := client.ExchangeCliAuthCode(ctx, flow.NativeCode)
	var apiErr *api.APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeCliAuthPending {
		r.mu.Lock()
		defer r.mu.Unlock()
		if active := r.requests[flow.ID]; active != nil {
			r.renderConsent(w, active, csrf, "")
			return
		}
	}
	// An organization that doesn't allow agents, or a role that can't
	// connect them, refuses the exchange (ADR-20261101225122).
	if errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusForbidden {
		oauthError(w, http.StatusForbidden, "access_denied", apiErr.Problem.Detail)
		return
	}
	expiry, expiryErr := time.Parse(time.RFC3339, result.ExpiresAt)
	if err != nil || expiryErr != nil || result.Plaintext == "" || result.Account.ID == "" || !expiry.After(time.Now()) {
		oauthError(w, 401, "access_denied", "Gregale sign-in expired or could not be verified; start a new connection")
		return
	}
	client = r.apiClient(result.Plaintext)
	r.nameAgentClient(ctx, client, flow)
	r.prepareAccount(w, req, flow, client, result.Account.ID, minTime(expiry, time.Now().Add(maxConnectionLifetime)), csrf, true)
}

// continueLogin is where apid sends the browser after the user approves a
// hosted connection's code (ADR-20261028205920): the flow cookie names the
// flow, so the user reviews the account without returning to another tab.
func (r *remoteServer) continueLogin(w http.ResponseWriter, req *http.Request) {
	cookie, err := req.Cookie(flowCookieName)
	if err != nil || r.opts.Onboarding != "browser" {
		oauthError(w, 400, "invalid_request", "This sign-in is no longer open here; start again from your agent")
		return
	}
	hash := tokenHash(cookie.Value)
	csrf, err := randomToken("gmcp_csrf_")
	if err != nil {
		oauthError(w, 500, "server_error", "Could not continue authorization")
		return
	}
	r.mu.Lock()
	r.pruneLocked()
	var flow *authorizationRequest
	for _, candidate := range r.requests {
		if subtle.ConstantTimeCompare([]byte(candidate.CookieHash), []byte(hash)) == 1 {
			flow = candidate
			break
		}
	}
	if flow == nil || flow.NativeCode == "" || flow.GrantID != "" {
		r.mu.Unlock()
		oauthError(w, 400, "invalid_request", "This sign-in is no longer open here; start again from your agent")
		return
	}
	// The page this replaces held the old token; the review page gets a new one.
	flow.CSRFHash = tokenHash(csrf)
	copyFlow := *flow
	r.mu.Unlock()
	ctx, cancel := context.WithTimeout(req.Context(), r.opts.Timeout)
	defer cancel()
	r.finishNativeLogin(ctx, w, req, &copyFlow, r.apiClient(""), csrf)
}

func (r *remoteServer) startNativeLogin(ctx context.Context, w http.ResponseWriter, req *http.Request, flow *authorizationRequest, client *api.Client) {
	if flow.NativeCode != "" {
		// A browser back to the first page resubmits it: show the sign-in
		// link and "I authorized" again rather than failing the flow.
		r.mu.Lock()
		defer r.mu.Unlock()
		if active := r.requests[flow.ID]; active != nil {
			r.renderConsent(w, active, req.PostForm.Get("csrf"), "")
			return
		}
		oauthError(w, 400, "invalid_request", "Browser authorization expired; start again from your agent")
		return
	}
	writes := slices.Contains(flow.Scopes, scopeWrite)
	toolsetSpec := req.PostForm.Get("toolsets")
	chosen := req.PostForm["capability"]
	if r.offersWrites(flow) {
		switch req.PostForm.Get("access") {
		case accessDeploy:
			writes = true
			toolsetSpec = deployToolsets(toolsetSpec, r.opts.Toolsets)
		case accessInspect:
			// The extras need write access; ticking one and then choosing
			// "Inspect only" must not fail the connection. A form without
			// the choice is still refused below.
			chosen = readOnlyCapabilities(chosen)
		}
	}
	signIn, invalid, err := r.mintSignIn(ctx, client, writes, chosen, toolsetSpec)
	if invalid != nil {
		oauthError(w, 400, "invalid_request", invalid.Error())
		return
	}
	code, connectGrant, capabilities, toolsets := signIn.code, signIn.connectGrant, signIn.capabilities, signIn.toolsets
	login, parseErr := url.Parse(code.URL)
	// The API controls its console origin; never render credential-bearing,
	// script or arbitrary non-browser redirect schemes.
	if err != nil || parseErr != nil || login.Host == "" || login.User != nil || login.Fragment != "" || (login.Scheme != "https" && (login.Scheme != "http" || !loopbackHost(login.Hostname()))) || code.Code == "" {
		oauthError(w, 502, "server_error", "Gregale could not start browser sign-in")
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked()
	active := r.requests[flow.ID]
	if active == nil || active.NativeCode != "" {
		oauthError(w, 400, "access_denied", "Browser authorization expired or was already started")
		return
	}
	active.NativeCode, active.NativeURL, active.Capabilities = code.Code, code.URL, capabilities
	active.ConnectGrant = connectGrant
	active.Toolsets = toolsets
	if writes && !slices.Contains(active.Scopes, scopeWrite) {
		// The person chose deploy access for a client that asked only to
		// inspect; the token response names the scope granted (RFC 6749 §3.3).
		active.Scopes = append(slices.Clone(active.Scopes), scopeWrite)
		slices.Sort(active.Scopes)
	}
	r.opts.Telemetry.consentStep("sign_in_started")
	if r.opts.Hosted {
		// One tab: approval sends the browser back to continueLogin
		// (ADR-20261028205920); this page's "I authorized" stays as a fallback.
		query := login.Query()
		query.Set("return", "mcp")
		login.RawQuery = query.Encode()
		active.NativeURL = login.String()
		redirectOAuthBrowser(w, req, active.NativeURL, "Continue to Gregale")
		return
	}
	r.renderConsent(w, active, req.PostForm.Get("csrf"), "")
}

// mintNativeCode asks apid for the sign-in code; the code carries exactly
// the chosen scopes (ADR-20261026195952). With deploy access it carries the
// Connect grant too, so the person's approval of the sign-in approves the
// connection's deploys (ADR-20261127160000); an apid that predates the
// grant refuses that code, and the connection then keeps asking.
func mintNativeCode(ctx context.Context, client *api.Client, writes bool, capabilities []string) (api.CliAuthCodeResponse, bool, error) {
	if writes {
		scopes := append([]string{api.ScopeDeployWrite, api.ScopeConnectApproval}, capabilities...)
		code, err := client.MintScopedMCPAuthCode(ctx, scopes)
		if !refusedCode(err) {
			return code, err == nil, err
		}
	}
	if len(capabilities) == 0 {
		code, err := client.MintMCPAuthCode(ctx, writes)
		return code, false, err
	}
	scopes := slices.Clone(capabilities)
	if writes {
		scopes = append([]string{api.ScopeDeployWrite}, scopes...)
	}
	code, err := client.MintScopedMCPAuthCode(ctx, scopes)
	return code, false, err
}

// mintNativeCodeOrWithoutSandboxes mints the sign-in code. An apid before
// ADR-20261208082038 amendment 2 refuses the sandboxes:write bit; then it
// signs in without it and returns the capabilities the code carries, so the
// review page does not list sandboxes.
func mintNativeCodeOrWithoutSandboxes(ctx context.Context, client *api.Client, writes bool, capabilities []string) (api.CliAuthCodeResponse, bool, []string, error) {
	code, connectGrant, err := mintNativeCode(ctx, client, writes, capabilities)
	if !olderAPIRefusedScopes(err) || !slices.Contains(capabilities, api.ScopeSandboxesWrite) {
		return code, connectGrant, capabilities, err
	}
	capabilities = slices.DeleteFunc(slices.Clone(capabilities), func(c string) bool { return c == api.ScopeSandboxesWrite })
	code, connectGrant, err = mintNativeCode(ctx, client, writes, capabilities)
	return code, connectGrant, capabilities, err
}

// nativeSignIn is a minted sign-in code with the capabilities it carries
// and the connection's toolsets.
type nativeSignIn struct {
	code                   api.CliAuthCodeResponse
	connectGrant           bool
	capabilities, toolsets []string
}

// mintSignIn checks the chosen capabilities and toolsets and mints the
// sign-in code. invalid is the person's choice refused; err is apid's
// failure. When an older apid refuses sandboxes:write, the code goes
// without it and so does the sandbox toolset sandboxChoice added.
func (r *remoteServer) mintSignIn(ctx context.Context, client *api.Client, writes bool, chosen []string, spec string) (s nativeSignIn, invalid, err error) {
	capabilities, invalid := chosenCapabilities(chosen, writes)
	if invalid != nil {
		return s, invalid, nil
	}
	capabilities, sandboxSpec := r.sandboxChoice(capabilities, spec)
	if s.toolsets, invalid = connectionToolsets(sandboxSpec, r.opts.Toolsets); invalid != nil {
		return s, invalid, nil
	}
	s.code, s.connectGrant, s.capabilities, err = mintNativeCodeOrWithoutSandboxes(ctx, client, writes, capabilities)
	if err == nil && slices.Contains(capabilities, api.ScopeSandboxesWrite) && !slices.Contains(s.capabilities, api.ScopeSandboxesWrite) {
		r.opts.Telemetry.consentStep("sandboxes_unavailable")
		s.toolsets, invalid = connectionToolsets(spec, r.opts.Toolsets)
	}
	return s, invalid, err
}

// sandboxChoice applies a ticked "Start sandboxes": a bridge that does not
// offer it drops the capability, as a stale or crafted form may post it;
// one that does adds the sandbox toolset, so the connection lists the tools
// the capability allows.
func (r *remoteServer) sandboxChoice(capabilities []string, toolsetSpec string) ([]string, string) {
	if !slices.Contains(capabilities, api.ScopeSandboxesWrite) {
		return capabilities, toolsetSpec
	}
	if !r.offersSandboxes() {
		return slices.DeleteFunc(slices.Clone(capabilities), func(c string) bool { return c == api.ScopeSandboxesWrite }), toolsetSpec
	}
	sets := strings.Split(toolsetSpec, ",")
	if strings.TrimSpace(toolsetSpec) == "" {
		sets = []string{ToolsetCore}
	}
	for _, set := range sets {
		if set = strings.TrimSpace(set); set == ToolsetSandbox || set == ToolsetAll {
			return capabilities, toolsetSpec
		}
	}
	return capabilities, strings.Join(append(sets, ToolsetSandbox), ",")
}

// olderAPIRefusedScopes reports whether apid refused the code request the
// way an apid before ADR-20261208082038 amendment 2 refuses sandboxes:write:
// a 400 that does not name the grantable scopes, as a current apid's scope
// refusal does.
func olderAPIRefusedScopes(err error) bool {
	var refused *api.APIError
	return refusedCode(err) && errors.As(err, &refused) && !strings.Contains(refused.Problem.Detail, "grantable MCP scope")
}

// refusedCode reports whether apid refused a sign-in code request as
// invalid, as an older apid does for scopes it does not know.
func refusedCode(err error) bool {
	var refused *api.APIError
	return errors.As(err, &refused) && refused.Problem.Status == http.StatusBadRequest
}

// prepareAccount records the signed-in account for review. A renewable
// grant holds an mcp-login key the bridge renews while it is used.
func (r *remoteServer) prepareAccount(w http.ResponseWriter, req *http.Request, flow *authorizationRequest, client *api.Client, accountID string, expiry time.Time, csrf string, renewable bool) {
	ctx, cancel := context.WithTimeout(req.Context(), r.opts.Timeout)
	defer cancel()
	account, err := client.Whoami(ctx)
	if err != nil || account.ID != accountID {
		oauthError(w, 401, "access_denied", "Gregale could not verify this account credential")
		return
	}
	if slices.Contains(flow.Scopes, scopePublish) && (account.KeyApp != nil || account.KeyOrg != nil || len(account.KeyProjects) != 0) {
		oauthError(w, http.StatusForbidden, "access_denied", "Publishing requires an unscoped personal-account credential")
		return
	}
	org, orgName := "", ""
	if account.KeyOrg != nil {
		org, orgName = account.KeyOrg.Slug, account.KeyOrg.Name
	}
	apps, err := listApps(ctx, client, org)
	if err != nil {
		oauthError(w, 403, "access_denied", "Credential must permit app inspection")
		return
	}
	environments, err := discoverEnvironments(ctx, client, org)
	if err != nil {
		oauthError(w, 502, "server_error", "Gregale could not load environments for consent")
		return
	}
	// Retain identities only, never app manifests/env/telemetry in OAuth state.
	for i, app := range apps {
		apps[i] = api.AppResponse{ID: app.ID, Slug: app.Slug}
	}
	r.releaseRevokedGrants(ctx, account.ID)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pruneLocked()
	active := r.requests[flow.ID]
	if active == nil || active.GrantID != "" {
		oauthError(w, 400, "access_denied", "Browser authorization expired or was already reviewed")
		return
	}
	if len(r.grants) >= r.capacity() {
		oauthError(w, 429, "temporarily_unavailable", "Authorization grant capacity reached")
		return
	}
	if r.opts.Hosted && r.accountGrantsLocked(account.ID) >= hostedGrantsPerAccount {
		oauthError(w, 429, "temporarily_unavailable", fmt.Sprintf("This account already has %d agent connections. Revoke one with `gregale mcp connection revoke`, or wait for one to expire.", hostedGrantsPerAccount))
		return
	}
	id, err := randomToken("gmcp_grant_")
	if err != nil {
		oauthError(w, 500, "server_error", "Could not prepare account connection")
		return
	}
	g := &oauthGrant{id: id, clientID: flow.ClientID, accountID: account.ID, scopes: grantScopes(flow.Scopes, account.KeyScopes), client: client, expires: minTime(expiry, flow.Expires), credentialExpires: expiry, renewable: renewable, credentialIssued: time.Now(), availableApps: apps, availableEnvironments: environments, capabilities: keyCapabilities(flow.Capabilities, account.KeyScopes), org: org, orgName: orgName, toolsets: slices.Clone(flow.Toolsets), projects: account.KeyProjects}
	r.grants[id], active.GrantID = g, id
	active.Toolsets = slices.Clone(g.toolsets)
	r.opts.Telemetry.consentStep("signed_in")
	active.NativeCode, active.NativeURL = "", ""
	r.renderConsent(w, active, csrf, account.ID)
}

func selectedApps(req *http.Request, apps []api.AppResponse) (map[string]string, error) {
	if req.PostForm.Get("app_access") == "all" {
		return nil, nil
	}
	selected := req.PostForm["apps"]
	if req.PostForm.Get("app_access") != "selected" || len(selected) == 0 || len(selected) > len(apps) {
		return nil, errors.New("invalid app selection")
	}
	allowed := map[string]string{}
	for _, slug := range selected {
		found := false
		for _, app := range apps {
			if app.Slug == slug && app.ID != "" {
				allowed[slug], found = app.ID, true
				break
			}
		}
		if !found || strings.TrimSpace(slug) != slug {
			return nil, errors.New("unknown app")
		}
	}
	return allowed, nil
}
