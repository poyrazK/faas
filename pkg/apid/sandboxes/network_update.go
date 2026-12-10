package sandboxes

// Live network updates (ADR-20261210094342): PATCH /v1/sandboxes/{id}/network
// replaces a session's domain policy, within the account's, and its brokered
// credentials whole, then waits for the session's VM to run the change.

import (
	"context"
	"errors"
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

func networkLiveState(state string) bool {
	return state == agentstore.SandboxReady || state == agentstore.SandboxFrozen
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
	if body.Network == nil && body.Credentials == nil {
		api.WriteProblem(w, api.ErrValidation("give network, credentials or both"))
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
	change, a, prob := h.networkChange(r, acct, sb, body)
	if prob != nil {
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
		Network: api.SandboxNetwork{Mode: sb.NetworkMode, Allow: a.EgressAllow, Deny: a.EgressDeny}, Credentials: sb.Credentials}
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

// networkChange builds the session's new policy as create would: the
// account's policy merged in, credentials checked and sealed, and their
// hosts joined to the allow list.
func (h *Handler) networkChange(r *http.Request, acct state.Account, sb agentstore.Sandbox, body api.UpdateSandboxNetworkRequest) (
	agentstore.SandboxNetworkChange, agentstore.SandboxAdmission, *api.Problem) {
	ctx := r.Context()
	a := agentstore.SandboxAdmission{AccountID: acct.ID, NetworkMode: sb.NetworkMode, EgressAllow: slices.Clone(sb.EgressAllow),
		EgressDeny: slices.Clone(sb.EgressDeny)}
	if n := body.Network; n != nil {
		if n.Mode != "" && n.Mode != sb.NetworkMode {
			return agentstore.SandboxNetworkChange{}, a, api.ErrValidation("network.mode cannot change on a running session; start a new one")
		}
		if n.EgressProxy != "" {
			return agentstore.SandboxNetworkChange{}, a, api.ErrValidation("network.egress_proxy cannot change on a running session; start a new one")
		}
		a.EgressAllow, a.EgressDeny = nil, nil
		if prob := h.applyEgress(ctx, acct, &a, n); prob != nil {
			return agentstore.SandboxNetworkChange{}, a, prob
		}
	}
	if body.Network == nil && body.Credentials != nil {
		// The old credentials' hosts joined the allow list only for them.
		if prob := dropCredentialHostRules(&a, sb.Credentials); prob != nil {
			return agentstore.SandboxNetworkChange{}, a, prob
		}
	}
	change := agentstore.SandboxNetworkChange{}
	switch {
	case body.Credentials != nil && len(*body.Credentials) > 0:
		caller := credentialCaller{By: sessionCreator(r, acct), Groups: groupCredentialAccess(r)}
		if prob := h.credentials(ctx, acct, *body.Credentials, caller, &a); prob != nil {
			return change, a, prob
		}
		change.ReplaceCredentials = true
		change.CredentialsSealed, change.CredentialsSet, change.Credentials = a.CredentialsSealed, a.CredentialsSet, a.Credentials
	case body.Credentials != nil:
		change.ReplaceCredentials = true
	case body.Network != nil && len(sb.Credentials) > 0:
		// Kept credentials keep their hosts on a new allow list.
		var hosts []string
		for _, c := range sb.Credentials {
			hosts = append(hosts, c.Hosts...)
		}
		slices.Sort(hosts)
		if prob := h.credentialHostsAllowed(ctx, acct, slices.Compact(hosts), false, &a); prob != nil {
			return change, a, prob
		}
	}
	change.EgressAllow, change.EgressDeny = a.EgressAllow, a.EgressDeny
	return change, a, nil
}

// dropCredentialHostRules removes from a's allow list the rules joined in for
// creds' hosts, when credentials are replaced and the rules are not: a host
// the session reached only through a removed credential is reachable no
// more. An allow list that would end up empty is refused, since an empty
// list allows every domain the account does.
func dropCredentialHostRules(a *agentstore.SandboxAdmission, creds []api.SandboxCredentialView) *api.Problem {
	if len(a.EgressAllow) == 0 || len(creds) == 0 {
		return nil
	}
	drop := map[string]bool{}
	for _, c := range creds {
		for _, h := range c.Hosts {
			drop[api.SandboxCredentialHostRule(h)] = true
		}
	}
	kept := a.EgressAllow[:0:0]
	for _, rule := range a.EgressAllow {
		if !drop[rule] {
			kept = append(kept, rule)
		}
	}
	if len(kept) == 0 {
		return api.ErrValidation("the session's allow list holds only its credentials' hosts; give network.allow with the new " +
			"credentials so the session is not left allowing every domain")
	}
	a.EgressAllow = kept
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

// auditNetwork records a change: rule counts and credential variables and
// hosts, never a value.
func (h *Handler) auditNetwork(ctx context.Context, sb agentstore.Sandbox, rev int64, c agentstore.SandboxNetworkChange, by string) {
	if h.Audit == nil {
		return
	}
	fields := map[string]any{"sandbox_id": sb.ID, "revision": rev, "allow": len(c.EgressAllow), "deny": len(c.EgressDeny),
		"credentials_replaced": c.ReplaceCredentials, "by": by}
	if c.ReplaceCredentials {
		creds := make([]map[string]any, 0, len(c.Credentials))
		for _, v := range c.Credentials {
			creds = append(creds, map[string]any{"env": v.Env, "hosts": v.Hosts, "source": v.Source})
		}
		fields["credentials"] = creds
	}
	h.Audit(ctx, "sandbox.network.updated", sb.AccountID, fields)
}
