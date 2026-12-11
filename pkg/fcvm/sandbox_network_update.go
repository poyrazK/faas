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
	"net/netip"
	"slices"
	"strings"
	"sync"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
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
		for a := range inst.sandboxGrantNames {
			if _, held := inst.resolvedEgress[a]; !held {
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
}

// planSandboxNetwork swaps the instance's domain policy and names the
// addresses to revoke and cut. oldHosts are the hosts of credentials the
// update changes or removes. Caller holds m.mu.
func planSandboxNetwork(inst *Instance, allow, deny, oldHosts []string) sandboxNetworkPlan {
	policyChanged := !slices.Equal(inst.webAllow, allow) || !slices.Equal(inst.webDeny, deny)
	inst.webAllow, inst.webDeny = slices.Clone(allow), slices.Clone(deny)
	var credRules []string
	for _, h := range oldHosts {
		credRules = append(credRules, api.SandboxCredentialHostRule(h))
	}
	var plan sandboxNetworkPlan
	for a, names := range inst.sandboxGrantNames {
		_, held := inst.resolvedEgress[a]
		kept, credential := false, false
		for n := range names {
			if n == sandboxGrantNamesOverflow {
				kept = true
				continue
			}
			if len(credRules) > 0 && api.SandboxEgressAllows(credRules, nil, n) {
				credential = true
			}
			if !inst.Net.SandboxWeb || api.SandboxEgressAllows(inst.webAllow, inst.webDeny, n) {
				kept = true
				continue
			}
			delete(names, n)
		}
		switch {
		case !kept:
			delete(inst.sandboxGrantNames, a)
			if held {
				plan.revoke = append(plan.revoke, a)
				plan.cut = append(plan.cut, a)
			}
		case credential && held:
			plan.cut = append(plan.cut, a)
		}
	}
	// An adopted session's grants from before the restart have no names, so
	// a policy change cannot tell which a refused name holds: revoke them
	// all; the guest's next lookup grants again what is still allowed.
	if inst.sandboxGrantNamesUnknown && policyChanged && inst.Net.SandboxWeb {
		for a := range inst.resolvedEgress {
			if _, named := inst.sandboxGrantNames[a]; !named {
				plan.revoke = append(plan.revoke, a)
				plan.cut = append(plan.cut, a)
			}
		}
		inst.sandboxGrantNamesUnknown = false
	}
	slices.SortFunc(plan.revoke, func(a, b netip.Addr) int { return a.Compare(b) })
	slices.SortFunc(plan.cut, func(a, b netip.Addr) int { return a.Compare(b) })
	return plan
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
	if credsChanged && registered {
		if err := m.registerAgentEgress(ctx, addr, instance, reg.accountID, reg.sandboxID, reg.upstream, broker); err != nil {
			return fmt.Errorf("%w: register the new broker: %w", ErrCredentialBrokerUnsupported, err)
		}
	}

	unlock := m.lockInstanceNetworkPolicy(inst)
	defer unlock()
	m.mu.Lock()
	if m.live[instance] != inst {
		m.mu.Unlock()
		return fmt.Errorf("fcvm: sandbox session on %s ended during the update", instance)
	}
	plan := planSandboxNetwork(inst, u.EgressAllow, u.EgressDeny, oldHosts)
	for _, a := range plan.revoke {
		delete(inst.resolvedEgress, a)
	}
	nc, generation := inst.Net, inst.nativeGeneration
	m.mu.Unlock()

	if nc.Netns != "" && (len(plan.revoke) > 0 || len(plan.cut) > 0) {
		netCtx, err := m.nativeInstanceNetworkContext(ctx, instance, generation)
		if err != nil {
			return err
		}
		if err := m.runAtomicNetworkPolicy(netCtx, nc.Netns, nc.ResolvedEgressDeleteCommands(plan.revoke)); err != nil {
			return fmt.Errorf("fcvm: revoke egress for %s: %w", instance, err)
		}
		for _, a := range plan.cut {
			if err := m.cutConntrackFlows(netCtx, nc.Netns, a); err != nil {
				return fmt.Errorf("fcvm: cut flows to %s for %s: %w", a, instance, err)
			}
		}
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
			"deny", len(u.EgressDeny), "revoked", len(plan.revoke), "cut", len(plan.cut), "credentials_changed", credsChanged)
	}
	return nil
}

// cutConntrackFlows deletes the VM namespace's conntrack entries to addr:
// the next packet of such a flow is a new flow the DNS gate checks. conntrack
// exits non-zero when nothing matched, so a failed delete is checked with a
// listing.
func (m *Manager) cutConntrackFlows(ctx context.Context, namespace string, addr netip.Addr) error {
	family := "ipv4"
	if addr.Is6() {
		family = "ipv6"
	}
	argv := []string{"ip", "netns", "exec", namespace, "conntrack", "-D", "-f", family, "-d", addr.String()}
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
	out, err := capture.RunCapture(ctx, []string{"ip", "netns", "exec", namespace, "conntrack", "-L", "-f", family, "-d", addr.String()})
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
