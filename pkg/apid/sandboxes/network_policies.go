package sandboxes

// Named network policies (ADR-20261230143000): an account's egress rules under
// a name, for many web-mode sessions. A session's effective rules are what its
// account's policy, its named policy and its own rules all open. An edit
// computes them again for every session on the policy, through the live
// network update path (ADR-20261210094342).

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	networkPolicySweepEvery   = 2 * time.Second
	networkPolicySweepBatch   = 200
	networkPolicySweepWorkers = 8
)

// NetworkPolicyStore keeps accounts' named network policies;
// *agentstore.Store implements it.
type NetworkPolicyStore interface {
	NetworkUpdateStore
	EgressPolicyStore
	PutNetworkPolicy(ctx context.Context, accountID string, p agentstore.NetworkPolicy, max int) (agentstore.NetworkPolicyInfo, error)
	NetworkPolicies(ctx context.Context, accountID string) ([]agentstore.NetworkPolicyInfo, error)
	NetworkPolicyInfo(ctx context.Context, accountID, name string) (agentstore.NetworkPolicyInfo, error)
	NetworkPolicy(ctx context.Context, accountID, name string) (agentstore.NetworkPolicy, error)
	DeleteNetworkPolicy(ctx context.Context, accountID, name string) error
	SandboxesBehindNetworkPolicy(ctx context.Context, after string, max int) ([]agentstore.SandboxBehindPolicy, error)
	MarkSandboxNetworkPolicy(ctx context.Context, accountID, id string, revision int64, p agentstore.NetworkPolicy) error
}

func networkPolicyProblem(err error, name string) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxNetworkPolicyNotFound, "Network policy not found",
			fmt.Sprintf("the account has no network policy named %q; list them with GET /v1/sandbox-network-policies", name))
	case errors.Is(err, agentstore.ErrNetworkPolicyInUse):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxNetworkPolicyInUse, "Network policy in use",
			fmt.Sprintf("a session that has not ended, or a saved checkpoint, uses the network policy %q; close or move the session, or delete the checkpoint, first", name))
	}
	return nil
}

func errNetworkPoliciesOff() *api.Problem {
	return api.ErrSandboxUnsupported("network.policy", "named network policies are not on for this control plane yet")
}

// networkPolicies answers the policy store, or writes why there is none.
func (h *Handler) networkPolicies(w http.ResponseWriter) (NetworkPolicyStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(NetworkPolicyStore)
	switch {
	case !ok:
		api.WriteProblem(w, api.ErrCapacity("network policies are unavailable on this control-plane host"))
	case !h.NetworkPolicies:
		api.WriteProblem(w, errNetworkPoliciesOff())
	default:
		return store, true
	}
	return nil, false
}

// PutNetworkPolicy handles PUT /v1/sandbox-network-policies/{name}: it
// creates the policy or replaces its rules, and sessions already on it take
// them within seconds.
func (h *Handler) PutNetworkPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.networkPolicies(w)
	if !ok {
		return
	}
	var body api.PutSandboxNetworkPolicyRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	p, prob := h.newNetworkPolicy(r.Context(), acct, r.PathValue("name"), body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	out, err := store.PutNetworkPolicy(r.Context(), acct.ID, p, api.SandboxNetworkPoliciesMax[acct.Plan.PlanIndex()])
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.network_policy.put", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.network_policy.updated", acct.ID, map[string]any{"name": p.Name, "revision": out.Revision,
			"allow": len(p.Allow), "deny": len(p.Deny), "report": p.Report, "upload_limit_mb": p.UploadLimitMB, "sandboxes": out.Active, "by": sessionCreator(r, acct)})
	}
	httpkit.WriteJSON(w, http.StatusOK, networkPolicyView(out))
}

// newNetworkPolicy checks a policy's name and rules. Its allow rules must
// fall under the account's policy, as a session's own must.
func (h *Handler) newNetworkPolicy(ctx context.Context, acct state.Account, name string, body api.PutSandboxNetworkPolicyRequest) (
	agentstore.NetworkPolicy, *api.Problem) {
	p := agentstore.NetworkPolicy{Name: name}
	if !api.ValidSandboxNetworkPolicyName(name) {
		return p, api.ErrValidation("the policy name must be 1-63 lowercase letters, digits and dashes, starting with a letter or digit, " +
			`and not "none"`)
	}
	switch body.Enforcement {
	case "", api.SandboxEnforcementEnforce:
	case api.SandboxEnforcementReport:
		if !h.TrafficLog {
			return p, api.ErrSandboxUnsupported("enforcement", "report-only egress rules are not on for this control plane yet")
		}
		p.Report = true
	default:
		return p, api.ErrValidation("enforcement must be enforce or report")
	}
	if len(body.Allow)+len(body.Deny) == 0 && body.UploadLimitMB == 0 {
		return p, api.ErrValidation("give the policy a rule in allow or deny, or an upload_limit_mb")
	}
	prob := h.validUploadLimit("upload_limit_mb", body.UploadLimitMB)
	if prob != nil {
		return p, prob
	}
	p.UploadLimitMB = body.UploadLimitMB
	if p.Allow, prob = validRules("allow", body.Allow, false, h.EgressIPv6); prob != nil {
		return p, prob
	}
	if p.Deny, prob = validRules("deny", body.Deny, true, h.EgressIPv6); prob != nil {
		return p, prob
	}
	if n := len(p.Deny); n > api.SandboxNetworkPolicyDenyRulesMax {
		return p, api.ErrValidation(fmt.Sprintf("a network policy holds at most %d deny rules (SandboxNetworkPolicyDenyRulesMax); got %d",
			api.SandboxNetworkPolicyDenyRulesMax, n)).WithLimit(int64(api.SandboxNetworkPolicyDenyRulesMax), int64(n))
	}
	if !h.EgressPolicy {
		return p, api.ErrSandboxUnsupported("network policy", "egress policies are not on for this control plane yet")
	}
	if prob := h.addressRules(acct, p.Allow, p.Deny, false); prob != nil {
		return p, prob
	}
	account, prob := h.egressPolicy(ctx, acct)
	if prob != nil {
		return p, prob
	}
	if len(account.Allow) > 0 {
		for _, r := range p.Allow {
			if !api.SandboxEgressRuleCovered(r, account.Allow) {
				return p, api.ErrValidation(fmt.Sprintf("allow rule %q is outside the account's egress policy, which a network policy "+
					"can narrow but not widen", r))
			}
		}
	}
	return p, nil
}

// ListNetworkPolicies handles GET /v1/sandbox-network-policies.
func (h *Handler) ListNetworkPolicies(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.networkPolicies(w)
	if !ok {
		return
	}
	list, err := store.NetworkPolicies(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.network_policy.list", err))
		return
	}
	out := api.SandboxNetworkPolicyList{Items: make([]api.SandboxNetworkPolicy, 0, len(list))}
	for _, p := range list {
		out.Items = append(out.Items, networkPolicyView(p))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetNetworkPolicy handles GET /v1/sandbox-network-policies/{name}.
func (h *Handler) GetNetworkPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.networkPolicies(w)
	if !ok {
		return
	}
	p, err := store.NetworkPolicyInfo(r.Context(), acct.ID, r.PathValue("name"))
	if err != nil {
		h.writeNetworkPolicyError(w, acct, "sandbox.network_policy.get", r.PathValue("name"), err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, networkPolicyView(p))
}

// DeleteNetworkPolicy handles DELETE /v1/sandbox-network-policies/{name}. A
// policy stays while a session not yet ended, or a saved checkpoint, uses it.
func (h *Handler) DeleteNetworkPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.networkPolicies(w)
	if !ok {
		return
	}
	name := r.PathValue("name")
	if err := store.DeleteNetworkPolicy(r.Context(), acct.ID, name); err != nil {
		h.writeNetworkPolicyError(w, acct, "sandbox.network_policy.delete", name, err)
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.network_policy.deleted", acct.ID, map[string]any{"name": name, "by": sessionCreator(r, acct)})
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) writeNetworkPolicyError(w http.ResponseWriter, acct state.Account, operation, name string, err error) {
	prob := networkPolicyProblem(err, name)
	if prob == nil {
		prob = h.problem(acct, operation, err)
	}
	api.WriteProblem(w, prob)
}

func networkPolicyView(p agentstore.NetworkPolicyInfo) api.SandboxNetworkPolicy {
	out := api.SandboxNetworkPolicy{Name: p.Name, Allow: append([]string{}, p.Allow...), Deny: append([]string{}, p.Deny...),
		Enforcement: api.SandboxEnforcementEnforce, Revision: p.Revision, UploadLimitMB: p.UploadLimitMB,
		Sandboxes: api.SandboxNetworkPolicyUse{Active: p.Active, Pending: p.Pending}, CreatedAt: p.CreatedAt, UpdatedAt: p.UpdatedAt}
	if p.Report {
		out.Enforcement = api.SandboxEnforcementReport
	}
	return out
}

// namedPolicy resolves network.policy; nil is no policy. kept is the policy
// the session already has: it resolves with the switch off too, so turning
// the switch off never freezes a running session's network.
func (h *Handler) namedPolicy(ctx context.Context, acct state.Account, name, kept string) (*agentstore.NetworkPolicy, *api.Problem) {
	if name == "" || name == api.SandboxNetworkPolicyNone {
		return nil, nil
	}
	store, ok := h.Store.(NetworkPolicyStore)
	if !ok || !h.NetworkPolicies && name != kept {
		return nil, errNetworkPoliciesOff()
	}
	p, err := store.NetworkPolicy(ctx, acct.ID, name)
	if err != nil {
		prob := networkPolicyProblem(err, name)
		if prob == nil {
			return nil, h.problem(acct, "sandbox.network_policy.find", err)
		}
		prob.Status = http.StatusUnprocessableEntity
		return nil, prob
	}
	return &p, nil
}

// withinPolicy keeps a session's own rules inside its named policy, which
// they can narrow but not widen. A policy that only reports bounds nothing.
func withinPolicy(p *agentstore.NetworkPolicy, allow, deny []string) *api.Problem {
	if p == nil {
		return nil
	}
	if n := len(deny); n > api.SandboxNetworkPolicyOwnDenyRulesMax {
		return api.ErrValidation(fmt.Sprintf("a session on a network policy adds at most %d deny rules (SandboxNetworkPolicyOwnDenyRulesMax); got %d",
			api.SandboxNetworkPolicyOwnDenyRulesMax, n)).WithLimit(int64(api.SandboxNetworkPolicyOwnDenyRulesMax), int64(n))
	}
	if p.Report || len(p.Allow) == 0 {
		return nil
	}
	for _, r := range allow {
		if !api.SandboxEgressRuleCovered(r, p.Allow) {
			return api.ErrValidation(fmt.Sprintf("network.allow rule %q is outside the network policy %q, which a session can narrow "+
				"but not widen", r, p.Name))
		}
	}
	return nil
}

// policyCeiling is the most a session on p may reach: the account's policy
// narrowed by p, unless p only reports.
func policyCeiling(account agentstore.SandboxEgressPolicy, p *agentstore.NetworkPolicy) agentstore.SandboxEgressPolicy {
	if p == nil || p.Report {
		return account
	}
	return agentstore.SandboxEgressPolicy{Allow: api.SandboxEgressIntersect(p.Allow, account.Allow), Deny: unionRules(account.Deny, p.Deny)}
}

type egressRules struct{ allow, deny, reportAllow, reportDeny []string }

// effectiveEgress computes the rules of a session on p: what the account's
// policy, p and the session's own rules all open, less what any of them
// denies. The rules of a side that only reports go to the reported lists
// instead. Own rules that p no longer covers open nothing, so an edit of p
// narrows the sessions that narrowed it too.
//
// creds' hosts join a session's own allow list as they do at create, inside
// p. The hosts of a forward credential whose service is closed are denied:
// the gateway, not the session, reaches that service, so no rule on the
// service itself would stop it. proxied drops the rules a customer egress
// proxy cannot carry.
func effectiveEgress(account agentstore.SandboxEgressPolicy, p agentstore.NetworkPolicy, own agentstore.SandboxOwnEgress,
	creds []api.SandboxCredentialView, proxied bool) egressRules {
	ceiling := policyCeiling(account, &p)
	e := egressRules{allow: ceiling.Allow, deny: ceiling.Deny}
	if p.Report {
		e.reportAllow, e.reportDeny = p.Allow, p.Deny
	}
	if own.Report {
		e.reportAllow, e.reportDeny = api.SandboxEgressIntersect(own.Allow, e.reportAllow), unionRules(e.reportDeny, own.Deny)
	} else {
		e.allow, e.deny = api.SandboxEgressIntersect(own.Allow, e.allow), unionRules(e.deny, own.Deny)
	}
	e.deny = unionRules(e.deny, closedForwardHosts(creds, ceiling.Allow, e.deny))
	if len(e.allow) == 0 {
		return e
	}
	allow := slices.Clone(e.allow)
	for _, c := range creds {
		if c.Use == api.SandboxCredentialUseRules {
			continue
		}
		for _, host := range c.Hosts {
			rule := api.SandboxCredentialHostRule(host)
			if (len(ceiling.Allow) == 0 || api.SandboxCredentialHostAllowed(host, ceiling.Allow)) && !api.SandboxEgressRuleCovered(rule, allow) {
				allow = append(allow, rule)
			}
		}
	}
	if proxied {
		allow = slices.DeleteFunc(allow, func(r string) bool { return api.SandboxEgressRulesExtended([]string{r}) })
	}
	e.allow = api.SandboxEgressBounded(allow)
	if slices.Contains(e.allow, api.SandboxEgressNothing) {
		e.deny = unionRules(e.deny, []string{api.SandboxEgressNothing})
	}
	return e
}

// closedForwardHosts are the host rules of the forward credentials that a
// session under allow and deny may no longer use.
func closedForwardHosts(creds []api.SandboxCredentialView, allow, deny []string) []string {
	var hosts []string
	for _, c := range creds {
		if c.Use != api.SandboxCredentialUseForward {
			continue
		}
		u, err := url.Parse(c.URL)
		if err == nil && forwardOpen(u.Hostname(), allow, deny) {
			continue
		}
		for _, host := range c.Hosts {
			hosts = append(hosts, api.SandboxCredentialHostRule(host))
		}
	}
	return hosts
}

// forwardOpen reports whether a forward may reach the service on host.
func forwardOpen(host string, allow, deny []string) bool {
	return !api.SandboxEgressRuleCovered(host, deny) && (len(allow) == 0 || api.SandboxCredentialHostAllowed(host, allow))
}

// startRules are the rules of sessions started from source's memory (forks
// and checkpoint starts) under its policy as it is now. The source may have
// ended, or run on a node that takes no live update, so its row can hold
// rules the policy has since closed. nil: it has no policy.
func (h *Handler) startRules(ctx context.Context, accountID, sourceID string, credentials bool) (*agentstore.SandboxPolicyRules, error) {
	store, ok := h.Store.(NetworkPolicyStore)
	if !ok || sourceID == "" {
		return nil, nil //nolint:nilnil // nil is documented: no policy.
	}
	src, err := h.Store.Sandbox(ctx, accountID, sourceID)
	if err != nil {
		return nil, fmt.Errorf("read the source's network policy: %w", err)
	}
	if src.NetworkPolicy == "" {
		return nil, nil //nolint:nilnil // as above.
	}
	cur, err := store.SandboxNetworkState(ctx, accountID, sourceID)
	if err != nil {
		return nil, fmt.Errorf("read the source's network: %w", err)
	}
	p, err := store.NetworkPolicy(ctx, accountID, src.NetworkPolicy)
	if err != nil {
		return nil, fmt.Errorf("read network policy %q: %w", src.NetworkPolicy, err)
	}
	account, err := store.SandboxEgressPolicy(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("read the account's egress policy: %w", err)
	}
	creds := src.Credentials
	if !credentials {
		creds = nil
	}
	e := effectiveEgress(account, p, src.OwnEgress, creds, cur.EgressProxied)
	return &agentstore.SandboxPolicyRules{Policy: p, EgressAllow: e.allow, EgressDeny: e.deny,
		EgressReportAllow: e.reportAllow, EgressReportDeny: e.reportDeny, UploadLimitMB: uploadLimitInForce(&p, src.OwnEgress)}, nil
}

func unionRules(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

// RunNetworkPolicySweep brings sessions behind their named policy up to date
// until ctx ends. Every apid may run it: each write checks the revision it
// was built from.
func (h *Handler) RunNetworkPolicySweep(ctx context.Context) {
	store, ok := h.Store.(NetworkPolicyStore)
	if !ok || !h.NetworkPolicies {
		return
	}
	ticker := time.NewTicker(networkPolicySweepEvery)
	defer ticker.Stop()
	for {
		h.sweepNetworkPolicies(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// sweepNetworkPolicies makes one pass over all sessions that are behind. A
// session that cannot change now, such as one whose VM is booting, is left
// for the next pass and does not hold up the others.
func (h *Handler) sweepNetworkPolicies(ctx context.Context, store NetworkPolicyStore) {
	for after := ""; ; {
		behind, err := store.SandboxesBehindNetworkPolicy(ctx, after, networkPolicySweepBatch)
		if err != nil {
			h.warnNetworkPolicy(ctx, "list sandboxes behind their network policy", "", err)
			return
		}
		work := make(chan agentstore.SandboxBehindPolicy)
		var wg sync.WaitGroup
		for range min(networkPolicySweepWorkers, len(behind)) {
			wg.Go(func() {
				for s := range work {
					if err := h.applyNetworkPolicy(ctx, store, s); err != nil {
						h.warnNetworkPolicy(ctx, "apply network policy to sandbox", s.ID, err)
					}
				}
			})
		}
		for _, s := range behind {
			work <- s
		}
		close(work)
		wg.Wait()
		if len(behind) < networkPolicySweepBatch || ctx.Err() != nil {
			return
		}
		after = behind[len(behind)-1].ID
	}
}

func (h *Handler) warnNetworkPolicy(ctx context.Context, msg, sandboxID string, err error) {
	if h.Log != nil && ctx.Err() == nil {
		h.Log.WarnContext(ctx, msg, "sandbox_id", sandboxID, "err", err)
	}
}

// applyNetworkPolicy gives one session its policy's current rules. The
// revision is read first, so a change landing in between fails the write.
func (h *Handler) applyNetworkPolicy(ctx context.Context, store NetworkPolicyStore, s agentstore.SandboxBehindPolicy) error {
	cur, err := store.SandboxNetworkState(ctx, s.AccountID, s.ID)
	if err != nil {
		return err
	}
	if canChange := networkUpdatable(cur) == nil; !canChange {
		return nil // for the next pass
	}
	sb, err := h.Store.Sandbox(ctx, s.AccountID, s.ID)
	if err != nil {
		return err
	}
	if sb.NetworkPolicy == "" {
		return nil
	}
	p, err := store.NetworkPolicy(ctx, s.AccountID, sb.NetworkPolicy)
	if err != nil {
		return err
	}
	account, err := store.SandboxEgressPolicy(ctx, s.AccountID)
	if err != nil {
		return err
	}
	e := effectiveEgress(account, p, sb.OwnEgress, sb.Credentials, cur.EgressProxied)
	upload := uploadLimitInForce(&p, sb.OwnEgress)
	if slices.Equal(e.allow, sb.EgressAllow) && slices.Equal(e.deny, sb.EgressDeny) &&
		slices.Equal(e.reportAllow, sb.EgressReportAllow) && slices.Equal(e.reportDeny, sb.EgressReportDeny) && upload == sb.UploadLimitMB {
		err = store.MarkSandboxNetworkPolicy(ctx, s.AccountID, s.ID, cur.Revision, p)
		return ignoreNetworkRace(err)
	}
	change := agentstore.SandboxNetworkChange{ExpectedRevision: cur.Revision, EgressAllow: e.allow, EgressDeny: e.deny,
		EgressReportAllow: e.reportAllow, EgressReportDeny: e.reportDeny, NetworkPolicy: &p, OwnEgress: sb.OwnEgress, UploadLimitMB: upload}
	rev, _, err := store.UpdateSandboxNetwork(ctx, s.AccountID, s.ID, change)
	if err != nil {
		return ignoreNetworkRace(err)
	}
	h.auditNetwork(ctx, sb, rev, change, "network_policy:"+p.Name)
	return nil
}

// ignoreNetworkRace drops the errors of a session that changed or ended
// under the sweep; the next pass sees it again if it is still behind.
func ignoreNetworkRace(err error) error {
	if errors.Is(err, agentstore.ErrSandboxNetworkConflict) || errors.Is(err, agentstore.ErrSandboxNetworkRefused) ||
		errors.Is(err, agentstore.ErrNetworkPolicyGone) {
		return nil
	}
	return err
}
