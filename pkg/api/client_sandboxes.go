package api

import (
	"context"
	"net/url"
	"strconv"
)

// ListSandboxes lists the account's sandbox sessions, newest first
// (ADR-20261027090013). An empty state lists every state; before is the
// previous page's NextBefore.
func (c *Client) ListSandboxes(ctx context.Context, state, before string, limit int) (SandboxList, error) {
	q := url.Values{}
	if state != "" {
		q.Set("state", state)
	}
	if before != "" {
		q.Set("before", before)
	}
	if limit > 0 {
		q.Set("limit", strconv.Itoa(limit))
	}
	path := "/v1/sandboxes"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out SandboxList
	return out, c.do(ctx, "GET", path, nil, &out)
}

// GetSandbox reads one session; a live session's view carries a fresh
// data-plane token.
func (c *Client) GetSandbox(ctx context.Context, id string) (Sandbox, error) {
	var out Sandbox
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id), nil, &out)
}

// GetSandboxAt is GetSandbox that also answers the server's Date header, to
// compare the session's times with this computer's clock.
func (c *Client) GetSandboxAt(ctx context.Context, id string) (out Sandbox, date string, err error) {
	h, err := c.doBytesWithHeader(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id), nil, &out)
	return out, h.Get("Date"), err
}

// GetSandboxEgress reads the session's effective egress policy and domain history.
func (c *Client) GetSandboxEgress(ctx context.Context, id string) (SandboxEgress, error) {
	var out SandboxEgress
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id)+"/egress", nil, &out)
}

// GetSandboxEgressSuggestion reads an allow list that covers what the session
// reached.
func (c *Client) GetSandboxEgressSuggestion(ctx context.Context, id string) (SandboxEgressSuggestion, error) {
	var out SandboxEgressSuggestion
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id)+"/egress/suggestion", nil, &out)
}

// GetSandboxTraffic reads a page of what the session connected to, newest
// minute first (ADR-20261228185458). An empty cursor reads the first page and a zero
// limit takes the server's.
func (c *Client) GetSandboxTraffic(ctx context.Context, id, cursor string, limit int) (SandboxTraffic, error) {
	var out SandboxTraffic
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id)+"/traffic"+pageQuery(cursor, limit), nil, &out)
}

// GetSandboxTrafficRefusals reads a page of the connections and lookups the
// session was refused, newest first.
func (c *Client) GetSandboxTrafficRefusals(ctx context.Context, id, cursor string, limit int) (SandboxTrafficRefusals, error) {
	var out SandboxTrafficRefusals
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id)+"/traffic/refusals"+pageQuery(cursor, limit), nil, &out)
}

// GetSandboxPrivateCalls reads a page of the session's private calls, newest
// minute first (ADR-20270101075000).
func (c *Client) GetSandboxPrivateCalls(ctx context.Context, id, cursor string, limit int) (SandboxPrivateCalls, error) {
	var out SandboxPrivateCalls
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id)+"/private-calls"+pageQuery(cursor, limit), nil, &out)
}

// GetSandboxPrivateRefusals reads a page of the session's refused private
// calls, newest first.
func (c *Client) GetSandboxPrivateRefusals(ctx context.Context, id, cursor string, limit int) (SandboxPrivateRefusals, error) {
	var out SandboxPrivateRefusals
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id)+"/private-calls/refusals"+pageQuery(cursor, limit), nil, &out)
}

// GetAppSandboxCalls reads a page of the private calls between an app and
// sandbox sessions, newest minute first.
func (c *Client) GetAppSandboxCalls(ctx context.Context, slug, cursor string, limit int) (AppSandboxCalls, error) {
	var out AppSandboxCalls
	return out, c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/sandbox-calls"+pageQuery(cursor, limit), nil, &out)
}

// GetAppSandboxRefusals reads a page of the refused private calls between an
// app and sandbox sessions, newest first.
func (c *Client) GetAppSandboxRefusals(ctx context.Context, slug, cursor string, limit int) (AppSandboxRefusals, error) {
	var out AppSandboxRefusals
	return out, c.do(ctx, "GET", "/v1/apps/"+url.PathEscape(slug)+"/sandbox-calls/refusals"+pageQuery(cursor, limit), nil, &out)
}

func pageQuery(cursor string, limit int) string {
	v := url.Values{}
	if cursor != "" {
		v.Set("cursor", cursor)
	}
	if limit > 0 {
		v.Set("limit", strconv.Itoa(limit))
	}
	if len(v) == 0 {
		return ""
	}
	return "?" + v.Encode()
}

// UpdateSandboxNetwork replaces a session's domain policy and/or its
// brokered credentials while it runs (ADR-20261210094342), and waits for its
// VM to apply the change.
func (c *Client) UpdateSandboxNetwork(ctx context.Context, id string, req UpdateSandboxNetworkRequest) (UpdateSandboxNetworkResponse, error) {
	var out UpdateSandboxNetworkResponse
	return out, c.do(ctx, "PATCH", "/v1/sandboxes/"+url.PathEscape(id)+"/network", req, &out)
}

// GetSandboxBrowserRequestRules reads a browser session's request rules and,
// while its browser runs, each rule's hits (ADR-20261214102716 §3).
func (c *Client) GetSandboxBrowserRequestRules(ctx context.Context, id string) (SandboxBrowserRequestRulesView, error) {
	var out SandboxBrowserRequestRulesView
	return out, c.do(ctx, "GET", "/v1/sandboxes/"+url.PathEscape(id)+"/browser/request-rules", nil, &out)
}

// SetSandboxBrowserRequestRules replaces a running browser session's
// request rules; empty rules clear them. AppliedRevision below Revision
// means the browser takes them once its queued actions are done.
func (c *Client) SetSandboxBrowserRequestRules(ctx context.Context, id string, rules SandboxBrowserRequestRules) (SandboxBrowserRequestRulesView, error) {
	var out SandboxBrowserRequestRulesView
	return out, c.do(ctx, "PUT", "/v1/sandboxes/"+url.PathEscape(id)+"/browser/request-rules", rules, &out)
}

// SandboxEgressPolicy reads the account's default web-mode egress policy
// (ADR-20261117091026 §1).
func (c *Client) SandboxEgressPolicy(ctx context.Context) (SandboxEgressPolicy, error) {
	var out SandboxEgressPolicy
	return out, c.do(ctx, "GET", "/v1/sandbox-egress-policy", nil, &out)
}

// SandboxPackagePolicy reads the account's rules for the packages its
// sessions install (ADR-20270101150000).
func (c *Client) SandboxPackagePolicy(ctx context.Context) (SandboxPackagePolicy, error) {
	var out SandboxPackagePolicy
	return out, c.do(ctx, "GET", "/v1/sandbox-package-policy", nil, &out)
}

// PutSandboxPackagePolicy replaces the account's package rules; the zero
// value clears them. Sessions admitted afterwards take them.
func (c *Client) PutSandboxPackagePolicy(ctx context.Context, p SandboxPackages) (SandboxPackagePolicy, error) {
	var out SandboxPackagePolicy
	return out, c.do(ctx, "PUT", "/v1/sandbox-package-policy", p, &out)
}

// SandboxEgressAddresses lists the addresses sessions with static egress
// leave from (ADR-20261220090000 §2).
func (c *Client) SandboxEgressAddresses(ctx context.Context) (SandboxEgressAddresses, error) {
	var out SandboxEgressAddresses
	return out, c.do(ctx, "GET", "/v1/sandbox-egress-addresses", nil, &out)
}

// PutSandboxEgressPolicy replaces the account's default web-mode egress
// policy; empty lists clear it. Sessions admitted afterwards take it.
func (c *Client) PutSandboxEgressPolicy(ctx context.Context, p SandboxEgressPolicy) (SandboxEgressPolicy, error) {
	if p.Allow == nil {
		p.Allow = []string{}
	}
	if p.Deny == nil {
		p.Deny = []string{}
	}
	var out SandboxEgressPolicy
	return out, c.do(ctx, "PUT", "/v1/sandbox-egress-policy", p, &out)
}

// ListSandboxesNamed is the account's open session of a name
// (ADR-20261224200000 §1), or an empty page.
func (c *Client) ListSandboxesNamed(ctx context.Context, name string) (SandboxList, error) {
	var out SandboxList
	return out, c.do(ctx, "GET", "/v1/sandboxes?name="+url.QueryEscape(name), nil, &out)
}

// SandboxNetworkPolicies lists the account's named network policies
// (ADR-20261230143000).
func (c *Client) SandboxNetworkPolicies(ctx context.Context) (SandboxNetworkPolicyList, error) {
	var out SandboxNetworkPolicyList
	return out, c.do(ctx, "GET", "/v1/sandbox-network-policies", nil, &out)
}

// SandboxNetworkPolicy reads the network policy called name.
func (c *Client) SandboxNetworkPolicy(ctx context.Context, name string) (SandboxNetworkPolicy, error) {
	var out SandboxNetworkPolicy
	return out, c.do(ctx, "GET", "/v1/sandbox-network-policies/"+url.PathEscape(name), nil, &out)
}

// PutSandboxNetworkPolicy creates the network policy called name or replaces
// its rules. Sessions already on it take the new rules within seconds.
func (c *Client) PutSandboxNetworkPolicy(ctx context.Context, name string, p PutSandboxNetworkPolicyRequest) (SandboxNetworkPolicy, error) {
	var out SandboxNetworkPolicy
	return out, c.do(ctx, "PUT", "/v1/sandbox-network-policies/"+url.PathEscape(name), p, &out)
}

// DeleteSandboxNetworkPolicy deletes a network policy; it is refused while a
// session that has not ended uses it.
func (c *Client) DeleteSandboxNetworkPolicy(ctx context.Context, name string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-network-policies/"+url.PathEscape(name), nil, nil)
}

// SandboxPreviewPolicy reads the account's default IP allowlist of sandbox
// ports (ADR-20261224140700 §2).
func (c *Client) SandboxPreviewPolicy(ctx context.Context) (SandboxPreviewPolicy, error) {
	var out SandboxPreviewPolicy
	return out, c.do(ctx, "GET", "/v1/sandbox-preview-policy", nil, &out)
}

// PutSandboxPreviewPolicy replaces the account's default IP allowlist; an
// empty list clears it. Live sessions take it within seconds.
func (c *Client) PutSandboxPreviewPolicy(ctx context.Context, p SandboxPreviewPolicy) (SandboxPreviewPolicy, error) {
	if p.AllowedIPs == nil {
		p.AllowedIPs = []string{}
	}
	var out SandboxPreviewPolicy
	return out, c.do(ctx, "PUT", "/v1/sandbox-preview-policy", p, &out)
}

// SandboxPreviewDomains lists the account's own domains for sandbox previews
// (ADR-20261225220552).
func (c *Client) SandboxPreviewDomains(ctx context.Context) (SandboxPreviewDomainList, error) {
	var out SandboxPreviewDomainList
	return out, c.do(ctx, "GET", "/v1/sandbox-preview-domains", nil, &out)
}

// CreateSandboxPreviewDomain registers a domain; its answer lists the DNS
// records to publish.
func (c *Client) CreateSandboxPreviewDomain(ctx context.Context, in CreateSandboxPreviewDomainRequest) (SandboxPreviewDomain, error) {
	var out SandboxPreviewDomain
	return out, c.do(ctx, "POST", "/v1/sandbox-preview-domains", in, &out)
}

// SandboxPreviewDomain reads one domain with its last checked state.
func (c *Client) SandboxPreviewDomain(ctx context.Context, domain string) (SandboxPreviewDomain, error) {
	var out SandboxPreviewDomain
	return out, c.do(ctx, "GET", "/v1/sandbox-preview-domains/"+url.PathEscape(domain), nil, &out)
}

// VerifySandboxPreviewDomain checks a domain's DNS records now.
func (c *Client) VerifySandboxPreviewDomain(ctx context.Context, domain string) (SandboxPreviewDomain, error) {
	var out SandboxPreviewDomain
	return out, c.do(ctx, "POST", "/v1/sandbox-preview-domains/"+url.PathEscape(domain)+"/verify", nil, &out)
}

// DeleteSandboxPreviewDomain removes a domain; its preview addresses stop
// answering within seconds.
func (c *Client) DeleteSandboxPreviewDomain(ctx context.Context, domain string) error {
	return c.do(ctx, "DELETE", "/v1/sandbox-preview-domains/"+url.PathEscape(domain), nil, nil)
}

// PauseSandbox asks for a persistent session's pause (ADR-20261122132055);
// the session answers pausing until its capture is taken.
func (c *Client) PauseSandbox(ctx context.Context, id string) (Sandbox, error) {
	return c.PauseSandboxWith(ctx, id, PauseSandboxRequest{})
}

// PauseSandboxWith is PauseSandbox with a mode (ADR-20261224185300).
func (c *Client) PauseSandboxWith(ctx context.Context, id string, req PauseSandboxRequest) (Sandbox, error) {
	var out Sandbox
	return out, c.do(ctx, "POST", "/v1/sandboxes/"+url.PathEscape(id)+"/pause", req, &out)
}

// ResumeSandbox asks for a paused persistent session's resume.
func (c *Client) ResumeSandbox(ctx context.Context, id string) (Sandbox, error) {
	return c.ResumeSandboxWith(ctx, id, ResumeSandboxRequest{})
}

// ResumeSandboxWith is ResumeSandbox with options (ADR-20261209094558
// amendment 1).
func (c *Client) ResumeSandboxWith(ctx context.Context, id string, req ResumeSandboxRequest) (Sandbox, error) {
	var out Sandbox
	return out, c.do(ctx, "POST", "/v1/sandboxes/"+url.PathEscape(id)+"/resume", req, &out)
}

// CreateSandbox queues one session (ADR-20261027090013 §3).
func (c *Client) CreateSandbox(ctx context.Context, req CreateSandboxRequest) (Sandbox, error) {
	var out Sandbox
	return out, c.do(ctx, "POST", "/v1/sandboxes", req, &out)
}

// CreateSandboxes queues req.Count sessions alike in one request, admitted
// whole or not at all (ADR-20261027090013 item 16).
func (c *Client) CreateSandboxes(ctx context.Context, req CreateSandboxesRequest) (CreateSandboxesResponse, error) {
	var out CreateSandboxesResponse
	return out, c.do(ctx, "POST", "/v1/sandboxes:batch_create", req, &out)
}

// ForkSandbox starts sessions from a running or paused session's memory
// and volume (ADR-20261122132055 §3).
func (c *Client) ForkSandbox(ctx context.Context, id string, req ForkSandboxRequest) (ForkSandboxResponse, error) {
	var out ForkSandboxResponse
	return out, c.do(ctx, "POST", "/v1/sandboxes/"+url.PathEscape(id)+"/fork", req, &out)
}

// CloseSandbox closes a session; its VM, memory and workspace go with it.
func (c *Client) CloseSandbox(ctx context.Context, id string) (Sandbox, error) {
	var out Sandbox
	return out, c.do(ctx, "DELETE", "/v1/sandboxes/"+url.PathEscape(id), nil, &out)
}
