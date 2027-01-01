package sandboxes

// Package rules (ADR-20270101150000): which npm and PyPI packages a
// session's VM may install. An account keeps rules for all its sessions, a
// session can make them stricter, and the result travels in the session's
// sealed credential set, which the agent egress gateway's proxy enforces.

import (
	"context"
	"fmt"
	"net/http"
	"slices"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/packagefirewall"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// PackagePolicyStore keeps accounts' package rules; *agentstore.Store
// implements it.
type PackagePolicyStore interface {
	SandboxPackagePolicy(ctx context.Context, accountID string) (api.SandboxPackages, error)
	PutSandboxPackagePolicy(ctx context.Context, accountID string, p api.SandboxPackages) error
}

func errPackageRulesOff() *api.Problem {
	return api.ErrSandboxUnsupported("packages", "package rules are not on for this control plane yet")
}

// validPackages checks p and returns it in canonical form: package names as
// their registry spells them, lists sorted and without repeats.
func validPackages(field string, p api.SandboxPackages) (api.SandboxPackages, *api.Problem) {
	mode := p.Malware
	if mode == "" {
		mode = api.SandboxPackageMalwareOff
	}
	if err := packagePolicy(p, mode).Validate(); err != nil {
		return p, api.ErrValidation(field + err.Error())
	}
	var err error
	if p.AgeExempt, err = canonicalRefs(p.AgeExempt); err == nil {
		p.Deny, err = canonicalRefs(p.Deny)
	}
	if err != nil {
		return p, api.ErrValidation(field + err.Error())
	}
	return p, nil
}

func packagePolicy(p api.SandboxPackages, mode string) packagefirewall.Policy {
	return packagefirewall.Policy{Malware: packagefirewall.Mode(mode), MinAgeDays: p.MinAgeDays, AgeExempt: p.AgeExempt, Deny: p.Deny}
}

func canonicalRefs(refs []string) ([]string, error) {
	out := make([]string, 0, len(refs))
	for _, ref := range refs {
		eco, name, version, err := packagefirewall.ParseRef(ref)
		if err != nil {
			return nil, err
		}
		ref = string(eco) + ":" + name
		if version != "" {
			ref += "@" + version
		}
		out = append(out, ref)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// malwareRank orders the malware modes from weakest to strictest.
var malwareRank = map[string]int{api.SandboxPackageMalwareOff: 0, api.SandboxPackageMalwareReport: 1, api.SandboxPackageMalwareBlock: 2}

// effectivePackages is the account's rules with a session's own on top,
// which make them stricter and never weaker. fallback is the malware mode
// when neither names one; a session may choose below it, since the account
// did not choose it. Both are canonical.
func effectivePackages(account, own api.SandboxPackages, fallback string) (api.SandboxPackages, *api.Problem) {
	out := account
	switch {
	case own.Malware == "":
	case malwareRank[own.Malware] < malwareRank[account.Malware]:
		return out, api.ErrValidation(fmt.Sprintf("packages.malware %q is weaker than the account's package policy (%s), which a session "+
			"can only make stricter", own.Malware, account.Malware))
	default:
		out.Malware = own.Malware
	}
	if out.Malware == "" {
		out.Malware = fallback
	}
	if own.MinAgeDays > 0 {
		if own.MinAgeDays < account.MinAgeDays {
			return out, api.ErrValidation(fmt.Sprintf("packages.min_age_days %d is below the account's package policy (%d), which a session "+
				"can only make stricter", own.MinAgeDays, account.MinAgeDays))
		}
		out.MinAgeDays = own.MinAgeDays
	}
	if len(own.AgeExempt) > 0 {
		if out.MinAgeDays == 0 {
			return out, api.ErrValidation("packages.age_exempt needs min_age_days: no age rule is on")
		}
		for _, ref := range own.AgeExempt {
			if account.MinAgeDays > 0 && !slices.Contains(account.AgeExempt, ref) {
				return out, api.ErrValidation(fmt.Sprintf("packages.age_exempt %q is not exempt in the account's package policy, which a session "+
					"can only make stricter; add it there", ref))
			}
		}
		out.AgeExempt = own.AgeExempt
	}
	out.Deny = unionRules(account.Deny, own.Deny)
	if n := len(out.Deny); n > api.SandboxPackageRefsMax {
		return out, api.ErrValidation(fmt.Sprintf("the account's and the session's denied packages are at most %d together; got %d",
			api.SandboxPackageRefsMax, n)).WithLimit(int64(api.SandboxPackageRefsMax), int64(n))
	}
	return out, nil
}

// noPackageRules reports whether p refuses and reports nothing.
func noPackageRules(p api.SandboxPackages) bool {
	return p.Malware == api.SandboxPackageMalwareOff && p.MinAgeDays == 0 && len(p.Deny) == 0
}

// packageDefault is the malware mode of a session whose account chose none.
// A session with a Docker Engine gets none: its containers do not trust the
// session's CA, so their installs would fail for a rule nobody asked for.
func (h *Handler) packageDefault(docker bool) string {
	if h.PackageMalwareDefault == "" || docker {
		return api.SandboxPackageMalwareOff
	}
	return h.PackageMalwareDefault
}

// applyPackages sets the package rules of a session a caller creates or
// updates, once its network is known. own is what the request asks for.
func (h *Handler) applyPackages(ctx context.Context, acct state.Account, a *agentstore.SandboxAdmission, own *api.SandboxPackages) *api.Problem {
	a.Packages = nil
	if !h.PackageRules {
		if own != nil {
			return errPackageRulesOff()
		}
		return nil
	}
	if a.NetworkMode != api.SandboxNetworkWeb && a.NetworkMode != api.SandboxNetworkRegistries {
		if own != nil {
			return api.ErrValidation("packages need network.mode web or registries: a session without a network installs nothing")
		}
		return nil
	}
	var mine api.SandboxPackages
	if own != nil {
		var prob *api.Problem
		if mine, prob = validPackages("packages.", *own); prob != nil {
			return prob
		}
	}
	account, prob := h.packagePolicy(ctx, acct)
	if prob != nil {
		return prob
	}
	p, prob := effectivePackages(account, mine, h.packageDefault(a.Docker))
	if prob != nil {
		return prob
	}
	if !noPackageRules(p) {
		a.Packages = &p
	}
	return nil
}

func (h *Handler) packagePolicy(ctx context.Context, acct state.Account) (api.SandboxPackages, *api.Problem) {
	store, ok := h.Store.(PackagePolicyStore)
	if !ok {
		return api.SandboxPackages{}, nil
	}
	p, err := store.SandboxPackagePolicy(ctx, acct.ID)
	if err != nil {
		return p, h.problem(acct, "sandbox.package_policy.get", err)
	}
	return p, nil
}

// sealPackages seals the set of a session with package rules and no
// credential.
func (h *Handler) sealPackages(a *agentstore.SandboxAdmission) *api.Problem {
	if h.SealCredentials == nil {
		return errPackageRulesOff()
	}
	set := uuid.NewString()
	sealed := api.SandboxCredentialsSealed{}
	if prob := sessionCA(set, nil, a.Packages, &sealed); prob != nil {
		return prob
	}
	return h.sealSet(a, set, sealed, []api.SandboxCredentialView{})
}

// GetPackagePolicy handles GET /v1/sandbox-package-policy.
func (h *Handler) GetPackagePolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	p, prob := h.packagePolicy(r.Context(), acct)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, h.packagePolicyView(p))
}

// PutPackagePolicy handles PUT /v1/sandbox-package-policy. It applies to
// sessions admitted afterwards; live ones keep the rules they started with.
func (h *Handler) PutPackagePolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !h.configured(w) {
		return
	}
	store, ok := h.Store.(PackagePolicyStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("package policies are unavailable on this control-plane host"))
		return
	}
	if !h.PackageRules {
		api.WriteProblem(w, errPackageRulesOff())
		return
	}
	var body api.SandboxPackages
	if !httpkit.DecodeJSONLimit(w, r, &body, int64(api.SandboxPackagePolicyRequestMaxBytes)) {
		return
	}
	p, prob := validPackages("", body)
	if prob == nil && len(p.AgeExempt) > 0 && p.MinAgeDays == 0 {
		prob = api.ErrValidation("age_exempt needs min_age_days: no age rule is on")
	}
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if err := store.PutSandboxPackagePolicy(r.Context(), acct.ID, p); err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.package_policy.put", err))
		return
	}
	if h.Audit != nil {
		fields := packageAudit(&p)
		fields["by"] = sessionCreator(r, acct)
		h.Audit(r.Context(), "sandbox.package_policy.updated", acct.ID, fields)
	}
	httpkit.WriteJSON(w, http.StatusOK, h.packagePolicyView(p))
}

func (h *Handler) packagePolicyView(p api.SandboxPackages) api.SandboxPackagePolicy {
	out := api.SandboxPackagePolicy{SandboxPackages: p, Effective: p}
	if !h.PackageRules {
		out.Effective = api.SandboxPackages{Malware: api.SandboxPackageMalwareOff}
	} else if p.Malware == "" {
		out.Effective.Malware = h.packageDefault(false)
	}
	return out
}

func packageAudit(p *api.SandboxPackages) map[string]any {
	if p == nil {
		return map[string]any{"malware": api.SandboxPackageMalwareOff}
	}
	return map[string]any{"malware": p.Malware, "min_age_days": p.MinAgeDays, "age_exempt": len(p.AgeExempt), "deny": len(p.Deny)}
}
