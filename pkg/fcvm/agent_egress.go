package fcvm

// The agent egress gateway (ADR-20261117185346): every sandbox session VM
// with egress leaves through the agent tunnel (wg-agent), on its own address
// in this node's slice, and never through the tenant gateway or the node's
// own address. vmmd marks the VM's bridged traffic, routes the mark to the
// agent table, and drops marked traffic that table cannot route.

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/agentproxy"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/netns"
)

// AgentEgressConfig is this node's side of the agent tunnel.
type AgentEgressConfig struct {
	// Iface is the agent tunnel's interface, wg-agent.
	Iface string
	// Slice is this node's slice of the agent tunnel. Its first host
	// address is the node's; every other host address is an agent VM's.
	Slice netip.Prefix
	// Table is the policy-routing table whose default route is Iface.
	Table int
	// HandshakeMaxAge is how old the tunnel's latest handshake may be when
	// an agent VM boots (api.AgentEgressHandshakeMaxAgeSec).
	HandshakeMaxAge time.Duration
	// Proxy is the gateway's politeness proxy. When set, every agent VM is
	// registered with it before boot, and a VM it cannot register does not
	// boot (ADR-20261117185346 §3–§4). Nil while the gateway forwards agent
	// traffic directly.
	Proxy AgentEgressProxy
	// ProxyRenewEvery is how often live registrations are renewed; it must
	// be well under the proxy's registration TTL.
	ProxyRenewEvery time.Duration
	// IPv6 carries agent VMs' IPv6 through the tunnel too
	// (FAAS_AGENT_EGRESS_IPV6, ADR-20261213134629 amendment 2026-12-18).
	// Every agent VM's IPv6 is then marked, kept to the tunnel and
	// source-NATed to its mapped tunnel address; a VM gets IPv6 only while
	// the node has tenant IPv6 and the agent table has an IPv6 default
	// route.
	IPv6 bool
	// Dedicated is the node-placed gateway dedicated sandbox egress
	// addresses are routed into (ADR-20261220090000 §5); nil refuses
	// sessions with one.
	Dedicated *AgentDedicatedEgress
}

// The agent rules sit ahead of the static-egress exception (100) and the
// tenant tunnel's source rules (10000+).
const (
	agentEgressLookupPriority      = "95"
	agentEgressUnreachablePriority = "96"
)

// errAgentEgressUnavailable refuses a boot while the agent tunnel cannot
// carry the VM; the caller retries (ADR-20261117185346 §3).
var errAgentEgressUnavailable = errors.New("agent egress gateway unavailable")

// agentEgressState is the Manager's agent tunnel: its config and the
// addresses its VMs hold. addrs and starting are guarded by Manager.mu.
type agentEgressState struct {
	cfg *AgentEgressConfig
	// addrs maps each held agent address to its instance.
	addrs map[netip.Addr]string
	// starting holds the rules of agent VMs booting, before they are live.
	starting map[string]netns.AgentEgressRule
	// registered are the addresses the proxy holds a registration for.
	registered map[netip.Addr]agentEgressRegistration
	// regMu orders every registration call, so a late renewal or removal
	// never lands after the address has moved to another VM. It is taken
	// before Manager.mu, never inside it.
	regMu sync.Mutex
	// unregister forgets a released address at the proxy, then frees it.
	unregister func(netip.Addr)
	// now is the clock the handshake age is read against; nil is time.Now.
	now func() time.Time
	// ipv6Route caches whether the agent table had an IPv6 default route
	// when last read, and when.
	ipv6Mu        sync.Mutex
	ipv6Route     bool
	ipv6RouteSeen time.Time
	// dedicated maps a held agent address to its session's dedicated
	// egress address (ADR-20261220090000 §5). Guarded by Manager.mu.
	dedicated map[netip.Addr]netip.Addr
	// dedicatedMu orders syncAgentDedicatedEgress; dedicatedInstalled are
	// the addresses it last installed.
	dedicatedMu        sync.Mutex
	dedicatedInstalled map[netip.Addr]bool
	// adopt bounds the restart's tunnel session adoptions together
	// (adoptAgentEgress); guarded by Manager.mu.
	adopt agentEgressAdoptPass
}

// agentEgressAdoptPass is one restart's tunnel adoptions: one deadline for
// all of them, the routing installed once, and the first registration
// failure failing the rest closed at once. vmmd adopts before it reports
// ready, so a gateway that is down must not cost every session its own
// timeout (a node with 60 sessions would outlast the unit's start timeout
// and restart in a loop).
type agentEgressAdoptPass struct {
	deadline time.Time
	routed   bool
	failed   error
}

func (s *agentEgressState) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// SetAgentEgress turns the agent tunnel on for this Manager. Without it,
// sandbox sessions keep the tenant path.
func (m *Manager) SetAgentEgress(cfg AgentEgressConfig) error {
	switch {
	case strings.TrimSpace(cfg.Iface) == "":
		return errors.New("fcvm: agent egress needs its interface")
	case !cfg.Slice.IsValid() || !cfg.Slice.Addr().Is4() || cfg.Slice.Bits() > 28 || cfg.Slice.Masked() != cfg.Slice:
		return fmt.Errorf("fcvm: agent egress slice %s must be an IPv4 network of at most /28", cfg.Slice)
	case cfg.Table <= 0:
		return errors.New("fcvm: agent egress needs its routing table")
	case cfg.HandshakeMaxAge <= 0:
		return errors.New("fcvm: agent egress needs a handshake age bound")
	case cfg.Proxy != nil && cfg.ProxyRenewEvery <= 0:
		return errors.New("fcvm: agent egress proxy needs a renewal interval")
	}
	if cfg.Dedicated != nil {
		if err := cfg.Dedicated.validate(); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s := &m.agentEgress
	s.cfg = &cfg
	s.addrs = map[netip.Addr]string{}
	s.starting = map[string]netns.AgentEgressRule{}
	s.registered = map[netip.Addr]agentEgressRegistration{}
	s.dedicated = map[netip.Addr]netip.Addr{}
	s.dedicatedInstalled = map[netip.Addr]bool{}
	s.unregister = m.unregisterAgentEgress
	return nil
}

// agentEgressOn reports whether sandbox sessions leave through the agent
// tunnel.
func (m *Manager) agentEgressOn() bool { return m.agentEgress.cfg != nil }

// agentEgressVM is whether a wake's VM leaves through the agent tunnel: a
// sandbox session, or a Run or an agent run with egress (ADR-20261224160000,
// ADR-20261226200000 §6). One without network has none; an agent run reaches
// its model over vsock in any case.
func agentEgressVM(req WakeRequest) bool {
	return (req.sandboxID != "" || req.ExecutionOnly) && (req.sandboxNetwork == api.SandboxNetworkRegistries || req.sandboxNetwork == api.SandboxNetworkWeb)
}

// prepareAgentEgressWake gives a booting agent VM its address and installs
// its rules before the boot. The returned func undoes it when the wake fails.
func (m *Manager) prepareAgentEgressWake(ctx context.Context, req WakeRequest, lease Lease) (func(), error) {
	if req.sandboxDedicatedEgress.IsValid() {
		// A dedicated address leaves only through this node's own gateway,
		// registered with its proxy (ADR-20261220090000 §5).
		if !agentEgressVM(req) || !m.agentEgressOn() || m.agentEgress.cfg.Dedicated == nil || m.agentEgress.cfg.Proxy == nil ||
			!req.sandboxDedicatedEgress.Is4() {
			return nil, ErrDedicatedEgressUnavailable
		}
	}
	if !agentEgressVM(req) || !m.agentEgressOn() {
		if req.sandboxEgressProxy != "" || req.sandboxBroker != nil {
			// Never leave from Gregale's addresses in its place, nor without
			// the broker (ADR-20261208174206 §6).
			return nil, ErrEgressProxyUnavailable
		}
		return func() {}, nil
	}
	cfg := m.agentEgress.cfg
	if m.hostRenderer == nil {
		return nil, errors.New("agent egress requires the host policy renderer")
	}
	if !lease.HostIP.Is4() {
		return nil, errors.New("agent egress requires an IPv4 lease")
	}
	policy := netns.ActiveHostPolicyForRender()
	if policy == nil || policy.BridgeName == "" {
		return nil, errors.New("agent egress requires the host egress policy")
	}
	// Each check runs a host command, so they run side by side: every
	// session start waits for them.
	var routingErr error
	routed := make(chan struct{})
	go func() {
		defer close(routed)
		routingErr = m.ensureAgentEgressRouting(ctx, policy.BridgeName, cfg.Table, cfg.IPv6)
	}()
	handshakeErr := m.agentEgressHandshakeFresh(ctx, cfg)
	<-routed
	if handshakeErr != nil {
		return nil, fmt.Errorf("%w: %w", errAgentEgressUnavailable, handshakeErr)
	}
	if routingErr != nil {
		return nil, routingErr
	}
	m.mu.Lock()
	addr, ok := m.agentEgress.allocateLocked(req.Instance)
	if ok {
		m.agentEgress.starting[req.Instance] = agentEgressRule(cfg, lease.HostIP, addr, req.AccountID, agentEgressSession(req.sandboxID, req.Instance))
		if req.sandboxDedicatedEgress.IsValid() {
			m.agentEgress.dedicated[addr] = req.sandboxDedicatedEgress
		}
	}
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w: slice %s is full", errAgentEgressUnavailable, cfg.Slice)
	}
	undo := func() {
		m.mu.Lock()
		delete(m.agentEgress.starting, req.Instance)
		m.agentEgress.releaseLocked(req.Instance)
		m.mu.Unlock()
		_ = m.renderHostSMTPAllowlistRules(context.WithoutCancel(ctx), false)
	}
	if req.sandboxDedicatedEgress.IsValid() {
		// The gateway must hold the address before its proxy takes the
		// registration that names it.
		if err := m.syncAgentDedicatedEgress(ctx); err != nil {
			undo()
			return nil, err
		}
	}
	// The registration and the host rules both precede the boot and do not
	// depend on each other. Both have ended before undo may run, so it
	// never races either.
	var renderErr error
	rendered := make(chan struct{})
	go func() {
		defer close(rendered)
		renderErr = m.renderHostSMTPAllowlistRules(ctx, false)
	}()
	registerErr := m.registerAgentEgress(ctx, addr, req.Instance, req.AccountID, agentEgressSession(req.sandboxID, req.Instance), req.sandboxEgressProxy,
		req.sandboxBroker, req.sandboxDedicatedEgress, agentEgressOpenWeb(req.sandboxNetwork, req.sandboxEgressAllow, req.sandboxEgressDeny))
	if registerErr == nil && req.sandboxTrafficLog && req.sandboxNetwork == api.SandboxNetworkWeb {
		m.startGatewayTraffic(ctx, req.Instance, addr)
	}
	<-rendered
	if registerErr != nil {
		undo()
		if req.sandboxDedicatedEgress.IsValid() {
			return nil, fmt.Errorf("%w: %w", ErrDedicatedEgressUnavailable, registerErr)
		}
		if req.sandboxBroker != nil && !agentproxy.Restarting(registerErr) {
			// A gateway that cannot take the broker (one from before it, or
			// a body over its cap) is the broker's refusal, not a lost
			// tunnel (ADR-20261208174206 §6). One that is restarting is a lost
			// tunnel: the session is queued again, not failed.
			return nil, fmt.Errorf("%w: %w: %w", ErrCredentialBrokerUnsupported, errAgentEgressUnavailable, registerErr)
		}
		return nil, fmt.Errorf("%w: %w", errAgentEgressUnavailable, registerErr)
	}
	if renderErr != nil {
		undo()
		return nil, fmt.Errorf("install agent egress before boot: %w", renderErr)
	}
	return undo, nil
}

// agentEgressStartedLocked moves a booted VM's rule from starting onto the
// instance.
func (m *Manager) agentEgressStartedLocked(inst *Instance) {
	if m.agentEgress.cfg == nil {
		return
	}
	if r, ok := m.agentEgress.starting[inst.Lease.Instance]; ok {
		inst.agentEgressIP = r.AgentIP
		delete(m.agentEgress.starting, inst.Lease.Instance)
	}
}

// agentEgressRulesLocked are the rules of every live and booting agent VM,
// sorted by host address.
func (m *Manager) agentEgressRulesLocked() []netns.AgentEgressRule {
	if m.agentEgress.cfg == nil {
		return nil
	}
	var rules []netns.AgentEgressRule
	for _, inst := range m.live {
		if inst.agentEgressIP.IsValid() && inst.Lease.HostIP.Is4() {
			rules = append(rules, agentEgressRule(m.agentEgress.cfg, inst.Lease.HostIP, inst.agentEgressIP, inst.AccountID,
				agentEgressSession(inst.SandboxID, inst.Lease.Instance)))
		}
	}
	for id, r := range m.agentEgress.starting {
		if m.live[id] == nil {
			rules = append(rules, r)
		}
	}
	slices.SortFunc(rules, func(a, b netns.AgentEgressRule) int { return a.PerVMHostIP.Compare(b.PerVMHostIP) })
	return rules
}

// agentEgressRule is one agent VM's host rule. With the tunnel's IPv6 on it
// carries the VM's per-VM IPv6 host address and its mapped tunnel address
// whether or not this VM got IPv6, so IPv6 from that address can only ever
// take the tunnel (ADR-20261213134629 amendment 2026-12-18, G2).
func agentEgressRule(cfg *AgentEgressConfig, hostIP, agentIP netip.Addr, accountID, sandboxID string) netns.AgentEgressRule {
	r := netns.AgentEgressRule{PerVMHostIP: hostIP, AgentIP: agentIP, AccountID: accountID, SandboxID: sandboxID}
	if cfg != nil && cfg.IPv6 {
		r.PerVMHostIP6 = netns.TenantIPv6Addr(hostIP)
		r.AgentIP6 = agentproxy.MapIPv4(agentproxy.TunnelIPv6Prefix, agentIP)
	}
	return r
}

// agentEgressIPv6RouteRecheck is how long the agent table's IPv6 route is
// trusted before a wake reads it again.
const agentEgressIPv6RouteRecheck = 10 * time.Second

// agentEgressIPv6Ready is whether a session leaving through the agent
// tunnel gets IPv6 now: the tunnel carries it and the agent table holds an
// IPv6 default route (the agent_egress_client role's PostUp). Without the
// route a session keeps IPv4, and its IPv6 hits the unreachable rule.
func (m *Manager) agentEgressIPv6Ready(ctx context.Context) bool {
	cfg := m.agentEgress.cfg
	if cfg == nil || !cfg.IPv6 || m.captureRunner == nil {
		return false
	}
	s := &m.agentEgress
	s.ipv6Mu.Lock()
	defer s.ipv6Mu.Unlock()
	now := s.clock()
	if !s.ipv6RouteSeen.IsZero() && now.Sub(s.ipv6RouteSeen) < agentEgressIPv6RouteRecheck {
		return s.ipv6Route
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	raw, err := m.captureRunner.RunCapture(ctx, []string{"ip", "-6", "route", "show", "table", strconv.Itoa(cfg.Table)})
	ok := err == nil && hasDefaultRouteVia(string(raw), cfg.Iface)
	if !ok && (s.ipv6RouteSeen.IsZero() || s.ipv6Route) {
		m.log.Warn("fcvm: agent table has no IPv6 default route; sessions through the agent gateway get IPv4 only",
			"event", "agent_egress_ipv6_unavailable", "table", cfg.Table, "err", err)
	}
	s.ipv6Route, s.ipv6RouteSeen = ok, now
	return ok
}

// hasDefaultRouteVia reports whether `ip route show table N` output holds a
// default route out iface.
func hasDefaultRouteVia(out, iface string) bool {
	for line := range strings.SplitSeq(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == "default" && slices.Contains(fields, "dev") {
			i := slices.Index(fields, "dev")
			if i+1 < len(fields) && fields[i+1] == iface {
				return true
			}
		}
	}
	return false
}

// allocateLocked gives instance the lowest free address of the slice: not
// the network address, the node's own (the first host) or the broadcast.
func (s *agentEgressState) allocateLocked(instance string) (netip.Addr, bool) {
	for addr, owner := range s.addrs {
		if owner == instance {
			return addr, true
		}
	}
	slice := s.cfg.Slice
	last := lastAddr(slice)
	for a := slice.Addr().Next().Next(); a.IsValid() && a.Less(last); a = a.Next() {
		if _, held := s.addrs[a]; !held {
			s.addrs[a] = instance
			return a, true
		}
	}
	return netip.Addr{}, false
}

// releaseLocked frees instance's address. With a proxy, the address stays
// held, ownerless, until the proxy has forgotten it, so it never reaches the
// next VM while the old registration stands.
func (s *agentEgressState) releaseLocked(instance string) {
	for addr, owner := range s.addrs {
		if owner != instance {
			continue
		}
		delete(s.registered, addr)
		delete(s.dedicated, addr)
		if s.cfg == nil || s.cfg.Proxy == nil || s.unregister == nil {
			delete(s.addrs, addr)
			continue
		}
		s.addrs[addr] = ""
		go s.unregister(addr)
	}
}

// lastAddr is a v4 prefix's broadcast address.
func lastAddr(p netip.Prefix) netip.Addr {
	b := p.Masked().Addr().As4()
	v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
	v |= (uint32(1) << (32 - p.Bits())) - 1
	return netip.AddrFrom4([4]byte{byte(v >> 24), byte(v >> 16), byte(v >> 8), byte(v)})
}

// agentEgressHandshakeFresh checks the tunnel's latest handshake is younger
// than the bound: a tunnel that has not shaken hands cannot carry the VM.
func (m *Manager) agentEgressHandshakeFresh(ctx context.Context, cfg *AgentEgressConfig) error {
	if m.captureRunner == nil {
		return errors.New("agent egress requires a tunnel probe")
	}
	raw, err := m.captureRunner.RunCapture(ctx, []string{"wg", "show", cfg.Iface, "latest-handshakes"})
	if err != nil {
		return fmt.Errorf("read %s handshakes: %w", cfg.Iface, err)
	}
	latest, err := latestHandshake(string(raw))
	if err != nil {
		return fmt.Errorf("%s: %w", cfg.Iface, err)
	}
	if age := m.agentEgress.clock().Sub(latest); age > cfg.HandshakeMaxAge {
		return fmt.Errorf("%s last shook hands %s ago", cfg.Iface, age.Round(time.Second))
	}
	return nil
}

// latestHandshake is the newest handshake in `wg show <if>
// latest-handshakes` output: one "<public key>\t<unix seconds>" per peer.
func latestHandshake(out string) (time.Time, error) {
	var newest int64
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		sec, err := strconv.ParseInt(fields[1], 10, 64)
		if err == nil && sec > newest {
			newest = sec
		}
	}
	if newest == 0 {
		return time.Time{}, errors.New("no handshake yet")
	}
	return time.Unix(newest, 0), nil
}

// ensureAgentEgressRouting installs the two policy rules for marked traffic:
// look up the agent table, and if it has no route, drop rather than fall
// through to the tenant tunnel or the main table.
func (m *Manager) ensureAgentEgressRouting(ctx context.Context, bridge string, table int, ipv6 bool) error {
	if m.captureRunner == nil {
		return errors.New("agent egress routing requires a host rule probe")
	}
	if !ipv6 {
		return m.ensureAgentEgressRoutingFamily(ctx, "-4", bridge, table)
	}
	// The tunnel's IPv6 takes the same two rules (ADR-20261213134629
	// amendment 2026-12-18, G2).
	var err6 error
	done := make(chan struct{})
	go func() {
		defer close(done)
		err6 = m.ensureAgentEgressRoutingFamily(ctx, "-6", bridge, table)
	}()
	err4 := m.ensureAgentEgressRoutingFamily(ctx, "-4", bridge, table)
	<-done
	return errors.Join(err4, err6)
}

// ensureAgentEgressRoutingFamily installs the two rules in one family.
func (m *Manager) ensureAgentEgressRoutingFamily(ctx context.Context, family, bridge string, table int) error {
	raw, err := m.captureRunner.RunCapture(ctx, []string{"ip", family, "rule", "show"})
	if err != nil {
		return fmt.Errorf("inspect agent egress routing: %w", err)
	}
	mark := fmt.Sprintf("%#x/%#x", netns.AgentEgressRoutingMark, netns.AgentEgressRoutingMark)
	have := map[string]bool{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		values := map[string]string{}
		for i := 1; i+1 < len(fields); i += 2 {
			values[fields[i]] = fields[i+1]
		}
		if values["iif"] != bridge || values["fwmark"] != mark {
			continue
		}
		switch {
		case fields[0] == agentEgressLookupPriority+":" && values["lookup"] == strconv.Itoa(table):
			have["lookup"] = true
		case fields[0] == agentEgressUnreachablePriority+":" && slices.Contains(fields, "unreachable"):
			have["unreachable"] = true
		}
	}
	if !have["lookup"] {
		if err := m.run.Run(ctx, []string{"ip", family, "rule", "add", "priority", agentEgressLookupPriority,
			"iif", bridge, "fwmark", mark, "lookup", strconv.Itoa(table)}); err != nil {
			return fmt.Errorf("install agent egress routing: %w", err)
		}
	}
	if !have["unreachable"] {
		if err := m.run.Run(ctx, []string{"ip", family, "rule", "add", "priority", agentEgressUnreachablePriority,
			"iif", bridge, "fwmark", mark, "unreachable"}); err != nil {
			return fmt.Errorf("install agent egress fail-closed rule: %w", err)
		}
	}
	return nil
}
