package sandboxes

// Brokered credentials (ADR-20261208174206): apid checks a create
// request's credentials, draws a placeholder for each and a credential set
// for the session, makes the session's name-constrained broker CA, and
// seals the values and the CA key to the fleet recipient. Only vmmd opens
// them; the guest sees placeholders.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/packagefirewall"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// SandboxCredentialsPlainMax is api.SandboxCredentialsSealedPlainMaxBytes.
var SandboxCredentialsPlainMax = api.SandboxCredentialsSealedPlainMaxBytes

// GroupCredentialSealer seals one secret group value to the fleet
// recipient in credential set set's namespace, inside secretd, so apid never
// holds it (ADR-20261208174206 §4). sessionBy names who created the session,
// for secretd's record.
type GroupCredentialSealer func(ctx context.Context, acct state.Account, group, key, set, sessionBy string) ([]byte, *api.Problem)

// credentialCaller is who asks for a session's credentials.
type credentialCaller struct {
	// By is key:<id> or account:<id>, for secretd's record.
	By string
	// ModelChosen marks credentials a model asked for (gregale_sandbox):
	// each must be a secret group value, and each host must fall under an
	// explicit account allow rule, so a prompt-injected agent cannot send a
	// value to a host of its own choosing (ADR-20261208174206 §8).
	ModelChosen bool
	// Groups refuses secret group sources when the caller may not use the
	// account's groups (§4); nil allows them.
	Groups *api.Problem
	// Check validates only: a dry run makes no CA and seals nothing.
	Check bool
	// Registry is a create request's project registry credentials
	// (ADR-20261207161113 §12); RegistryKey is the caller's API key, nil
	// for a session, and RegistryAccess refuses them to a key that may not
	// read them.
	Registry       *api.SandboxRegistryCredentials
	RegistryKey    *state.APIKey
	RegistryAccess *api.Problem
}

var placeholderEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// newCredentialPlaceholder is gregale_ph_ and 32 lowercase base32
// characters: 160 random bits.
func newCredentialPlaceholder() (string, error) {
	var b [20]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return api.SandboxCredentialPlaceholderPrefix + strings.ToLower(placeholderEncoding.EncodeToString(b[:])), nil
}

// credentials fills a's brokered credentials from creds, after the network
// and its egress policy are known, and seals a's package rules with them.
// Every path that admits a session calls it, with no creds too.
func (h *Handler) credentials(ctx context.Context, acct state.Account, creds []api.SandboxCredential, caller credentialCaller,
	a *agentstore.SandboxAdmission) *api.Problem {
	modelChosen := caller.ModelChosen
	if len(creds) == 0 && caller.Registry == nil {
		if a.Packages == nil || caller.Check {
			return nil
		}
		return h.sealPackages(a)
	}
	if !api.SandboxBrokeredCredentials[acct.Plan.PlanIndex()] {
		return api.ErrAgentLimit(acct.Plan, "SandboxBrokeredCredentials", 0, 1)
	}
	if !h.Credentials || h.SealCredentials == nil {
		return api.ErrSandboxUnsupported("credentials", "brokered credentials are not on for this control plane yet")
	}
	if prob := api.ValidateSandboxCredentials(creds); prob != nil {
		return prob
	}
	reg, prob := h.registryCredentials(ctx, acct, caller.Registry, caller, a)
	if prob != nil {
		return prob
	}
	registryHosts := registryBrokeredHosts(reg)
	if reg != nil && len(creds)+len(reg.Registries) > api.SandboxCredentialsMax {
		n := len(creds) + len(reg.Registries)
		return api.ErrValidation(fmt.Sprintf("a session takes at most %d credentials, registry credentials included; this request has %d",
			api.SandboxCredentialsMax, n)).WithLimit(int64(api.SandboxCredentialsMax), int64(n)).WithDocs(api.SandboxCredentialsDocsURL)
	}
	if prob := h.typedCredentialsAllowed(creds, a); prob != nil {
		return prob
	}
	uses, prob := h.brokeredUses(ctx, acct, creds)
	if prob != nil {
		return prob
	}
	creds = make([]api.SandboxCredential, 0, len(uses))
	for _, u := range uses {
		creds = append(creds, u.SandboxCredential)
	}
	if a.NetworkMode != api.SandboxNetworkWeb && a.NetworkMode != api.SandboxNetworkRegistries {
		return api.ErrValidation("credentials need network.mode web or registries: a session without a network has nowhere to send them")
	}
	if a.NetworkMode == api.SandboxNetworkRegistries {
		// Registries mode resolves only registries and git hosts: a
		// credential for another host could never be used.
		for _, c := range creds {
			for _, h := range c.Hosts {
				if !api.SandboxRegistryHost(strings.TrimPrefix(h, "*.")) {
					return api.ErrValidation(fmt.Sprintf("credential host %q is not a registry or git host, which is all network.mode "+
						"registries reaches; use network.mode web", h))
				}
			}
		}
		for _, h := range registryHosts {
			if !api.SandboxRegistryHost(h) {
				return api.ErrValidation(fmt.Sprintf("registry %q is not one network.mode registries reaches; use network.mode web", h))
			}
		}
	}
	// Rules send nothing to their hosts, so an agent may set them for any
	// host the session may reach.
	hosts, ruleHosts := slices.Clone(registryHosts), []string{}
	for _, c := range creds {
		if c.HasNoValue() {
			ruleHosts = append(ruleHosts, c.Hosts...)
			continue
		}
		hosts = append(hosts, c.Hosts...)
	}
	slices.Sort(hosts)
	hosts = slices.Compact(hosts)
	slices.Sort(ruleHosts)
	for _, c := range creds {
		if modelChosen && c.Secret == nil && !c.HasNoValue() {
			return api.ErrValidation("an agent's credentials name a secret group value; values are never given in a tool call")
		}
		if c.Secret != nil && caller.Groups != nil {
			return caller.Groups
		}
	}
	if prob := h.credentialHostsAllowed(ctx, acct, hosts, modelChosen, a); prob != nil {
		return prob
	}
	if prob := ruleHostsReachable(slices.Compact(ruleHosts), a); prob != nil {
		return prob
	}
	var forwards []string
	for _, c := range uses {
		if c.Use == api.SandboxCredentialUseForward {
			forwards = append(forwards, c.URL)
		}
	}
	if prob := h.forwardsAllowed(ctx, acct, forwards, a); prob != nil {
		return prob
	}
	if caller.Check {
		return nil
	}
	set := uuid.NewString()
	sealed := api.SandboxCredentialsSealed{}
	if prob := sessionCA(set, brokeredHosts(creds, registryHosts), a.Packages, &sealed); prob != nil {
		return prob
	}
	views := make([]api.SandboxCredentialView, 0, len(creds))
	for i, c := range creds {
		if c.Typed() {
			tc, view, prob := h.sealTypedCredential(ctx, acct, c, set, caller.By)
			if prob != nil {
				return prob
			}
			sealed.Typed = append(sealed.Typed, tc)
			views = append(views, view)
			continue
		}
		ph, err := newCredentialPlaceholder()
		if err != nil {
			return api.ErrCapacity("could not draw a credential placeholder")
		}
		sc := api.SandboxSealedCredential{Env: c.Env, Placeholder: ph, Hosts: c.Hosts, Headers: c.Headers, Query: c.Query,
			Allow: c.Allow, URL: c.URL, Vars: uses[i].vars}
		view := api.SandboxCredentialView{Allow: c.Allow, URL: c.URL, Integration: c.Integration, Env: c.Env, Hosts: c.Hosts, Headers: c.Headers, Query: c.Query, Placeholder: ph,
			Source: api.SandboxCredentialSourceInline}
		switch c.Use {
		case api.SandboxCredentialUseNPM, api.SandboxCredentialUseForward, api.SandboxCredentialUseRules:
			// The guest gets no placeholder for these.
			sc.Use, view.Use, view.Placeholder = c.Use, c.Use, ""
		case api.SandboxCredentialUseModel:
			view.Use = c.Use
		}
		switch {
		case c.HasNoValue():
			view.Source = ""
		case c.Secret != nil:
			if h.SealGroupCredential == nil {
				return api.ErrSandboxUnsupported("credentials.secret", "secret group credentials are not on for this control plane yet; pass value")
			}
			valueSealed, prob := h.SealGroupCredential(ctx, acct, strings.TrimSpace(c.Secret.Group), strings.TrimSpace(c.Secret.Key), set, caller.By)
			if prob != nil {
				return prob
			}
			sc.ValueSealed = valueSealed
			view.Source = strings.TrimSpace(c.Secret.Group) + "/" + strings.TrimSpace(c.Secret.Key)
		default:
			sc.Value = c.Value
		}
		sealed.Credentials = append(sealed.Credentials, sc)
		views = append(views, view)
	}
	// Registry credentials last: secretd records each seal, which a
	// request refused for an inline value above should not leave behind.
	regSealed, regViews, prob := h.sealRegistryCredentials(ctx, acct, reg, set, caller.By)
	if prob != nil {
		return prob
	}
	sealed.Credentials, views = append(sealed.Credentials, regSealed...), append(views, regViews...)
	if sealedNeedRequestRules(sealed.Credentials) {
		sealed.Credentials = append([]api.SandboxSealedCredential{{Requires: api.SandboxRequestRulesFeature}}, sealed.Credentials...)
	}
	return h.sealSet(a, set, sealed, views)
}

// sessionCA gives a session's set the CA its guest will trust. It vouches
// only for the brokered hosts and, with package rules, the registries;
// without either the session needs none (ADR-20261124075005 amendment 27 §2).
func sessionCA(set string, hosts []string, packages *api.SandboxPackages, sealed *api.SandboxCredentialsSealed) *api.Problem {
	if packages != nil {
		hosts = append(slices.Clone(hosts), packagefirewall.Hosts()...)
		slices.Sort(hosts)
		hosts = slices.Compact(hosts)
	}
	if len(hosts) == 0 {
		return nil
	}
	caCert, caKey, err := agentproxy.NewSessionCA(set, hosts, time.Now(), time.Duration(api.SandboxCredentialCAValidityDays)*24*time.Hour)
	if err != nil {
		return api.ErrValidation("credentials: " + err.Error())
	}
	sealed.CACertPEM, sealed.CAKeyPEM = caCert, caKey
	return nil
}

// sealSet seals a session's set, its package rules included, and puts it
// on a.
func (h *Handler) sealSet(a *agentstore.SandboxAdmission, set string, sealed api.SandboxCredentialsSealed, views []api.SandboxCredentialView) *api.Problem {
	if a.Packages != nil {
		sealed.Packages = a.Packages
		sealed.Credentials = append([]api.SandboxSealedCredential{{Requires: api.SandboxPackageRulesFeature}}, sealed.Credentials...)
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(sealed); err != nil {
		return api.ErrCapacity("could not encode the credentials")
	}
	plain := buf.Bytes()
	if len(plain) > SandboxCredentialsPlainMax {
		return api.ErrValidation(fmt.Sprintf("the credentials and package rules take %d bytes together; a session takes at most %d", len(plain), SandboxCredentialsPlainMax)).
			WithLimit(int64(SandboxCredentialsPlainMax), int64(len(plain))).WithDocs(api.SandboxCredentialsDocsURL)
	}
	blob, err := h.SealCredentials(api.SandboxCredentialsNamespace(set), plain)
	clear(plain)
	if err != nil {
		return api.ErrSandboxUnsupported("credentials", "this control plane cannot seal credentials: "+err.Error())
	}
	a.CredentialsSealed, a.CredentialsSet, a.Credentials = blob, set, views
	return nil
}

// brokeredHosts are the hosts of creds' brokered credentials and the
// registry credentials' hosts, sorted and without repeats.
func brokeredHosts(creds []api.SandboxCredential, registryHosts []string) []string {
	hosts := slices.Clone(registryHosts)
	for _, c := range creds {
		if !c.Typed() {
			hosts = append(hosts, c.Hosts...)
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

// typedCredentialsAllowed refuses typed credentials (ADR-20261124075005
// amendment 27 §2, ADR-20261202083459 amendment 2) while the session's
// kind has type_secret switched off, and on a session that is neither a
// desktop nor a browser: only those type them.
func (h *Handler) typedCredentialsAllowed(creds []api.SandboxCredential, a *agentstore.SandboxAdmission) *api.Problem {
	for _, c := range creds {
		if !c.Typed() {
			continue
		}
		if a.DesktopResolution == "" && !a.Browser {
			return api.ErrValidation("a typed credential (use type) goes with a browser session (browser: true) or a desktop session " +
				"(preset desktop), which types it")
		}
		if on := h.TypeSecrets && a.DesktopResolution != "" || h.BrowserTypeSecret && a.Browser; !on {
			return api.ErrSandboxUnsupported("credentials.use", "typed credentials are not on for this control plane yet")
		}
	}
	return nil
}

// sealTypedCredential is a typed credential's sealed form and view: an
// inline value as given, a secret group value sealed by secretd.
func (h *Handler) sealTypedCredential(ctx context.Context, acct state.Account, c api.SandboxCredential, set, by string) (
	api.SandboxTypedCredential, api.SandboxCredentialView, *api.Problem) {
	tc := api.SandboxTypedCredential{Name: c.Name, Hosts: c.Hosts, TOTP: c.TOTP}
	view := api.SandboxCredentialView{Use: api.SandboxCredentialUseType, Name: c.Name, TOTP: c.TOTP, Hosts: c.Hosts,
		Source: api.SandboxCredentialSourceInline}
	if c.Secret == nil {
		tc.Value = c.Value
		return tc, view, nil
	}
	if h.SealGroupCredential == nil {
		return tc, view, api.ErrSandboxUnsupported("credentials.secret", "secret group credentials are not on for this control plane yet; pass value")
	}
	group, key := strings.TrimSpace(c.Secret.Group), strings.TrimSpace(c.Secret.Key)
	valueSealed, prob := h.SealGroupCredential(ctx, acct, group, key, set, by)
	if prob != nil {
		return tc, view, prob
	}
	tc.ValueSealed, view.Source = valueSealed, group+"/"+key
	return tc, view, nil
}

// ruleHostsReachable refuses host rules for a host the session's egress
// policy, credential hosts included, does not open. The host never joins the
// allow list as a credential's does: an allow rule opens every name below
// it too, which the host's rules do not guard, so rules would widen the
// session (ADR-20261224200000 amendment 1).
func ruleHostsReachable(hosts []string, a *agentstore.SandboxAdmission) *api.Problem {
	for _, host := range hosts {
		rule := api.SandboxCredentialHostRule(host)
		if api.SandboxEgressRuleCovered(rule, a.EgressDeny) {
			return api.ErrValidation(fmt.Sprintf("the session's egress policy denies %q, so its request rules could never apply", host))
		}
		if !api.SandboxCredentialHostReachable(host, a.EgressAllow) {
			return api.ErrValidation(fmt.Sprintf("the session's allow list does not open %q, so its request rules could never apply; "+
				"request rules open no host: add it to network.allow, or leave the rules out", host))
		}
	}
	return nil
}

// credentialHostsAllowed keeps credentials inside the session's egress
// policy (ADR-20261208174206 §7): with an allow list, each host joins it
// and must fall under the account's allow rules when the account has any;
// a deny rule that covers a host refuses the session.
func (h *Handler) credentialHostsAllowed(ctx context.Context, acct state.Account, hosts []string, modelChosen bool,
	a *agentstore.SandboxAdmission) *api.Problem {
	for _, host := range hosts {
		rule := api.SandboxCredentialHostRule(host)
		if api.SandboxEgressRuleCovered(rule, a.EgressDeny) {
			return api.ErrValidation(fmt.Sprintf("credential host %q is denied by the session's egress policy, so the credential could never be used", host))
		}
	}
	if len(a.EgressAllow) == 0 && !modelChosen {
		return nil
	}
	account, prob := h.egressPolicy(ctx, acct)
	if prob != nil {
		return prob
	}
	if modelChosen {
		for _, host := range hosts {
			if len(account.Allow) == 0 || !api.SandboxCredentialHostAllowed(host, account.Allow) {
				return api.ErrValidation(fmt.Sprintf("credential host %q needs an allow rule in the account's egress policy "+
					"before an agent can send a credential there", host))
			}
		}
		if len(a.EgressAllow) == 0 {
			return nil
		}
	}
	allow := slices.Clone(a.EgressAllow)
	named := policyCeiling(account, a.NetworkPolicy).Allow
	for _, host := range hosts {
		rule := api.SandboxCredentialHostRule(host)
		if len(account.Allow) > 0 && !api.SandboxCredentialHostAllowed(host, account.Allow) {
			return api.ErrValidation(fmt.Sprintf("credential host %q is outside the account's egress policy, which a session "+
				"can narrow but not widen", host))
		}
		if len(named) > 0 && !api.SandboxCredentialHostAllowed(host, named) {
			return api.ErrValidation(fmt.Sprintf("credential host %q is outside the session's network policy %q, which a session "+
				"can narrow but not widen", host, a.NetworkPolicy.Name))
		}
		if !api.SandboxEgressRuleCovered(rule, allow) {
			allow = append(allow, rule)
		}
	}
	if len(allow) > api.SandboxEgressRulesMax {
		return api.ErrValidation(fmt.Sprintf("the session's allow list and its credential hosts take at most %d rules", api.SandboxEgressRulesMax))
	}
	slices.Sort(allow)
	a.EgressAllow = allow
	return nil
}
