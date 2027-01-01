package sandboxes

// Live network updates (ADR-20261210094342): PATCH /v1/sandboxes/{id}/network
// replaces a session's domain policy, within the account's, and its brokered
// credentials whole, then waits for the session's VM to run the change.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// NetworkUpdateStore keeps sessions' network revisions; *agentstore.Store
// implements it.
type NetworkUpdateStore interface {
	SandboxNetworkState(ctx context.Context, accountID, id string) (agentstore.SandboxNetworkState, error)
	UpdateSandboxNetwork(ctx context.Context, accountID, id string, c agentstore.SandboxNetworkChange) (int64, string, error)
}

// networkUpdatePoll is how often apid reads whether the VM applied a change.
const networkUpdatePoll = 200 * time.Millisecond

// networkLiveState: the session's VM runs, or may run on (a refused pause
// leaves it ready).
func networkLiveState(state string) bool {
	return state == agentstore.SandboxReady || state == agentstore.SandboxFrozen || state == agentstore.SandboxPausing
}

func networkEnded(state string) bool {
	return state == agentstore.SandboxClosed || state == agentstore.SandboxExpired || state == agentstore.SandboxFailed
}

// UpdateNetwork handles PATCH /v1/sandboxes/{id}/network.
func (h *Handler) UpdateNetwork(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(NetworkUpdateStore)
	if !ok || !h.NetworkUpdate {
		api.WriteProblem(w, api.ErrSandboxUnsupported("network", "changing a running session's network is not on for this control plane yet"))
		return
	}
	var body api.UpdateSandboxNetworkRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if body.Network == nil && body.Credentials == nil && body.UploadLimitMB == nil {
		api.WriteProblem(w, api.ErrValidation("give network, credentials or upload_limit_mb"))
		return
	}
	// The revision is read before the session row the change is built from:
	// a change landing between the two reads then fails the write's revision
	// check instead of being undone by it.
	cur, curErr := store.SandboxNetworkState(r.Context(), acct.ID, r.PathValue("id"))
	sb, ok := h.executionSandbox(w, r, acct, "sandbox.network.update")
	if !ok {
		return
	}
	if curErr != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.network.update", curErr))
		return
	}
	out, prob := h.updateNetwork(r, acct, store, sb, cur, body)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// updateNetwork records one change and waits for the session to take it.
func (h *Handler) updateNetwork(r *http.Request, acct state.Account, store NetworkUpdateStore, sb agentstore.Sandbox,
	cur agentstore.SandboxNetworkState, body api.UpdateSandboxNetworkRequest) (api.UpdateSandboxNetworkResponse, *api.Problem) {
	if prob := networkUpdatable(cur); prob != nil {
		return api.UpdateSandboxNetworkResponse{}, prob
	}
	change, a, prob := h.networkChange(r, acct, sb, cur, body)
	if prob != nil {
		return api.UpdateSandboxNetworkResponse{}, prob
	}
	if prob := credentialsUpdatable(cur, change); prob != nil {
		return api.UpdateSandboxNetworkResponse{}, prob
	}
	change.ExpectedRevision = cur.Revision
	rev, st, err := store.UpdateSandboxNetwork(r.Context(), acct.ID, sb.ID, change)
	switch {
	case errors.Is(err, agentstore.ErrSandboxNetworkConflict):
		return api.UpdateSandboxNetworkResponse{}, api.NewProblem(http.StatusConflict, api.CodeConflict, "Network changed",
			"another change to the session's network landed first; nothing changed. Read the session and try again")
	case errors.Is(err, agentstore.ErrSandboxNetworkRefused):
		// The session ended, or moved to a node without live updates,
		// between the read and the write; nothing changed.
		return api.UpdateSandboxNetworkResponse{}, api.NewProblem(http.StatusConflict, api.CodeSandboxNetworkUpdateUnsupported,
			"Network change refused", "the session ended or its node cannot apply a network change to a running session; nothing changed")
	case err != nil:
		return api.UpdateSandboxNetworkResponse{}, h.problem(acct, "sandbox.network.update", err)
	}
	h.auditNetwork(r.Context(), sb, rev, change, sessionCreator(r, acct))
	applied, prob := h.awaitNetwork(r.Context(), store, acct.ID, sb.ID, rev, st)
	if prob != nil {
		return api.UpdateSandboxNetworkResponse{}, prob
	}
	out := api.UpdateSandboxNetworkResponse{SandboxID: sb.ID, Revision: rev, Applied: applied,
		Network: networkView(sb.NetworkMode, a.EgressAllow, a.EgressDeny, a.EgressReportAllow, a.EgressReportDeny), Credentials: sb.Credentials}
	out.Network.UploadLimitMB = change.UploadLimitMB
	if a.NetworkPolicy != nil {
		out.Network.Policy = a.NetworkPolicy.Name
	}
	if change.ReplaceCredentials {
		out.Credentials = a.Credentials
	}
	if out.Credentials == nil {
		out.Credentials = []api.SandboxCredentialView{}
	}
	return out, nil
}

// networkUpdatable refuses a change nothing could apply: an ended session,
// a booting one whose node is not known to apply live updates yet, or a
// running one whose node predates them (ADR-20261210094342 §2).
func networkUpdatable(cur agentstore.SandboxNetworkState) *api.Problem {
	switch {
	case networkEnded(cur.State):
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Session ended", "the session has ended; its network cannot change")
	case (cur.State == agentstore.SandboxStarting || cur.State == agentstore.SandboxResuming) && !cur.LiveUpdate:
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Session starting",
			"the session's VM is starting; change its network once it is ready")
	case networkLiveState(cur.State) && !cur.LiveUpdate:
		return api.NewProblem(http.StatusConflict, api.CodeSandboxNetworkUpdateUnsupported, "Network change unsupported",
			"this session runs on a node that cannot change a running session's network; sessions started after the next release can")
	}
	return nil
}

// hasTypedCredential reports whether a session has, or a network update
// asks for, a typed credential.
func hasTypedCredential(have []api.SandboxCredentialView, asked []api.SandboxCredential) bool {
	for _, c := range have {
		if c.Use == api.SandboxCredentialUseType {
			return true
		}
	}
	for _, c := range asked {
		if c.Typed() {
			return true
		}
	}
	return false
}

// hasRegistryCredential reports whether a session holds a registry login.
func hasRegistryCredential(have []api.SandboxCredentialView) bool {
	return slices.ContainsFunc(have, func(c api.SandboxCredentialView) bool { return c.Registry != "" })
}

// credentialsUpdatable refuses to give brokered credentials to a running
// session whose VM is not registered with the agent egress gateway, which
// brokers them; such a VM would end rather than take them.
func credentialsUpdatable(cur agentstore.SandboxNetworkState, change agentstore.SandboxNetworkChange) *api.Problem {
	if !change.ReplaceCredentials || len(change.CredentialsSealed) == 0 || cur.CredentialsUpdate {
		return nil
	}
	if cur.State == agentstore.SandboxQueued || cur.State == agentstore.SandboxPaused {
		return nil
	}
	return api.NewProblem(http.StatusConflict, api.CodeSandboxNetworkUpdateUnsupported, "Credentials unsupported",
		"this running session cannot take brokered credentials, since it started without the egress gateway that brokers them; "+
			"pause it, change its credentials, then resume it, or start a new session with them")
}

// networkChange builds the session's new policy as create would: the
// account's policy merged in, credentials checked and sealed, and their
// hosts joined to the allow list.
func (h *Handler) networkChange(r *http.Request, acct state.Account, sb agentstore.Sandbox, cur agentstore.SandboxNetworkState,
	body api.UpdateSandboxNetworkRequest) (
	agentstore.SandboxNetworkChange, agentstore.SandboxAdmission, *api.Problem) {
	ctx := r.Context()
	a := agentstore.SandboxAdmission{AccountID: acct.ID, NetworkMode: sb.NetworkMode, EgressAllow: slices.Clone(sb.EgressAllow),
		EgressDeny: slices.Clone(sb.EgressDeny), EgressReportAllow: sb.EgressReportAllow, EgressReportDeny: sb.EgressReportDeny}
	if n := body.Network; n != nil {
		if n.Mode != "" && n.Mode != sb.NetworkMode {
			return agentstore.SandboxNetworkChange{}, a, api.ErrValidation("network.mode cannot change on a running session; start a new one")
		}
		if n.EgressProxy != "" {
			return agentstore.SandboxNetworkChange{}, a, api.ErrValidation("network.egress_proxy cannot change on a running session; start a new one")
		}
		if n.UploadLimitMB != 0 || n.Upload != nil {
			return agentstore.SandboxNetworkChange{}, a, api.ErrValidation("give upload_limit_mb beside network, so changing it keeps the session's rules")
		}
		a.EgressAllow, a.EgressDeny, a.EgressReportAllow, a.EgressReportDeny = nil, nil, nil, nil
		if n.Policy == "" && sb.NetworkPolicy != "" {
			// An omitted policy is kept, so a change of the session's own
			// rules never drops the limit by accident.
			kept := *n
			kept.Policy = sb.NetworkPolicy
			n = &kept
		}
		if prob := h.applyEgress(ctx, acct, &a, n, egressFrom{policy: sb.NetworkPolicy, proxied: cur.EgressProxied}); prob != nil {
			return agentstore.SandboxNetworkChange{}, a, prob
		}
		if prob := h.addressRules(acct, a.EgressAllow, a.EgressDeny, cur.EgressProxied); prob != nil {
			return agentstore.SandboxNetworkChange{}, a, prob
		}
	}
	if body.Network == nil && sb.NetworkPolicy != "" {
		if prob := h.keepPolicy(ctx, acct, sb, cur, body.Credentials == nil, &a); prob != nil {
			return agentstore.SandboxNetworkChange{}, a, prob
		}
	}
	a.OwnEgress.UploadLimitMB = sb.OwnEgress.UploadLimitMB
	if mb := body.UploadLimitMB; mb != nil {
		if sb.NetworkMode != api.SandboxNetworkWeb {
			return agentstore.SandboxNetworkChange{}, a, api.ErrValidation("upload_limit_mb applies to network.mode web only")
		}
		if prob := h.validUploadLimit("upload_limit_mb", *mb); prob != nil {
			return agentstore.SandboxNetworkChange{}, a, prob
		}
		a.OwnEgress.UploadLimitMB = *mb
	}
	change := agentstore.SandboxNetworkChange{UploadLimitMB: uploadLimitInForce(a.NetworkPolicy, a.OwnEgress)}
	switch {
	case body.Credentials != nil && hasTypedCredential(sb.Credentials, *body.Credentials):
		// The sealed blob carries a session's typed credentials beside its
		// brokered ones; a replacement would drop them (ADR-20261124075005
		// amendment 27 §2).
		return change, a, api.ErrValidation("this session's typed credentials are set when it is created; " +
			"a network update cannot change its credentials")
	case body.Credentials != nil && hasRegistryCredential(sb.Credentials):
		// A replacement would drop the registry logins from the sealed blob
		// and change the CA under a running Docker Engine, while the
		// guest's Docker config keeps the old placeholder
		// (ADR-20261207161113 §12).
		return change, a, api.ErrValidation("this session's registry credentials are set when it is created; " +
			"a network update cannot change its credentials")
	case body.Credentials != nil && len(*body.Credentials) > 0:
		caller := credentialCaller{By: sessionCreator(r, acct), Groups: h.groupCredentialAccess(r)}
		if prob := h.credentials(ctx, acct, *body.Credentials, caller, &a); prob != nil {
			return change, a, prob
		}
		change.ReplaceCredentials = true
		change.CredentialsSealed, change.CredentialsSet, change.Credentials = a.CredentialsSealed, a.CredentialsSet, a.Credentials
	case body.Credentials != nil:
		change.ReplaceCredentials = true
	case body.Network != nil && len(sb.Credentials) > 0:
		// Kept credentials keep their hosts on a new allow list, and kept
		// forwards need their service allowed as at create. Host rules open
		// nothing, so a new list that leaves their host out closes it.
		var hosts, forwards []string
		for _, c := range sb.Credentials {
			if c.Use == api.SandboxCredentialUseRules {
				continue
			}
			hosts = append(hosts, c.Hosts...)
			if c.Use == api.SandboxCredentialUseForward {
				forwards = append(forwards, c.URL)
			}
		}
		if prob := h.forwardsAllowed(ctx, acct, forwards, &a); prob != nil {
			return change, a, prob
		}
		slices.Sort(hosts)
		if prob := h.credentialHostsAllowed(ctx, acct, slices.Compact(hosts), false, &a); prob != nil {
			return change, a, prob
		}
	}
	// A session on a named policy keeps its own rules apart, so it is known
	// which rules came from a credential.
	if body.Network == nil && body.Credentials != nil && a.NetworkPolicy == nil {
		if prob := staleCredentialHostRules(sb.EgressAllow, sb.Credentials, change.Credentials); prob != nil {
			return change, a, prob
		}
	}
	change.EgressAllow, change.EgressDeny = a.EgressAllow, a.EgressDeny
	change.EgressReportAllow, change.EgressReportDeny = a.EgressReportAllow, a.EgressReportDeny
	change.NetworkPolicy, change.OwnEgress = a.NetworkPolicy, a.OwnEgress
	return change, a, nil
}

// keepPolicy computes a session's rules from its named policy again for a
// change that gives no rules. Without keepCreds, a change of the credentials,
// the hosts of the old ones are left out.
func (h *Handler) keepPolicy(ctx context.Context, acct state.Account, sb agentstore.Sandbox, cur agentstore.SandboxNetworkState,
	keepCreds bool, a *agentstore.SandboxAdmission) *api.Problem {
	p, prob := h.namedPolicy(ctx, acct, sb.NetworkPolicy, sb.NetworkPolicy)
	if prob != nil {
		return prob
	}
	account, prob := h.egressPolicy(ctx, acct)
	if prob != nil {
		return prob
	}
	var creds []api.SandboxCredentialView
	if keepCreds {
		creds = sb.Credentials
	}
	e := effectiveEgress(account, *p, sb.OwnEgress, creds, cur.EgressProxied)
	a.NetworkPolicy, a.OwnEgress = p, sb.OwnEgress
	a.EgressAllow, a.EgressDeny, a.EgressReportAllow, a.EgressReportDeny = e.allow, e.deny, e.reportAllow, e.reportDeny
	return nil
}

// staleCredentialHostRules refuses a credentials-only change when the allow
// list holds a rule for a host of a credential being replaced that no new
// credential keeps. Such a rule was joined in for that credential, or written
// by the caller; apid cannot tell which, so it neither keeps the host open
// nor drops a rule the caller wrote: the caller says with network.allow.
// Host rules never join the list, so they neither leave a rule behind nor
// keep one.
func staleCredentialHostRules(allow []string, old, next []api.SandboxCredentialView) *api.Problem {
	if len(allow) == 0 || len(old) == 0 {
		return nil
	}
	kept := map[string]bool{}
	for _, c := range next {
		if c.Use == api.SandboxCredentialUseRules {
			continue
		}
		for _, h := range c.Hosts {
			kept[api.SandboxCredentialHostRule(h)] = true
		}
	}
	for _, c := range old {
		if c.Use == api.SandboxCredentialUseRules {
			continue
		}
		for _, h := range c.Hosts {
			rule := api.SandboxCredentialHostRule(h)
			if !kept[rule] && slices.Contains(allow, rule) {
				return api.ErrValidation(fmt.Sprintf("the session's allow list holds %q, a host of a credential being replaced; "+
					"give network.allow with the credentials to say whether the session keeps reaching it", rule))
			}
		}
	}
	return nil
}

// awaitNetwork waits for the session's VM to run revision rev, or answers
// that it applies at the next start (ADR-20261210094342 §2).
func (h *Handler) awaitNetwork(ctx context.Context, store NetworkUpdateStore, accountID, id string, rev int64, st string) (string, *api.Problem) {
	if st == agentstore.SandboxQueued || st == agentstore.SandboxPaused {
		return api.SandboxNetworkAppliedNextStart, nil
	}
	deadline := time.NewTimer(time.Duration(api.SandboxNetworkUpdateWaitSec) * time.Second)
	defer deadline.Stop()
	tick := time.NewTicker(networkUpdatePoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return "", api.ErrCapacity("the request ended before the session applied its network change")
		case <-deadline.C:
			return "", api.NewProblem(http.StatusGatewayTimeout, api.CodeSandboxNetworkUpdatePending, "Network change pending",
				"the change is recorded but the session has not applied it yet; it applies shortly, or the session closes")
		case <-tick.C:
		}
		cur, err := store.SandboxNetworkState(ctx, accountID, id)
		if err != nil {
			continue
		}
		switch {
		case cur.AppliedRevision >= rev:
			return api.SandboxNetworkAppliedLive, nil
		case cur.State == agentstore.SandboxPaused:
			return api.SandboxNetworkAppliedNextStart, nil
		case networkEnded(cur.State):
			return "", api.NewProblem(http.StatusConflict, api.CodeConflict, "Session ended",
				"the session ended before it applied the network change; see its outcome")
		}
	}
}

// auditNetwork records a change: rule counts and, per credential, its
// variable, hosts, use and where a forward sends requests, never a value.
func (h *Handler) auditNetwork(ctx context.Context, sb agentstore.Sandbox, rev int64, c agentstore.SandboxNetworkChange, by string) {
	if h.Audit == nil {
		return
	}
	fields := map[string]any{"sandbox_id": sb.ID, "revision": rev, "allow": len(c.EgressAllow), "deny": len(c.EgressDeny),
		"report_allow": len(c.EgressReportAllow), "report_deny": len(c.EgressReportDeny),
		"credentials_replaced": c.ReplaceCredentials, "upload_limit_mb": c.UploadLimitMB, "by": by}
	if c.NetworkPolicy != nil {
		fields["network_policy"], fields["network_policy_revision"] = c.NetworkPolicy.Name, c.NetworkPolicy.Revision
	}
	if c.ReplaceCredentials {
		creds := make([]map[string]any, 0, len(c.Credentials))
		for _, v := range c.Credentials {
			c := map[string]any{"env": v.Env, "hosts": v.Hosts, "source": v.Source, "allow_rules": len(v.Allow)}
			for k, s := range map[string]string{"use": v.Use, "forward_url": v.URL, "integration": v.Integration} {
				if s != "" {
					c[k] = s
				}
			}
			creds = append(creds, c)
		}
		fields["credentials"] = creds
	}
	h.Audit(ctx, "sandbox.network.updated", sb.AccountID, fields)
}
