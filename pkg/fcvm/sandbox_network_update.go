package fcvm

// Live network updates (ADR-20261210094342 §4): a running sandbox session's
// domain policy and brokered credentials are replaced in place. Addresses no
// allowed name holds leave the egress_resolved sets at once, open flows to
// them and to the hosts of changed credentials are cut, the broker is
// registered again, and the guest trusts the new broker CA.

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// SandboxNetworkUpdate is a running session's new network policy. It
// replaces the policy and the credentials whole: no sealed credentials
// removes them all.
type SandboxNetworkUpdate struct {
	Revision          int64
	EgressAllow       []string
	EgressDeny        []string
	CredentialsSealed []byte
	CredentialsSet    string
	// CountUpload counts what the session sends to the internet, and
	// UploadLimitBytes limits it; 0 lifts the limit (ADR-20270101090000 §3).
	CountUpload      bool
	UploadLimitBytes int64
}

// sandboxGrantNamesPerAddr bounds the names kept for one granted address.
// Past it the address is treated as held by an allowed name: it is never
// revoked by name, only by its TTL, which keeps today's behaviour.
const sandboxGrantNamesPerAddr = 32

// sandboxGrantNamesOverflow marks an address with more names than kept.
const sandboxGrantNamesOverflow = "\x00overflow"

// recordSandboxGrantNames notes that name resolved to addrs for a sandbox
// session's VM, so a later policy change can tell which addresses only a
// refused name holds. Caller holds m.mu.
func recordSandboxGrantNames(inst *Instance, name string, addrs []netip.Addr) {
	name = sandboxWebName(name)
	if name == "" {
		return
	}
	if inst.sandboxGrantNames == nil {
		inst.sandboxGrantNames = make(map[netip.Addr]map[string]struct{})
	}
	// Forget addresses the VM no longer holds once the map outgrows what the
	// egress sets can hold.
	if len(inst.sandboxGrantNames) > 2*api.DNSGatedEgressInstanceFamilyMax {
		paired := map[netip.Addr]bool{}
		for k := range inst.sandboxRulePairs {
			paired[k.addr] = true
		}
		for a := range inst.sandboxGrantNames {
			if _, held := inst.resolvedEgress[a]; !held && !paired[a] {
				delete(inst.sandboxGrantNames, a)
			}
		}
	}
	for _, a := range addrs {
		a = a.Unmap()
		if !a.IsValid() {
			continue
		}
		names := inst.sandboxGrantNames[a]
		if names == nil {
			names = make(map[string]struct{}, 1)
			inst.sandboxGrantNames[a] = names
		}
		if _, ok := names[name]; ok {
			continue
		}
		if len(names) >= sandboxGrantNamesPerAddr {
			names[sandboxGrantNamesOverflow] = struct{}{}
			continue
		}
		names[name] = struct{}{}
	}
}

// sandboxNetworkPlan is what an update changes on one VM.
type sandboxNetworkPlan struct {
	// revoke leaves the egress_resolved sets; cut loses its open flows.
	revoke []netip.Addr
	cut    []netip.Addr
	// addPairs and dropPairs change egress_rule_pairs
	// (ADR-20261211105334 §3); dropped pairs lose their open flows unless
	// their address is cut whole.
	addPairs  map[databaseEgressKey]time.Time
	dropPairs []netns.SandboxRulePair
	// flushPairs empties egress_rule_pairs first (an adopted session's
	// unnamed pairs); keepPairs are then added back.
	flushPairs bool
	keepPairs  map[databaseEgressKey]time.Time
	// addResolved joins egress_resolved: addresses only a port rule held
	// whose name a web rule now opens.
	addResolved map[netip.Addr]time.Time
	// ranges and deny replace the range sets; cutRanges lose their flows.
	ranges    []netns.SandboxEgressRuleRange
	deny      []netip.Prefix
	cutRanges []rangeCut
	// udp: the old or the new policy lists UDP addresses
	// (ADR-20261226104500), so their set is replaced too.
	udp bool
}

// planSandboxNetwork swaps the instance's domain policy and names the
// addresses to revoke and cut. oldHosts are the hosts of credentials the
// update changes or removes; ranges and deny are the new policy's range
// sets. Caller holds m.mu.
func planSandboxNetwork(inst *Instance, allow, deny, oldHosts []string, ranges []netns.SandboxEgressRuleRange,
	denied []netip.Prefix, now time.Time) sandboxNetworkPlan {
	policyChanged := !slices.Equal(inst.webAllow, allow) || !slices.Equal(inst.webDeny, deny)
	inst.webAllow, inst.webDeny = slices.Clone(allow), slices.Clone(deny)
	var credRules []string
	for _, h := range oldHosts {
		credRules = append(credRules, api.SandboxCredentialHostRule(h))
	}
	plan := sandboxNetworkPlan{addPairs: map[databaseEgressKey]time.Time{}, addResolved: map[netip.Addr]time.Time{}, ranges: ranges, deny: denied}
	pairsByAddr := map[netip.Addr][]uint16{}
	for k := range inst.sandboxRulePairs {
		pairsByAddr[k.addr] = append(pairsByAddr[k.addr], k.port)
	}
	cutWhole := map[netip.Addr]bool{}
	for a, names := range inst.sandboxGrantNames {
		_, held := inst.resolvedEgress[a]
		web, credential, overflow := false, false, false
		var ports []uint16
		for n := range names {
			if n == sandboxGrantNamesOverflow {
				overflow = true
				continue
			}
			if len(credRules) > 0 && api.SandboxEgressAllows(credRules, nil, n) {
				credential = true
			}
			if !inst.Net.SandboxWeb {
				web = true
				continue
			}
			w, p := api.SandboxEgressNamePorts(inst.webAllow, inst.webDeny, n)
			web = web || w
			for _, port := range p {
				if !slices.Contains(ports, port) {
					ports = append(ports, port)
				}
			}
			if !w && len(p) == 0 {
				delete(names, n)
			}
		}
		web = web || overflow
		if !web && len(ports) == 0 && !overflow {
			delete(inst.sandboxGrantNames, a)
		}
		switch {
		case !web && held:
			plan.revoke = append(plan.revoke, a)
			plan.cut = append(plan.cut, a)
			cutWhole[a] = true
		case credential && held:
			plan.cut = append(plan.cut, a)
			cutWhole[a] = true
		}
		if overflow {
			continue
		}
		until := inst.resolvedEgress[a]
		for _, port := range pairsByAddr[a] {
			until = maxTime(until, inst.sandboxRulePairs[databaseEgressKey{a, port}])
		}
		for _, port := range pairsByAddr[a] {
			if !slices.Contains(ports, port) {
				plan.dropPairs = append(plan.dropPairs, netns.SandboxRulePair{Addr: a, Port: port})
			}
		}
		for _, port := range ports {
			if !slices.Contains(pairsByAddr[a], port) && until.Sub(now) >= time.Second {
				plan.addPairs[databaseEgressKey{a, port}] = until
			}
		}
		if web && !held && inst.Net.SandboxWeb && until.Sub(now) >= time.Second {
			plan.addResolved[a] = until
		}
		delete(pairsByAddr, a)
	}
	// Pairs whose address no name holds any more.
	for a, ports := range pairsByAddr {
		for _, port := range ports {
			plan.dropPairs = append(plan.dropPairs, netns.SandboxRulePair{Addr: a, Port: port})
		}
	}
	// An adopted session's grants from before the restart have no names, so
	// a policy change cannot tell which a refused name holds: revoke them
	// all, and flush its port pairs, which have none either; the guest's
	// next lookup grants again what is still allowed.
	if inst.sandboxGrantNamesUnknown && policyChanged && inst.Net.SandboxWeb {
		for a := range inst.resolvedEgress {
			if _, named := inst.sandboxGrantNames[a]; !named {
				plan.revoke = append(plan.revoke, a)
				plan.cut = append(plan.cut, a)
			}
		}
		plan.flushPairs = true
		inst.sandboxGrantNamesUnknown = false
	}
	for _, p := range plan.dropPairs {
		if cutWhole[p.Addr] {
			continue
		}
		plan.cutRanges = append(plan.cutRanges, rangeCut{prefix: netip.PrefixFrom(p.Addr, p.Addr.BitLen()), port: p.Port})
	}
	plan.cutRanges = append(plan.cutRanges, sandboxRangeCuts(inst.Net.SandboxRuleRanges, ranges, inst.Net.SandboxRuleDeny, denied)...)
	plan.udp = netns.SandboxRulesOpenUDP(inst.Net.SandboxRuleRanges) || netns.SandboxRulesOpenUDP(ranges)
	slices.SortFunc(plan.revoke, func(a, b netip.Addr) int { return a.Compare(b) })
	slices.SortFunc(plan.cut, func(a, b netip.Addr) int { return a.Compare(b) })
	slices.SortFunc(plan.dropPairs, func(a, b netns.SandboxRulePair) int {
		if c := a.Addr.Compare(b.Addr); c != 0 {
			return c
		}
		return int(a.Port) - int(b.Port)
	})
	return plan
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

// commands is the plan's nft transaction: revoked addresses, pair changes
// and the new range sets, applied together.
func (p sandboxNetworkPlan) commands(nc netns.Config) [][]string {
	var cmds [][]string
	if p.udp {
		cmds = append(cmds, nc.SandboxUDPRulesReplaceCommands(p.ranges)...)
	}
	cmds = append(cmds, nc.ResolvedEgressDeleteCommands(p.revoke)...)
	for a, until := range p.addResolved {
		cmds = append(cmds, nc.ResolvedEgressAddCommands([]netip.Addr{a}, time.Until(until))...)
	}
	if p.flushPairs {
		cmds = append(cmds, nc.SandboxRulePairsFlushCommands()...)
		for k, until := range p.keepPairs {
			if ttl := time.Until(until); ttl >= time.Second {
				cmds = append(cmds, nc.SandboxRulePairsAddCommands([]netns.SandboxRulePair{{Addr: k.addr, Port: k.port}}, ttl)...)
			}
		}
		return append(cmds, nc.SandboxRuleSetsReplaceCommands(p.deny, p.ranges)...)
	}
	cmds = append(cmds, nc.SandboxRulePairsDeleteCommands(p.dropPairs)...)
	for k, until := range p.addPairs {
		ttl := time.Until(until)
		cmds = append(cmds, nc.SandboxRulePairsAddCommands([]netns.SandboxRulePair{{Addr: k.addr, Port: k.port}}, ttl)...)
	}
	if nc.SandboxWeb {
		cmds = append(cmds, nc.SandboxRuleSetsReplaceCommands(p.deny, p.ranges)...)
	}
	return cmds
}

// brokerHosts lists a broker's credential hosts.
func brokerHosts(b *agentproxy.BrokerSpec) []string {
	if b == nil {
		return nil
	}
	var hosts []string
	for _, c := range b.Credentials {
		hosts = append(hosts, c.Hosts...)
	}
	return hosts
}

// sameBroker reports whether two brokers are one credential set: each set
// has its own CA.
func sameBroker(a, b *agentproxy.BrokerSpec) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.CACertPEM == b.CACertPEM
}

// SandboxCredentialUpdates reports whether a live update can give the
// sandbox on instance brokered credentials: its VM is registered with the
// agent egress gateway, which brokers them.
func (m *Manager) SandboxCredentialUpdates(instance string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	for a, owner := range m.agentEgress.addrs {
		if owner == instance {
			_, ok := m.agentEgress.registered[a]
			return ok
		}
	}
	return false
}

// SandboxIPv6 reports whether the sandbox session on instance was given
// IPv6 egress: its namespace has an IPv6 route out and nothing revoked it
// (ADR-20261213134629 §7). A cold-booted guest confirms its link from the
// console after it is published (§8), so the booted frame cannot wait for
// that confirmation.
func (m *Manager) SandboxIPv6(instance string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	inst := m.live[instance]
	return inst != nil && inst.Net.IPv6 && !inst.ipv6Revoked
}

// UpdateSandboxNetwork applies u to the running sandbox session on
// instance. Any error leaves the VM in an unknown state between the old
// policy and the new one, so the caller ends the session (fails closed),
// and every later update to the VM is refused: a retry of the same revision
// would find its state half changed and skip what failed.
func (m *Manager) UpdateSandboxNetwork(ctx context.Context, instance string, u SandboxNetworkUpdate) (err error) {
	m.mu.Lock()
	inst := m.live[instance]
	if inst == nil || inst.SandboxID == "" {
		m.mu.Unlock()
		return fmt.Errorf("fcvm: no running sandbox session on %s", instance)
	}
	if inst.sandboxNetworkMu == nil {
		inst.sandboxNetworkMu = new(sync.Mutex)
	}
	updateMu := inst.sandboxNetworkMu
	m.mu.Unlock()
	updateMu.Lock()
	defer updateMu.Unlock()
	m.mu.Lock()
	if m.live[instance] != inst {
		m.mu.Unlock()
		return fmt.Errorf("fcvm: sandbox session on %s ended during the update", instance)
	}
	if inst.sandboxNetworkBroken {
		m.mu.Unlock()
		return fmt.Errorf("fcvm: an earlier network update to %s failed part way; the session must end", instance)
	}
	if u.Revision > 0 && u.Revision <= inst.sandboxNetworkRevision {
		m.mu.Unlock()
		return nil
	}
	network := api.SandboxNetworkNone
	switch {
	case inst.Net.SandboxWeb:
		network = api.SandboxNetworkWeb
	case inst.Net.SandboxRegistries:
		network = api.SandboxNetworkRegistries
	}
	var addr netip.Addr
	var reg agentEgressRegistration
	registered := false
	for a, owner := range m.agentEgress.addrs {
		if owner == instance {
			addr = a
			reg, registered = m.agentEgress.registered[a]
			break
		}
	}
	m.mu.Unlock()
	if len(u.EgressAllow)+len(u.EgressDeny) > 0 && network != api.SandboxNetworkWeb {
		return errors.New("fcvm: a domain policy needs a web-mode session")
	}
	creds, err := m.openSandboxCredentials(SandboxWakeRequest{CredentialsSealed: u.CredentialsSealed, CredentialsSet: u.CredentialsSet,
		Network: network})
	if err != nil {
		return err
	}
	var broker *agentproxy.BrokerSpec
	if creds != nil {
		broker = creds.broker
	}
	if broker != nil && !registered {
		return fmt.Errorf("%w: the session is not registered with the agent egress gateway", ErrCredentialBrokerUnsupported)
	}
	var ranges []netns.SandboxEgressRuleRange
	var denied []netip.Prefix
	if network == api.SandboxNetworkWeb {
		m.mu.Lock()
		denySet := inst.Net.DenySet
		m.mu.Unlock()
		if ranges, denied, err = sandboxRuleSets(u.EgressAllow, u.EgressDeny, denySet); err != nil {
			return err
		}
	}
	credsChanged := !sameBroker(reg.broker, broker)
	var oldHosts []string
	if credsChanged {
		oldHosts = brokerHosts(reg.broker)
	}

	defer func() {
		m.mu.Lock()
		if err != nil {
			inst.sandboxNetworkBroken = true
		} else {
			inst.sandboxNetworkRevision = max(inst.sandboxNetworkRevision, u.Revision)
		}
		m.mu.Unlock()
		// A successor must restore the policy now in force; a broken VM's
		// record stops saying adoptable, so a restart kills it. A record
		// left with the older policy fails the update, which ends the
		// session (sandboxAdoptableLocked refuses a broken VM).
		if rerr := m.recordSandboxNetworkUpdate(instance, inst); rerr != nil && err == nil {
			m.mu.Lock()
			inst.sandboxNetworkBroken = true
			m.mu.Unlock()
			_ = m.recordSandboxNetworkUpdate(instance, inst)
			err = rerr
		}
	}()
	// The gateway takes the new broker before any flow is cut: a guest that
	// reconnects at once must not reach the old one, which still swaps in
	// the old values.
	//
	// It also stops falling back to IPv4 before new rules apply: a fallback
	// reaches an address the rules never saw.
	openWeb := agentEgressOpenWeb(network, u.EgressAllow, u.EgressDeny)
	if closing := reg.openWeb && !openWeb; (credsChanged || closing) && registered {
		if credsChanged && broker != nil {
			// The record stops saying adoptable before the gateway holds the
			// broker: a successor after a crash in between would register
			// the session without it.
			m.mu.Lock()
			inst.agentEgressSecretHeld = true
			m.mu.Unlock()
			if err := m.recordSandboxNetworkUpdate(instance, inst); err != nil {
				return err
			}
		}
		if err := m.registerAgentEgress(ctx, addr, instance, reg.accountID, reg.sandboxID, reg.upstream, broker, reg.egress, reg.openWeb && openWeb); err != nil {
			if !credsChanged {
				return fmt.Errorf("fcvm: register the new egress rules: %w", err)
			}
			return fmt.Errorf("%w: register the new broker: %w", ErrCredentialBrokerUnsupported, err)
		}
		if credsChanged && broker == nil {
			m.mu.Lock()
			inst.agentEgressSecretHeld = false
			m.mu.Unlock()
		}
	}

	unlock := m.lockInstanceNetworkPolicy(inst)
	defer unlock()
	m.mu.Lock()
	if m.live[instance] != inst {
		m.mu.Unlock()
		return fmt.Errorf("fcvm: sandbox session on %s ended during the update", instance)
	}
	now := time.Now()
	pruneTimedGrants(inst.sandboxRulePairs, now)
	plan := planSandboxNetwork(inst, u.EgressAllow, u.EgressDeny, oldHosts, ranges, denied, now)
	for _, a := range plan.revoke {
		delete(inst.resolvedEgress, a)
	}
	for _, p := range plan.dropPairs {
		delete(inst.sandboxRulePairs, databaseEgressKey{p.Addr, p.Port})
	}
	if len(plan.addPairs) > 0 && inst.sandboxRulePairs == nil {
		inst.sandboxRulePairs = make(map[databaseEgressKey]time.Time, len(plan.addPairs))
	}
	for k, until := range plan.addPairs {
		inst.sandboxRulePairs[k] = until
	}
	for a, until := range plan.addResolved {
		inst.resolvedEgress[a] = until
	}
	if plan.flushPairs {
		plan.keepPairs = maps.Clone(inst.sandboxRulePairs)
	}
	if inst.Net.SandboxWeb {
		inst.Net.SandboxRuleRanges, inst.Net.SandboxRuleDeny = ranges, denied
	}
	nc, generation := inst.Net, inst.nativeGeneration
	m.mu.Unlock()

	cmds := plan.commands(nc)
	upload, err := m.sandboxUploadUpdate(ctx, nc, u)
	if err != nil {
		return fmt.Errorf("fcvm: read upload of %s: %w", instance, err)
	}
	if cmds = append(cmds, upload...); nc.Netns != "" && (len(cmds) > 0 || len(plan.cut) > 0 || len(plan.cutRanges) > 0) {
		netCtx, err := m.nativeInstanceNetworkContext(ctx, instance, generation)
		if err != nil {
			return err
		}
		if err := m.runAtomicNetworkPolicy(netCtx, nc.Netns, cmds); err != nil {
			return fmt.Errorf("fcvm: replace egress for %s: %w", instance, err)
		}
		for _, a := range plan.cut {
			if err := m.cutConntrackFlows(netCtx, nc.Netns, a); err != nil {
				return fmt.Errorf("fcvm: cut flows to %s for %s: %w", a, instance, err)
			}
		}
		for _, c := range plan.cutRanges {
			if err := m.cutConntrackRange(netCtx, nc.Netns, c); err != nil {
				return fmt.Errorf("fcvm: cut flows to %s for %s: %w", c.prefix, instance, err)
			}
		}
	}
	if openWeb && !reg.openWeb {
		// The rules are gone: the next renewal says so.
		m.mu.Lock()
		if held, ok := m.agentEgress.registered[addr]; ok && held.instance == instance {
			held.openWeb = true
			m.agentEgress.registered[addr] = held
		}
		m.mu.Unlock()
	}
	if credsChanged && creds != nil {
		dialer, ok := m.vmm.(SandboxDialer)
		if !ok {
			return errors.New("fcvm: the vmm cannot dial sandbox sessions")
		}
		if err := installSandboxEgressTrust(ctx, dialer, instance, creds); err != nil {
			return err
		}
	}
	if m.log != nil {
		m.log.Info("fcvm: sandbox network updated", "instance", instance, "revision", u.Revision, "allow", len(u.EgressAllow),
			"deny", len(u.EgressDeny), "revoked", len(plan.revoke), "cut", len(plan.cut), "pairs_dropped", len(plan.dropPairs),
			"ranges_cut", len(plan.cutRanges), "credentials_changed", credsChanged)
	}
	return nil
}

// cutConntrackFlows deletes the VM namespace's conntrack entries to addr:
// the next packet of such a flow is a new flow the DNS gate checks.
func (m *Manager) cutConntrackFlows(ctx context.Context, namespace string, addr netip.Addr) error {
	family := "ipv4"
	if addr.Is6() {
		family = "ipv6"
	}
	return m.cutConntrack(ctx, namespace, []string{"-f", family, "-d", addr.String()})
}

// cutConntrack deletes the VM namespace's conntrack entries filter
// matches. conntrack exits non-zero when nothing matched, so a failed delete
// is checked with a listing.
func (m *Manager) cutConntrack(ctx context.Context, namespace string, filter []string) error {
	argv := append([]string{"ip", "netns", "exec", namespace, "conntrack", "-D"}, filter...)
	runner, err := m.networkCommandRunner(ctx)
	if err != nil {
		return err
	}
	delErr := runner.Run(ctx, argv)
	if delErr == nil {
		return nil
	}
	capture, err := m.networkCaptureRunner(ctx)
	if err != nil || capture == nil {
		return delErr
	}
	out, err := capture.RunCapture(ctx, append([]string{"ip", "netns", "exec", namespace, "conntrack", "-L"}, filter...))
	if err != nil {
		return errors.Join(delErr, err)
	}
	if conntrackHasEntries(out) {
		return delErr
	}
	return nil
}

// conntrackHasEntries reports whether a conntrack listing holds a flow. The
// summary conntrack writes to stderr ("conntrack v1.4.8 (conntrack-tools):
// 0 flow entries have been shown.") is not one: some runners capture stderr
// with stdout.
func conntrackHasEntries(out []byte) bool {
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "conntrack v") {
			continue
		}
		return true
	}
	return false
}
