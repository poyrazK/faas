package sandboxes

// Sandbox previews on a customer's own domain (ADR-20261225220552): an
// account registers a domain, publishes three DNS records, and every session's
// ports also answer at https://<port>-<sandbox id>.<domain>. apid checks the
// records, on request and in RunPreviewDomainChecks; edgednsd then orders the
// domain's wildcard certificate.

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/domaindns"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const (
	previewDomainVerifiedEvery = 24 * time.Hour
	previewDomainPendingEvery  = 5 * time.Minute
	previewDomainPendingFor    = 7 * 24 * time.Hour
	previewDomainLapseAfter    = 7 * 24 * time.Hour
	previewDomainTick          = time.Minute
	previewDomainBatch         = 50
	previewDomainCheckTimeout  = 15 * time.Second
	// previewDomainProbeLabel is a name only the customer's wildcard record
	// answers.
	previewDomainProbeLabel = "gregale-preview-check"
)

// PreviewDomainStore keeps accounts' preview domains; *agentstore.Store
// implements it.
type PreviewDomainStore interface {
	CreatePreviewDomain(ctx context.Context, accountID, domain, token string, max int) (agentstore.PreviewDomain, error)
	PreviewDomains(ctx context.Context, accountID string) ([]agentstore.PreviewDomain, error)
	PreviewDomain(ctx context.Context, accountID, domain string) (agentstore.PreviewDomain, error)
	PreviewDomainsDue(ctx context.Context, now time.Time, verifiedEvery, pendingEvery, pendingFor time.Duration, max int) ([]agentstore.PreviewDomain, error)
	RecordPreviewDomainCheck(ctx context.Context, id string, c agentstore.PreviewDomainCheck, lapseBefore time.Time) error
	DeletePreviewDomain(ctx context.Context, accountID, domain string) error
}

// PreviewDomainDNS reads the records a preview domain needs. A name without
// the record is an empty answer or a not-found *net.DNSError.
type PreviewDomainDNS interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
	LookupCNAME(ctx context.Context, name string) (string, error)
	LookupHost(ctx context.Context, name string) ([]string, error)
}

// PreviewDomainOptions wire preview domains; the zero value keeps them off.
type PreviewDomainOptions struct {
	// On is FAAS_SANDBOX_PREVIEW_DOMAINS: it admits new domains, once every
	// gateway routes them and edgednsd orders their certificates.
	On bool
	// Target is the host the customer's wildcard record points at.
	Target string
	// ChallengeZone holds one name per domain that the customer delegates
	// _acme-challenge to; edgednsd writes the challenges there.
	ChallengeZone string
	// Owned lists the deployment's own domains, which nobody registers.
	Owned func() []string
	// DNS is the system's resolvers unless set.
	DNS PreviewDomainDNS
}

type systemDNS struct{ net.Resolver }

func (*systemDNS) LookupCNAME(ctx context.Context, name string) (string, error) {
	return domaindns.LookupCNAME(ctx, name)
}

func (o PreviewDomainOptions) dns() PreviewDomainDNS {
	if o.DNS != nil {
		return o.DNS
	}
	return &systemDNS{}
}

func (h *Handler) previewDomainStore(w http.ResponseWriter) (PreviewDomainStore, bool) {
	if !h.previewsConfigured(w) {
		return nil, false
	}
	store, ok := h.Store.(PreviewDomainStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("sandbox preview domains are unavailable on this control-plane host"))
	}
	return store, ok
}

// CreatePreviewDomain handles POST /v1/sandbox-preview-domains.
func (h *Handler) CreatePreviewDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.previewDomainStore(w)
	if !ok {
		return
	}
	var body api.CreateSandboxPreviewDomainRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	domain, prob := h.newPreviewDomain(acct, body.Domain)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	token := make([]byte, 16)
	_, _ = rand.Read(token) // crypto/rand.Read never fails
	d, err := store.CreatePreviewDomain(r.Context(), acct.ID, domain, hex.EncodeToString(token), api.SandboxPreviewDomainsMax[acct.Plan.PlanIndex()])
	if err != nil {
		api.WriteProblem(w, h.previewDomainProblem(acct, "sandbox.preview_domain.create", domain, err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.preview_domain.created", acct.ID, map[string]any{"domain": domain})
	}
	httpkit.WriteJSON(w, http.StatusCreated, h.previewDomainView(d))
}

// newPreviewDomain checks a domain an account wants to register.
func (h *Handler) newPreviewDomain(acct state.Account, raw string) (string, *api.Problem) {
	if !h.PreviewDomains.On || h.PreviewDomains.Target == "" || h.PreviewDomains.ChallengeZone == "" {
		return "", api.ErrSandboxUnsupported("domain", "sandbox previews on your own domain are not on for this control plane yet")
	}
	if api.SandboxPreviewDomainsMax[acct.Plan.PlanIndex()] == 0 {
		return "", api.ErrAgentLimit(acct.Plan, "SandboxPreviewDomainsMax", 0, 1)
	}
	domain, err := api.NormalizeSandboxPreviewDomain(raw)
	if err != nil || domain == "" {
		return "", api.ErrValidation("domain must be a DNS name you own, such as preview.example.com, without a wildcard")
	}
	if err := state.ValidateCustomDomainName(domain); err != nil {
		return "", api.ErrValidation("domain: " + err.Error())
	}
	owned := []string{h.PreviewDomain, h.PreviewDomains.ChallengeZone}
	if h.PreviewDomains.Owned != nil {
		owned = append(owned, h.PreviewDomains.Owned()...)
	}
	if slices.ContainsFunc(owned, func(o string) bool {
		return o != "" && (domain == o || strings.HasSuffix(domain, "."+o) || strings.HasSuffix(o, "."+domain))
	}) {
		return "", api.ErrValidation("domain must be one you own, not a platform domain")
	}
	if _, err := publicsuffix.EffectiveTLDPlusOne(domain); err != nil {
		return "", api.ErrValidation("domain must be one you own, not a public suffix such as co.uk")
	}
	return domain, nil
}

// ListPreviewDomains handles GET /v1/sandbox-preview-domains.
func (h *Handler) ListPreviewDomains(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.previewDomainStore(w)
	if !ok {
		return
	}
	list, err := store.PreviewDomains(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.preview_domain.list", err))
		return
	}
	out := api.SandboxPreviewDomainList{Items: make([]api.SandboxPreviewDomain, 0, len(list))}
	for _, d := range list {
		out.Items = append(out.Items, h.previewDomainView(d))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// GetPreviewDomain handles GET /v1/sandbox-preview-domains/{domain}.
func (h *Handler) GetPreviewDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.previewDomainStore(w)
	if !ok {
		return
	}
	h.writePreviewDomain(w, r, acct, store)
}

func (h *Handler) writePreviewDomain(w http.ResponseWriter, r *http.Request, acct state.Account, store PreviewDomainStore) {
	domain := pathPreviewDomain(r)
	d, err := store.PreviewDomain(r.Context(), acct.ID, domain)
	if err != nil {
		api.WriteProblem(w, h.previewDomainProblem(acct, "sandbox.preview_domain.get", domain, err))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, h.previewDomainView(d))
}

// VerifyPreviewDomain handles POST /v1/sandbox-preview-domains/{domain}/verify:
// it checks the records now and answers with what it found.
func (h *Handler) VerifyPreviewDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.previewDomainStore(w)
	if !ok {
		return
	}
	domain := pathPreviewDomain(r)
	d, err := store.PreviewDomain(r.Context(), acct.ID, domain)
	if err == nil {
		err = h.checkPreviewDomain(r.Context(), store, d)
	}
	if err != nil {
		api.WriteProblem(w, h.previewDomainProblem(acct, "sandbox.preview_domain.verify", domain, err))
		return
	}
	h.writePreviewDomain(w, r, acct, store)
}

// DeletePreviewDomain handles DELETE /v1/sandbox-preview-domains/{domain}.
func (h *Handler) DeletePreviewDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.previewDomainStore(w)
	if !ok {
		return
	}
	domain := pathPreviewDomain(r)
	if err := store.DeletePreviewDomain(r.Context(), acct.ID, domain); err != nil {
		api.WriteProblem(w, h.previewDomainProblem(acct, "sandbox.preview_domain.delete", domain, err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.preview_domain.deleted", acct.ID, map[string]any{"domain": domain})
	}
	w.WriteHeader(http.StatusNoContent)
}

func pathPreviewDomain(r *http.Request) string {
	return strings.ToLower(strings.TrimSuffix(r.PathValue("domain"), "."))
}

func (h *Handler) previewDomainProblem(acct state.Account, operation, domain string, err error) *api.Problem {
	switch {
	case errors.Is(err, agentstore.ErrNotFound):
		return api.NewProblem(http.StatusNotFound, api.CodeSandboxPreviewDomainNotFound, "Preview domain not found",
			"the account has not registered this preview domain")
	case errors.Is(err, agentstore.ErrPreviewDomainExists):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxPreviewDomainConflict, "Preview domain exists",
			"the account already registered "+domain)
	case errors.Is(err, agentstore.ErrPreviewDomainHeld):
		return api.NewProblem(http.StatusConflict, api.CodeSandboxPreviewDomainConflict, "Preview domain in use",
			"another account holds "+domain+"; delete the domain there, or remove that account's TXT record and try again after 7 days")
	case errors.Is(err, errPreviewDomainLookup):
		return api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity, "DNS did not answer",
			"the domain's DNS records could not be read; retry")
	}
	return h.problem(acct, operation, err)
}

var errPreviewDomainLookup = errors.New("sandboxes: read the preview domain's DNS records")

// checkPreviewDomain reads a domain's records and stores what it found. A
// resolver failure on the TXT record says nothing about who owns the domain,
// so it is stored as unknown and returned.
func (h *Handler) checkPreviewDomain(ctx context.Context, store PreviewDomainStore, d agentstore.PreviewDomain) error {
	ctx, cancel := context.WithTimeout(ctx, previewDomainCheckTimeout)
	defer cancel()
	dns := h.PreviewDomains.dns()
	txt, err := dns.LookupTXT(ctx, state.CustomDomainChallengeName(d.Domain))
	failed := err != nil && !notFoundDNS(err)
	found := agentstore.PreviewDomainCheck{TXTUnknown: failed, TXT: slices.ContainsFunc(txt, func(v string) bool {
		return strings.TrimSpace(v) == d.ChallengeToken
	})}
	if alias, err := dns.LookupCNAME(ctx, "_acme-challenge."+d.Domain); err == nil {
		found.Delegation = strings.EqualFold(strings.TrimSuffix(alias, "."), h.challengeName(d))
	}
	found.Routing = pointsAt(ctx, dns, previewDomainProbeLabel+"."+d.Domain, h.PreviewDomains.Target)
	if rerr := store.RecordPreviewDomainCheck(ctx, d.ID, found, h.now().Add(-previewDomainLapseAfter)); rerr != nil {
		return rerr
	}
	if failed {
		return errors.Join(errPreviewDomainLookup, err)
	}
	return nil
}

// pointsAt reports whether every address of host is one of target's, so a
// CNAME, a chain of them and address records all pass.
func pointsAt(ctx context.Context, dns PreviewDomainDNS, host, target string) bool {
	got, err := dns.LookupHost(ctx, host)
	if err != nil || len(got) == 0 {
		return false
	}
	want, err := dns.LookupHost(ctx, target)
	if err != nil {
		return false
	}
	return !slices.ContainsFunc(got, func(a string) bool { return !slices.Contains(want, a) })
}

func notFoundDNS(err error) bool {
	var dnsErr *net.DNSError
	return errors.As(err, &dnsErr) && dnsErr.IsNotFound
}

// challengeName is where edgednsd writes the domain's ACME challenges.
func (h *Handler) challengeName(d agentstore.PreviewDomain) string {
	return api.SandboxPreviewChallengeName(d.ID, h.PreviewDomains.ChallengeZone)
}

func (h *Handler) previewDomainView(d agentstore.PreviewDomain) api.SandboxPreviewDomain {
	now := h.now()
	out := api.SandboxPreviewDomain{Domain: d.Domain, State: api.SandboxPreviewDomainIssuing, Verified: d.VerifiedAt != nil,
		CertificateExpiresAt: d.CertNotAfter, CertificateError: d.CertError, NextAttemptAt: d.CertNextAttemptAt,
		CheckedAt: d.CheckedAt, CreatedAt: d.CreatedAt,
		Records: []api.SandboxPreviewDNSRecord{
			{Type: "TXT", Name: state.CustomDomainChallengeName(d.Domain), Value: d.ChallengeToken,
				Purpose: "proves you own the domain", OK: d.VerifiedAt != nil && d.MissingSince == nil},
			{Type: "CNAME", Name: "*." + d.Domain, Value: h.PreviewDomains.Target,
				Purpose: "sends previews to Gregale", OK: d.RoutingOK},
			{Type: "CNAME", Name: "_acme-challenge." + d.Domain, Value: h.challengeName(d),
				Purpose: "lets Gregale renew the certificate; keep it", OK: d.DelegationOK},
		}}
	switch {
	case d.Serves(now) && d.RoutingOK:
		out.State = api.SandboxPreviewDomainActive
	case d.VerifiedAt == nil || !d.RoutingOK || !d.DelegationOK:
		out.State = api.SandboxPreviewDomainPending
	case d.CertError != "":
		out.State = api.SandboxPreviewDomainFailed
	}
	if site, err := publicsuffix.EffectiveTLDPlusOne(d.Domain); err == nil && site != d.Domain {
		out.Warning = "code in a sandbox receives the cookies set for ." + site + " and can set cookies there; use a separate domain unless you trust what your sandboxes run"
	}
	return out
}

// previewURLs returns a port's addresses on the account's active preview
// domains. A failed read leaves them out: the port answers without them.
func (h *Handler) previewURLs(ctx context.Context, acct state.Account, sandboxID string) func(p agentstore.SandboxPort) []string {
	none := func(agentstore.SandboxPort) []string { return nil }
	store, ok := h.Store.(PreviewDomainStore)
	if !ok || !h.PreviewDomains.On || api.SandboxPreviewDomainsMax[acct.Plan.PlanIndex()] == 0 {
		return none
	}
	list, err := store.PreviewDomains(ctx, acct.ID)
	if err != nil {
		if h.Log != nil {
			h.Log.WarnContext(ctx, "list sandbox preview domains", "err", err)
		}
		return none
	}
	now := h.now()
	return func(p agentstore.SandboxPort) []string {
		var out []string
		for _, d := range list {
			if !d.Serves(now) {
				continue
			}
			if _, parent, _ := strings.Cut(p.Hostname, "."); parent == d.Domain {
				out = slices.Insert(out, 0, "https://"+p.Hostname)
			}
			out = append(out, "https://"+api.SandboxPreviewHost(p.Port, sandboxID, d.Domain))
		}
		return out
	}
}

// portHostname checks a chosen name for a port (ADR-20261225220552 §6). nil
// keeps the port's name and "" releases it, always admitted.
func (h *Handler) portHostname(acct state.Account, host *string) (*string, *api.Problem) {
	if host == nil || *host == "" {
		return host, nil
	}
	if !h.PreviewDomains.On {
		return nil, api.ErrSandboxUnsupported("hostname", "sandbox previews on your own domain are not on for this control plane yet")
	}
	if api.SandboxPreviewDomainsMax[acct.Plan.PlanIndex()] == 0 {
		return nil, api.ErrAgentLimit(acct.Plan, "SandboxPreviewDomainsMax", 0, 1)
	}
	name, err := api.ParseSandboxPreviewHostname(*host)
	if err != nil {
		return nil, api.ErrValidation("hostname " + err.Error())
	}
	return &name, nil
}

// RunPreviewDomainChecks reads due domains' records again until ctx ends.
func (h *Handler) RunPreviewDomainChecks(ctx context.Context) {
	store, ok := h.Store.(PreviewDomainStore)
	if !ok || !h.PreviewDomains.On || h.PreviewDomains.Target == "" || h.PreviewDomains.ChallengeZone == "" {
		return
	}
	ticker := time.NewTicker(previewDomainTick)
	defer ticker.Stop()
	for {
		h.checkDuePreviewDomains(ctx, store)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (h *Handler) checkDuePreviewDomains(ctx context.Context, store PreviewDomainStore) {
	due, err := store.PreviewDomainsDue(ctx, h.now(), previewDomainVerifiedEvery, previewDomainPendingEvery, previewDomainPendingFor, previewDomainBatch)
	if err != nil {
		if h.Log != nil && ctx.Err() == nil {
			h.Log.WarnContext(ctx, "list sandbox preview domains due a check", "err", err)
		}
		return
	}
	for _, d := range due {
		err := h.checkPreviewDomain(ctx, store, d)
		if err != nil && h.Log != nil && ctx.Err() == nil && !errors.Is(err, agentstore.ErrPreviewDomainHeld) && !errors.Is(err, agentstore.ErrNotFound) {
			h.Log.WarnContext(ctx, "check sandbox preview domain", "domain", d.Domain, "err", err)
		}
	}
}
