package fcvm

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"github.com/onebox-faas/faas/pkg/api"
)

// ErrResolvedEgressNoInstance is returned when the captured owner no longer
// holds the resolver query's source address. ResolvedEgressRefusal names the
// check that refused it.
var ErrResolvedEgressNoInstance = errors.New("fcvm: no live instance for the resolver source address")

// resolvedEgressRefused is ErrResolvedEgressNoInstance with the refusing check.
type resolvedEgressRefused struct{ reason string }

func (e resolvedEgressRefused) Error() string {
	return ErrResolvedEgressNoInstance.Error() + ": " + e.reason
}

func (e resolvedEgressRefused) Unwrap() error { return ErrResolvedEgressNoInstance }

// ResolvedEgressRefusal returns the check that refused a DNS grant, or "".
func ResolvedEgressRefusal(err error) string {
	var refused resolvedEgressRefused
	if errors.As(err, &refused) {
		return refused.reason
	}
	return ""
}

// resolvedEgressRefusalLocked names the check that refuses owner's grant for
// source, or returns "" when owner still holds it. Teardown that is only
// waiting for the guest to exit (a builder finishing its build) has not
// started: the guest keeps its grants until it exits. Caller holds m.mu.
func (m *Manager) resolvedEgressRefusalLocked(inst *Instance, source netip.Addr, owner ServiceCallerIdentity) string {
	switch {
	case owner.InstanceID == "" || owner.NetworkGeneration == "":
		return "owner not captured"
	case inst == nil || m.resolvedEgressOwnerLocked(owner.InstanceID) != inst:
		return "instance is not live"
	case m.pendingCleanup[owner.InstanceID] != nil && !inst.awaitingExit:
		return "teardown started"
	case inst.Net.HostIP != source:
		return "source address changed"
	case inst.resolvedEgressGeneration != owner.NetworkGeneration:
		return "network generation changed"
	}
	return ""
}

// admitSandboxWebDomain records name's registrable domain against a web-mode
// session's SandboxWebDistinctDomains budget (ADR-20261112121456 §4), or
// names why it is refused. A domain once granted stays granted. web says the
// policy opens name on the web ports; ports are the ports its domain rules
// with a port open (ADR-20261211105334 §3). Caller holds m.mu.
func admitSandboxWebDomain(inst *Instance, name string) (web bool, ports []uint16, refused string) {
	// The session's domain policy comes first, so a refused name never
	// counts against the budget (ADR-20261117091026 §3).
	web, ports = api.SandboxEgressNamePorts(inst.webAllow, inst.webDeny, name)
	if !web && len(ports) == 0 {
		logSandboxWebRefusal(inst, sandboxWebName(name), SandboxWebRefusedPolicy)
		inst.traffic.refuse(sandboxWebName(name), SandboxWebRefusedPolicy, time.Now())
		return false, nil, "sandbox egress policy refuses " + sandboxWebDomain(name)
	}
	domain := sandboxWebDomain(name)
	if _, ok := inst.webDomains[domain]; ok {
		return web, ports, ""
	}
	limit := 0
	if inst.Lease.Plan.Valid() {
		limit = api.SandboxWebDistinctDomains[inst.Lease.Plan.PlanIndex()]
	}
	if len(inst.webDomains) >= limit {
		logSandboxWebRefusal(inst, domain, SandboxWebRefusedBudget)
		inst.traffic.refuse(sandboxWebName(name), SandboxWebRefusedBudget, time.Now())
		return false, nil, fmt.Sprintf("sandbox web distinct domain limit %d reached", limit)
	}
	if inst.webDomains == nil {
		inst.webDomains = make(map[string]struct{})
	}
	inst.webDomains[domain] = struct{}{}
	inst.webLog = append(inst.webLog, SandboxWebDomain{Domain: domain, At: time.Now()})
	return web, ports, ""
}

// Why a web-mode session was refused a domain (ADR-20261117091026 §4).
const (
	SandboxWebRefusedPolicy   = "policy"
	SandboxWebRefusedBudget   = "budget"
	SandboxWebRefusedPlatform = "platform"
)

// loggableSandboxWebName reports whether a name the platform refused is
// plain enough to keep in a session's log: a guest's resolver can ask for
// anything.
func loggableSandboxWebName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' && r != '.' && r != ':' {
			return false
		}
	}
	return true
}

// sandboxWebName is name as a session's log keeps it.
func sandboxWebName(name string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
}

// SandboxWebDomain is a domain a web-mode session was granted, or refused
// (Refused names why), first at At. A grant or a budget refusal names the
// registrable domain; a policy or platform refusal names the name asked
// for, since those rules match names.
type SandboxWebDomain struct {
	Domain  string
	Refused string
	At      time.Time
}

// logSandboxWebRefusal records a refused domain once per reason, at most
// SandboxEgressRefusedLogMax per session. Caller holds m.mu.
func logSandboxWebRefusal(inst *Instance, domain, reason string) {
	key := reason + " " + domain
	if inst.webRefusedLogged[key] || len(inst.webRefusedLogged) >= api.SandboxEgressRefusedLogMax {
		return
	}
	if inst.webRefusedLogged == nil {
		inst.webRefusedLogged = make(map[string]bool)
	}
	inst.webRefusedLogged[key] = true
	inst.webLog = append(inst.webLog, SandboxWebDomain{Domain: domain, Refused: reason, At: time.Now()})
}

// DrainSandboxWebDomains returns the domains a web-mode session's VM was
// granted or refused since the last drain (ADR-20261117091026 §4). An
// instance that is not live has none.
func (m *Manager) DrainSandboxWebDomains(instance string) []SandboxWebDomain {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.live[instance]
	if inst == nil || len(inst.webLog) == 0 {
		return nil
	}
	out := inst.webLog
	inst.webLog = nil
	return out
}

// sandboxWebDomain is the registrable domain of a name a web-mode session
// resolved: its public suffix and one more label. A name with no known
// suffix counts as its own domain.
func sandboxWebDomain(name string) string {
	name = sandboxWebName(name)
	if d, err := publicsuffix.EffectiveTLDPlusOne(name); err == nil {
		return d
	}
	return name
}

// databaseEgressKey is one address . port pair of a bound managed database
// (ADR 20261026150000).
type databaseEgressKey struct {
	addr netip.Addr
	port uint16
}

// clampResolvedTTL bounds a DNS answer's TTL for DNS-gated egress (ADR-373).
func clampResolvedTTL(ttl time.Duration) time.Duration {
	lo := time.Duration(api.DNSGatedEgressMinTTLSeconds) * time.Second
	hi := time.Duration(api.DNSGatedEgressMaxTTLSeconds) * time.Second
	return min(max(ttl, lo), hi)
}

// AllowResolvedEgress lets the captured owner of source open TCP to addrs for
// the answer's ttl, clamped (ADR-373). Its network generation must still own
// that source when the grant arrives. The bridge
// resolver calls it before returning an answer, so the guest never sees an
// address it cannot reach yet. Addresses already allowed for more than half
// the TTL are skipped, so repeated lookups of a name cost no nft call.
//
// A non-zero databasePort means the name is one of the app's bound managed
// databases (ADR 20261026150000): the addresses are also allowed on that
// port, outside the plan's egress ports, in the same nft transaction.
func (m *Manager) AllowResolvedEgress(ctx context.Context, source netip.Addr, owner ServiceCallerIdentity, addrs []netip.Addr, ttl time.Duration, databasePort uint16) error {
	return m.AllowResolvedEgressNamed(ctx, source, owner, "", addrs, ttl, databasePort)
}

// AllowResolvedEgressNamed is AllowResolvedEgress for an answer to name. A
// contained environment branch instance (ADR-20261031193635) reaches a
// database only when name is one of its branch's own databases on
// databasePort: those pairs also enter its branch_db set. A
// registries-mode sandbox session's VM admits addresses only for a name
// api.SandboxRegistryHost allows (ADR-20261027090013 §6), so a resolver bug
// cannot open another destination to it; an empty name admits none.
func (m *Manager) AllowResolvedEgressNamed(ctx context.Context, source netip.Addr, owner ServiceCallerIdentity, name string, addrs []netip.Addr, ttl time.Duration, databasePort uint16) error {
	// Cleanup records its intent before joining this lock in circuit unregister.
	// Finish an admitted grant before namespace teardown can recycle its name.
	m.egressCircuitMu.Lock()
	defer m.egressCircuitMu.Unlock()
	ttl = clampResolvedTTL(ttl)
	source = source.Unmap()
	m.mu.Lock()
	id := owner.InstanceID
	inst := m.resolvedEgressOwnerLocked(id)
	if reason := m.resolvedEgressRefusalLocked(inst, source, owner); reason != "" {
		m.mu.Unlock()
		return resolvedEgressRefused{reason}
	}
	m.mu.Unlock()
	unlock := m.lockInstanceNetworkPolicy(inst)
	defer unlock()
	m.mu.Lock()
	if reason := m.resolvedEgressRefusalLocked(inst, source, owner); reason != "" {
		m.mu.Unlock()
		return resolvedEgressRefused{reason}
	}
	gated := inst.Net.DNSGated && inst.Net.Netns != ""
	if inst.Net.SandboxRegistries && !api.SandboxRegistryHost(name) {
		gated = false
	}
	var rulePorts []uint16
	if inst.Net.SandboxWeb {
		if !api.SandboxWebHost(name) {
			gated = false
			if d := sandboxWebName(name); loggableSandboxWebName(d) {
				logSandboxWebRefusal(inst, d, SandboxWebRefusedPlatform)
				inst.traffic.refuse(d, SandboxWebRefusedPlatform, time.Now())
			}
		} else {
			web, ports, reason := admitSandboxWebDomain(inst, name)
			if reason != "" {
				m.mu.Unlock()
				return resolvedEgressRefused{reason}
			}
			// A name only domain rules with a port open is not on the web
			// ports (ADR-20261211105334 §3).
			if gated {
				rulePorts = ports
			}
			gated = gated && web
			if len(rulePorts) > 0 {
				recordSandboxGrantNames(inst, name, addrs)
			}
		}
	}
	database := databasePort != 0 && inst.Net.DatabaseEgress && inst.Net.Netns != ""
	branch := database && inst.Net.EnvironmentBranchContained && inst.environmentBranch.allows(name, databasePort)
	if !gated && !database && len(rulePorts) == 0 {
		m.mu.Unlock()
		return nil
	}
	now := time.Now()
	pruneTimedGrants(inst.resolvedEgress, now)
	pruneTimedGrants(inst.databaseEgress, now)
	if gated && (inst.Net.SandboxWeb || inst.Net.SandboxRegistries) {
		recordSandboxGrantNames(inst, name, addrs)
	}
	var add []netip.Addr
	var addDatabase, addBranch []netip.Addr
	seen := make(map[netip.Addr]bool, len(addrs))
	for _, a := range addrs {
		a = a.Unmap()
		if !a.IsValid() || seen[a] {
			continue
		}
		seen[a] = true
		if until, ok := inst.resolvedEgress[a]; gated && (!ok || until.Sub(now) <= ttl/2) {
			add = append(add, a)
		}
		if until, ok := inst.databaseEgress[databaseEgressKey{a, databasePort}]; database && (!ok || until.Sub(now) <= ttl/2) {
			addDatabase = append(addDatabase, a)
		}
		if until, ok := inst.branchDatabaseEgress[databaseEgressKey{a, databasePort}]; branch && a.Is4() && (!ok || until.Sub(now) <= ttl/2) {
			addBranch = append(addBranch, a)
		}
	}
	until := now.Add(ttl)
	resolved := make(map[netip.Addr]time.Time, len(add))
	pairs := make(map[databaseEgressKey]time.Time, len(addDatabase))
	for _, a := range add {
		resolved[a] = until
	}
	for _, a := range addDatabase {
		pairs[databaseEgressKey{a, databasePort}] = until
	}
	if err := timedGrantCapacity(inst.resolvedEgress, resolved, api.DNSGatedEgressInstanceFamilyMax, func(a netip.Addr) bool { return a.Is4() }); err != nil {
		m.mu.Unlock()
		return err
	}
	if err := timedGrantCapacity(inst.databaseEgress, pairs, api.DatabaseEgressInstanceFamilyMax, func(k databaseEgressKey) bool { return k.addr.Is4() }); err != nil {
		m.mu.Unlock()
		return err
	}
	nc, appID, generation, booting := inst.Net, inst.AppID, inst.nativeGeneration, inst.booting
	m.mu.Unlock()
	if len(add) == 0 && len(addDatabase) == 0 && len(addBranch) == 0 && len(rulePorts) == 0 {
		return nil
	}
	if booting && generation == "" {
		// The VM's native owner is journalled once bringUp starts it; a
		// lookup before that has nothing to grant on yet. The policy lock
		// serializes this stamp with other grants to the same owner.
		if err := m.stampNativeInstanceGeneration(inst); err != nil {
			return resolvedEgressRefused{"booting VM has no native owner yet"}
		}
		generation = inst.nativeGeneration
	}
	ctx, err := m.nativeInstanceNetworkContext(ctx, id, generation)
	if err != nil {
		return err
	}
	if err := m.refreshTimedEgress(ctx, id, nc, resolved, pairs); err != nil {
		return fmt.Errorf("fcvm: allow resolved egress for %s: %w", id, err)
	}
	if err := m.grantSandboxRulePairs(ctx, inst, addrs, rulePorts, ttl); err != nil {
		return fmt.Errorf("fcvm: allow resolved egress for %s: %w", id, err)
	}
	// A contained branch instance is never adopted, so its branch_db pairs
	// need no rebuild path; a failed write leaves the database unreachable.
	if len(addBranch) > 0 {
		if err := m.runAtomicNetworkPolicy(ctx, nc.Netns, nc.EnvironmentBranchDatabaseAddCommands(addBranch, databasePort, ttl)); err != nil {
			return fmt.Errorf("fcvm: allow branch database egress for %s: %w", id, err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur := m.resolvedEgressOwnerLocked(id); cur == inst {
		if inst.resolvedEgress == nil {
			inst.resolvedEgress = make(map[netip.Addr]time.Time, len(add))
		}
		for _, a := range add {
			inst.resolvedEgress[a] = until
		}
		if inst.databaseEgress == nil && len(addDatabase) > 0 {
			inst.databaseEgress = make(map[databaseEgressKey]time.Time, len(addDatabase))
		}
		for _, a := range addDatabase {
			inst.databaseEgress[databaseEgressKey{a, databasePort}] = until
		}
		if inst.branchDatabaseEgress == nil && len(addBranch) > 0 {
			inst.branchDatabaseEgress = make(map[databaseEgressKey]time.Time, len(addBranch))
		}
		for _, a := range addBranch {
			inst.branchDatabaseEgress[databaseEgressKey{a, databasePort}] = until
		}
	}
	m.rememberAppResolvedLocked(appID, add, until, now)
	m.rememberAppDatabaseLocked(appID, addDatabase, databasePort, until, now)
	return nil
}

// rememberAppResolvedLocked records resolved addresses for seeding the app's
// next instances, pruning expired entries and capping the app's set.
func (m *Manager) rememberAppResolvedLocked(appID string, addrs []netip.Addr, until, now time.Time) {
	if appID == "" {
		return
	}
	if m.appResolved == nil {
		m.appResolved = make(map[string]map[netip.Addr]time.Time)
	}
	seen := m.appResolved[appID]
	if seen == nil {
		seen = make(map[netip.Addr]time.Time)
		m.appResolved[appID] = seen
	}
	for a, exp := range seen {
		if !exp.After(now) {
			delete(seen, a)
		}
	}
	for _, a := range addrs {
		if _, ok := seen[a]; !ok && len(seen) >= api.DNSGatedEgressAppSeedMax {
			continue
		}
		seen[a] = until
	}
}

// rememberAppDatabaseLocked records bound database pairs for seeding the
// app's next instances, like rememberAppResolvedLocked.
func (m *Manager) rememberAppDatabaseLocked(appID string, addrs []netip.Addr, port uint16, until, now time.Time) {
	if appID == "" || len(addrs) == 0 {
		return
	}
	if m.appDatabaseResolved == nil {
		m.appDatabaseResolved = make(map[string]map[databaseEgressKey]time.Time)
	}
	seen := m.appDatabaseResolved[appID]
	if seen == nil {
		seen = make(map[databaseEgressKey]time.Time)
		m.appDatabaseResolved[appID] = seen
	}
	for k, exp := range seen {
		if !exp.After(now) {
			delete(seen, k)
		}
	}
	for _, a := range addrs {
		key := databaseEgressKey{a, port}
		if _, ok := seen[key]; !ok && len(seen) >= api.DNSGatedEgressAppSeedMax {
			continue
		}
		seen[key] = until
	}
}

// seedResolvedEgress adds the app's recently resolved addresses to a new
// instance's egress_resolved set, and its bound databases' pairs to its
// egress_db set. It is best effort: a guest whose first connection races the
// seed retries its SYN, and a fresh lookup through the resolver allows the
// address anyway.
func (m *Manager) seedResolvedEgress(ctx context.Context, instance string) {
	m.egressCircuitMu.Lock()
	defer m.egressCircuitMu.Unlock()
	m.mu.Lock()
	inst, ok := m.live[instance]
	if !ok || inst.AppID == "" || inst.Net.Netns == "" || !inst.Net.DNSGated && !inst.Net.DatabaseEgress {
		m.mu.Unlock()
		return
	}
	m.mu.Unlock()
	unlock := m.lockInstanceNetworkPolicy(inst)
	defer unlock()
	m.mu.Lock()
	if m.live[instance] != inst || m.pendingCleanup[instance] != nil {
		m.mu.Unlock()
		return
	}
	now := time.Now()
	pruneTimedGrants(inst.resolvedEgress, now)
	pruneTimedGrants(inst.databaseEgress, now)
	addrs := map[netip.Addr]time.Time{}
	if inst.Net.DNSGated {
		for a, until := range m.appResolved[inst.AppID] {
			if until.Sub(now) >= time.Second && until.After(inst.resolvedEgress[a]) {
				addrs[a] = until
			}
		}
	}
	pairs := map[databaseEgressKey]time.Time{}
	if inst.Net.DatabaseEgress {
		for k, until := range m.appDatabaseResolved[inst.AppID] {
			if until.Sub(now) >= time.Second && until.After(inst.databaseEgress[k]) {
				pairs[k] = until
			}
		}
	}
	// Seeds are best effort; retain valid grants when the instance is full.
	limitTimedSeeds(inst.resolvedEgress, addrs, api.DNSGatedEgressInstanceFamilyMax, func(a netip.Addr) bool { return a.Is4() })
	limitTimedSeeds(inst.databaseEgress, pairs, api.DatabaseEgressInstanceFamilyMax, func(k databaseEgressKey) bool { return k.addr.Is4() })
	nc := inst.Net
	m.mu.Unlock()
	if len(addrs) == 0 && len(pairs) == 0 {
		return
	}
	ctx, err := m.nativeInstanceNetworkContext(ctx, instance, inst.nativeGeneration)
	if err != nil {
		if m.log != nil {
			m.log.Warn("fcvm: seed resolved egress ownership failed", "instance", instance, "err", err)
		}
		return
	}
	if err := m.refreshTimedEgress(ctx, instance, nc, addrs, pairs); err != nil {
		if m.log != nil {
			m.log.Warn("fcvm: seed resolved egress failed", "instance", instance, "addresses", len(addrs), "databases", len(pairs), "err", err)
		}
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cur, ok := m.live[instance]; ok && cur == inst {
		if inst.resolvedEgress == nil {
			inst.resolvedEgress = make(map[netip.Addr]time.Time, len(addrs))
		}
		for a, until := range addrs {
			inst.resolvedEgress[a] = until
		}
		if inst.databaseEgress == nil && len(pairs) > 0 {
			inst.databaseEgress = make(map[databaseEgressKey]time.Time)
		}
		for pair, until := range pairs {
			inst.databaseEgress[pair] = until
		}
	}
}
