// pkg/gateway/ondemand_tls_ask.go — the permission check behind ADR-520's
// self-hosted custom-domain TLS.
//
// The public edge (Caddy) terminates TLS. For any hostname without a
// statically configured site it uses on-demand TLS: before it loads a
// certificate from storage, obtains a new one, or renews one, it calls
//
//	GET <ask URL>?domain=<hostname>
//
// and proceeds only on 200. gatewayd-public serves that URL on its loopback
// control listener. The answer must match what gatewayd-internal routes:
// a verified exact custom domain, or a host below a verified wildcard custom
// domain with no exact row of its own. Platform hostnames are never issued
// on demand; the edge carries static certificates for them.
//
// Every newly admitted exact or wildcard hostname draws on durable budgets
// per registered domain, per owner and across the fleet (state.CustomDomainTLSHostStore, ADR-520
// amendment 1). The budgets are durable because the edge asks again on every
// reload and renewal: an in-memory limit would refuse legitimate
// certificates after each gatewayd-public restart. Permission checks cannot
// distinguish issuance failures from successful stored-certificate loads, so
// their frequency must never trigger a retry backoff.
// A wildcard's owner can also list the names below it that may hold
// certificates (ADR-520 amendment 2); then no other name reaches the budgets.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"golang.org/x/sync/singleflight"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/state"
)

// OnDemandTLSAskPath is the control-listener path the edge's on-demand TLS
// "ask" URL points at.
const OnDemandTLSAskPath = "/v1/internal/tls/ask"

// The rolling windows of the new-host budgets: per registered domain and
// per owner (api.OnDemandTLSRegisteredDomainNewHostsPerWeek,
// api.OnDemandTLSOwnerNewHostsPerWeek), and fleet-wide
// (api.OnDemandTLSFleetNewHostsPer3h).
const (
	onDemandTLSHostWindow  = 7 * 24 * time.Hour
	onDemandTLSFleetWindow = 3 * time.Hour
)

// onDemandTLSLookupTimeout bounds each store call. The edge holds the
// client's TLS handshake while it waits for the answer.
const onDemandTLSLookupTimeout = 2 * time.Second

// On-demand TLS decisions. Closed set: they are the `decision` label of
// gateway_tls_on_demand_ask_total.
const (
	OnDemandTLSAllowExact     = "allow_exact"
	OnDemandTLSAllowWildcard  = "allow_wildcard"
	OnDemandTLSDenyUnverified = "deny_unverified"
	// OnDemandTLSDenyBudget is the per-registered-domain budget; the label
	// predates sibling wildcards sharing it.
	OnDemandTLSDenyBudget      = "deny_wildcard_budget"
	OnDemandTLSDenyOwnerBudget = "deny_owner_budget"
	OnDemandTLSDenyFleetBudget = "deny_fleet_budget"
	OnDemandTLSDenyBackoff     = "deny_backoff"
	OnDemandTLSDenyPlan        = "deny_wildcard_plan"
	OnDemandTLSDenyUnknown     = "deny_unknown"
	OnDemandTLSDenyPlatform    = "deny_platform"
	OnDemandTLSDenyInvalid     = "deny_invalid"
	OnDemandTLSDenyOverload    = "deny_overload"
	OnDemandTLSDenyError       = "deny_error"
	// OnDemandTLSDenyNotAllowlisted: the wildcard has a host allowlist
	// that does not name the host.
	OnDemandTLSDenyNotAllowlisted = "deny_not_allowlisted"
	// OnDemandTLSDenySandboxPreview: the host is a sandbox's on a preview
	// domain, which one wildcard certificate covers (ADR-20261225220552 §5).
	OnDemandTLSDenySandboxPreview = "deny_sandbox_preview"
)

// OnDemandTLSStore is the state the policy reads, plus the wildcard
// admission ledger it writes.
type OnDemandTLSStore interface {
	DomainByName(ctx context.Context, domain string) (state.CustomDomain, error)
	state.CustomDomainWildcardStore
	state.CustomDomainTLSHostStore
	// The wildcard's owner and plan. Required: an optional seam let the
	// production EdgeStore, which lacked these, skip the plan check silently
	// (bug hunt 32 M1).
	AppByID(ctx context.Context, id string) (state.App, error)
	state.AppOwnerReader
	state.CustomDomainTLSAllowedHostReader
}

// OnDemandTLSPolicy decides whether the edge may hold a certificate for a
// hostname.
type OnDemandTLSPolicy struct {
	store OnDemandTLSStore
	// owned are the deployment's own domains: none of them, and no name
	// below them, is a customer's domain.
	owned []string
	// previewDomain, when set, reports a host below a sandbox preview domain.
	previewDomain func(host string) bool
	now           func() time.Time
	log           *slog.Logger
	decisions     *prometheus.CounterVec

	mu              sync.Mutex
	tokens          float64
	refilled        time.Time
	unknown         map[string]time.Time // host → negative-cache expiry
	known           map[string]time.Time // recently allowed host → bucket-bypass expiry
	hints           *tlsKnownHostHints
	hintsScan       *tlsKnownHostScan
	hintsNextLoad   time.Time
	hintsErr        error
	hintsLoad       singleflight.Group
	hintsRefreshing bool
	recentHosts     []string
	recentWildcards map[string]struct{}
	recentNext      time.Time
	recentLoading   *recentTLSHostLoad
	recentWaiters   int
}

// NewOnDemandTLSPolicy builds the policy. appsDomain is the platform zone
// (FAAS_APPS_DOMAIN); it and every name below it are refused, as are the
// domains passed to RefuseOwned. reg may be nil.
func NewOnDemandTLSPolicy(store OnDemandTLSStore, appsDomain string, reg prometheus.Registerer, log *slog.Logger) *OnDemandTLSPolicy {
	if log == nil {
		log = slog.Default()
	}
	p := &OnDemandTLSPolicy{
		store: store,
		now:   time.Now,
		log:   log,
		decisions: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "gateway_tls_on_demand_ask_total",
			Help: "On-demand TLS permission checks from the public edge, by decision (ADR-520).",
		}, []string{"decision"}),
	}
	if reg != nil {
		reg.MustRegister(p.decisions)
	}
	return p.RefuseOwned([]string{appsDomain})
}

// RefuseOwned adds domains the deployment owns (ADR-20261026100000: the
// platform domain, the apps domain and its aliases, the deployment-preview
// domain). A certificate is never issued for them or a name below them.
func (p *OnDemandTLSPolicy) RefuseOwned(domains []string) *OnDemandTLSPolicy {
	for _, d := range domains {
		if d = normalizeTLSHost(d); d != "" && !slices.Contains(p.owned, d) {
			p.owned = append(p.owned, d)
		}
	}
	return p
}

// RefuseSandboxPreviews never issues for a sandbox's host on a preview domain
// covers reports: every sandbox is a new name, and one each would use up the
// registered domain's weekly budget. Other names below the domain are decided
// as ever.
func (p *OnDemandTLSPolicy) RefuseSandboxPreviews(covers func(host string) bool) *OnDemandTLSPolicy {
	p.previewDomain = covers
	return p
}

func (p *OnDemandTLSPolicy) sandboxPreview(host string) bool {
	if p.previewDomain == nil {
		return false
	}
	_, _, _, ok := api.SplitSandboxPreviewHost(host)
	return ok && p.previewDomain(host)
}

func (p *OnDemandTLSPolicy) ownsHost(host string) bool {
	for _, d := range p.owned {
		if host == d || strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

// SetNow overrides the clock for tests.
func (p *OnDemandTLSPolicy) SetNow(now func() time.Time) { p.now = now }

// Decide returns whether a certificate is allowed for host and the decision
// label explaining why.
func (p *OnDemandTLSPolicy) Decide(ctx context.Context, rawHost string) (bool, string) {
	host := normalizeTLSHost(rawHost)
	if host == "" || strings.Contains(host, "*") || state.ValidateCustomDomainName(host) != nil {
		return false, OnDemandTLSDenyInvalid
	}
	if p.ownsHost(host) {
		return false, OnDemandTLSDenyPlatform
	}
	if p.sandboxPreview(host) {
		return false, OnDemandTLSDenySandboxPreview
	}
	if p.store == nil {
		return false, OnDemandTLSDenyError
	}
	if err := p.refreshKnownHostHints(ctx); err != nil {
		return false, OnDemandTLSDenyError
	}
	if decision, ok := p.admitLookup(host); !ok {
		if (decision != OnDemandTLSDenyOverload && decision != OnDemandTLSDenyUnknown) || !p.catchUpRecentTLSHosts(ctx, host) {
			return false, decision
		}
		if decision, ok = p.admitLookup(host); !ok {
			return false, decision
		}
	}
	// A live exact row wins over any wildcard, verified or not: an unverified
	// exact reservation shadows the broader wildcard in routing too. An
	// expired claim reserves nothing and falls through, as it does in routing.
	lookupCtx, cancel := context.WithTimeout(ctx, onDemandTLSLookupTimeout)
	exact, err := p.store.DomainByName(lookupCtx, host)
	cancel()
	if err == nil && !exact.ClaimLive(p.now()) {
		err = state.ErrNotFound
	}
	switch {
	case err == nil && exact.Verified():
		return p.admitHost(ctx, exact, host, OnDemandTLSAllowExact)
	case err == nil:
		return false, OnDemandTLSDenyUnverified
	case !errors.Is(err, state.ErrNotFound):
		// codeql[go/log-injection] false-positive: host passed state.ValidateCustomDomainName (letters, digits, hyphens, dots only) before any lookup, and CodeQL does not recognise logsanitize.Field as a sanitizer.
		p.log.Warn("gateway: on-demand tls exact lookup failed; denying", "host", logsanitize.Field(host), "err", err)
		return false, OnDemandTLSDenyError
	}
	return p.decideWildcard(ctx, host)
}

// decideWildcard admits a host with no exact row when a verified wildcard
// covers it and the wildcard's durable issuance budget allows it.
func (p *OnDemandTLSPolicy) decideWildcard(ctx context.Context, host string) (bool, string) {
	lookupCtx, cancel := context.WithTimeout(ctx, onDemandTLSLookupTimeout)
	defer cancel()
	wildcard, err := p.store.WildcardDomainForHost(lookupCtx, host)
	switch {
	case errors.Is(err, state.ErrNotFound):
		p.rememberUnknown(host)
		return false, OnDemandTLSDenyUnknown
	case err != nil:
		// codeql[go/log-injection] false-positive: host passed state.ValidateCustomDomainName (letters, digits, hyphens, dots only) before any lookup, and CodeQL does not recognise logsanitize.Field as a sanitizer.
		p.log.Warn("gateway: on-demand tls wildcard lookup failed; denying", "host", logsanitize.Field(host), "err", err)
		return false, OnDemandTLSDenyError
	case !wildcard.Verified():
		return false, OnDemandTLSDenyUnverified
	}
	if allowed, err := p.wildcardPlanAllows(lookupCtx, wildcard); err != nil {
		// codeql[go/log-injection] false-positive: host passed state.ValidateCustomDomainName (letters, digits, hyphens, dots only) before any lookup, and CodeQL does not recognise logsanitize.Field as a sanitizer.
		p.log.Warn("gateway: on-demand tls wildcard plan lookup failed; denying", "host", logsanitize.Field(host), "err", err)
		return false, OnDemandTLSDenyError
	} else if !allowed {
		return false, OnDemandTLSDenyPlan
	}
	// The allowlist applies to known hosts too, so removing a name stops
	// its next reload and renewal.
	if listed, err := p.store.CustomDomainTLSHostAllowed(lookupCtx, wildcard.Domain, host); err != nil {
		// codeql[go/log-injection] false-positive: host passed state.ValidateCustomDomainName (letters, digits, hyphens, dots only) before any lookup, and CodeQL does not recognise logsanitize.Field as a sanitizer.
		p.log.Warn("gateway: on-demand tls wildcard allowlist lookup failed; denying", "host", logsanitize.Field(host), "err", err)
		return false, OnDemandTLSDenyError
	} else if !listed {
		return false, OnDemandTLSDenyNotAllowlisted
	}
	return p.admitHost(ctx, wildcard, host, OnDemandTLSAllowWildcard)
}

// admitHost shares durable new-host budgets between exact and wildcard claims.
func (p *OnDemandTLSPolicy) admitHost(ctx context.Context, claim state.CustomDomain, host, allowDecision string) (bool, string) {
	lookupCtx, cancel := context.WithTimeout(ctx, onDemandTLSLookupTimeout)
	defer cancel()
	verdict, err := p.store.AdmitCustomDomainTLSHost(lookupCtx, state.CustomDomainTLSAdmission{
		Wildcard:            claim.Domain,
		ExpectedAppID:       claim.AppID,
		ExpectedToken:       claim.ChallengeToken,
		Host:                host,
		Now:                 p.now(),
		Window:              onDemandTLSHostWindow,
		PerRegisteredDomain: api.OnDemandTLSRegisteredDomainNewHostsPerWeek,
		PerOwner:            api.OnDemandTLSOwnerNewHostsPerWeek,
		FleetWindow:         onDemandTLSFleetWindow,
		FleetLimit:          api.OnDemandTLSFleetNewHostsPer3h,
	})
	switch {
	case errors.Is(err, state.ErrNotFound):
		return false, OnDemandTLSDenyUnknown
	case err != nil:
		// codeql[go/log-injection] false-positive: host passed state.ValidateCustomDomainName (letters, digits, hyphens, dots only) before any lookup, and CodeQL does not recognise logsanitize.Field as a sanitizer.
		p.log.Warn("gateway: on-demand tls admission failed; denying", "host", logsanitize.Field(host), "err", err)
		return false, OnDemandTLSDenyError
	case verdict != state.TLSHostAdmitted:
		decision := onDemandTLSVerdictDecision(verdict)
		// codeql[go/log-injection] false-positive: host passed state.ValidateCustomDomainName (letters, digits, hyphens, dots only) before any lookup, and CodeQL does not recognise logsanitize.Field as a sanitizer.
		p.log.Debug("gateway: on-demand tls host refused", "host", logsanitize.Field(host),
			"domain", claim.Domain, "decision", decision)
		return false, decision
	}
	p.rememberKnown(host)
	return true, allowDecision
}

func onDemandTLSVerdictDecision(v state.CustomDomainTLSVerdict) string {
	switch v {
	case state.TLSHostWildcardUnverified, state.TLSHostClaimChanged:
		return OnDemandTLSDenyUnverified
	case state.TLSHostNotAllowlisted:
		return OnDemandTLSDenyNotAllowlisted
	case state.TLSHostRegisteredDomainFull:
		return OnDemandTLSDenyBudget
	case state.TLSHostOwnerFull:
		return OnDemandTLSDenyOwnerBudget
	case state.TLSHostFleetFull:
		return OnDemandTLSDenyFleetBudget
	}
	return OnDemandTLSDenyError
}

// wildcardPlanAllows reports whether the wildcard's owner is still on a plan
// with wildcard domains. The plan is checked only when the domain is
// created, so after a downgrade a wildcard kept drawing new certificates.
// The owner is the app's billing subject: a company wildcard stopped getting
// certificates when its creator's personal plan had no wildcards, and for
// good once the creator's account was erased (bug hunt 2026-10-28 B37).
func (p *OnDemandTLSPolicy) wildcardPlanAllows(ctx context.Context, wildcard state.CustomDomain) (bool, error) {
	if wildcard.AppID == "" {
		return true, nil
	}
	app, err := p.store.AppByID(ctx, wildcard.AppID)
	if err != nil {
		return false, fmt.Errorf("wildcard app: %w", err)
	}
	acct, err := state.AppResourceAccount(ctx, p.store, app)
	if err != nil {
		return false, fmt.Errorf("wildcard owner: %w", err)
	}
	return acct.Plan.WildcardDomainsAllowed(), nil
}

// Handler serves the edge's ask URL. Only loopback peers are answered: the
// edge runs on the same host, and the control listener may be bound wider
// for health probes.
func (p *OnDemandTLSPolicy) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !loopbackPeer(r.RemoteAddr) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		allowed, decision := p.Decide(r.Context(), r.URL.Query().Get("domain"))
		p.decisions.WithLabelValues(decision).Inc()
		w.Header().Set("Cache-Control", "no-store")
		if !allowed {
			http.Error(w, decision, http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
	})
}

// admitLookup decides whether host may cost store lookups: a recently
// unknown host is denied from the negative cache, a recently allowed host
// is admitted outside the bucket, and a token bucket bounds every other
// lookup per second. The bucket is shared by every server name a client can
// send, so without the known-host bypass a flood of random names denied
// real domains their renewals and post-reload certificate loads.
func (p *OnDemandTLSPolicy) admitLookup(host string) (string, bool) {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if until, ok := p.unknown[host]; ok {
		if now.Before(until) {
			return OnDemandTLSDenyUnknown, false
		}
		delete(p.unknown, host)
	}
	if until, ok := p.known[host]; ok {
		if now.Before(until) {
			return "", true
		}
		delete(p.known, host)
	}
	if p.hints.contains(host) {
		return "", true
	}
	burst := float64(api.OnDemandTLSAskLookupBurst)
	if p.refilled.IsZero() {
		p.tokens, p.refilled = burst, now
	}
	if elapsed := now.Sub(p.refilled).Seconds(); elapsed > 0 {
		p.tokens = min(burst, p.tokens+elapsed*api.OnDemandTLSAskLookupsPerSecond)
		p.refilled = now
	}
	if p.tokens < 1 {
		return OnDemandTLSDenyOverload, false
	}
	p.tokens--
	return "", true
}

// rememberUnknown negative-caches a host with no custom-domain row. The
// cache is dropped wholesale when full; it only saves lookups.
func (p *OnDemandTLSPolicy) rememberUnknown(host string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.unknown == nil || len(p.unknown) >= api.OnDemandTLSAskNegativeCacheEntries {
		p.unknown = make(map[string]time.Time)
	}
	p.unknown[host] = p.now().Add(time.Duration(api.OnDemandTLSAskNegativeCacheSeconds) * time.Second)
}

// rememberKnown records a host the policy just allowed so its next lookups
// skip the shared lookup bucket.
// Only an allow decision adds a host, so a client choosing server names
// cannot grow either set. Like the negative cache they are dropped
// wholesale when full.
func (p *OnDemandTLSPolicy) rememberKnown(host string) {
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.known == nil || len(p.known) >= api.OnDemandTLSAskKnownHostEntries {
		p.known = make(map[string]time.Time)
	}
	p.known[host] = now.Add(time.Duration(api.OnDemandTLSAskKnownHostSeconds) * time.Second)
	if p.hints != nil {
		p.hints.add(host)
	}
}

func normalizeTLSHost(host string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
}

func loopbackPeer(remoteAddr string) bool {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}
