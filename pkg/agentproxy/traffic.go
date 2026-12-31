package agentproxy

// adr: 20261228185458 §2 — the gateway counts each session's web traffic by
// minute, host and port, lists what it refused, and hands both to the node's
// vmmd in batches it keeps until they are acknowledged.

import (
	"cmp"
	"net/netip"
	"slices"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// The results of grouped traffic and the reasons of a refusal, as customers
// read them.
const (
	TrafficAllowed = "allowed"
	TrafficFailed  = "failed"

	TrafficRefusedPlatform        = "platform"
	TrafficRefusedNoHostname      = "no_hostname"
	TrafficRefusedConnectionLimit = "connection_limit"
	TrafficRefusedRequestRule     = "request_rule"
)

// trafficVerdict sorts a connection's outcome into a result, or a refusal's
// reason. An outcome that says nothing about the destination has neither.
func trafficVerdict(outcome string) (result, refused string) {
	switch outcome {
	case OutcomeAccepted:
		return TrafficAllowed, ""
	case OutcomeUpstream, OutcomeProxyRefused, OutcomeProxyUnreachable, OutcomeBrokerTLS:
		return TrafficFailed, ""
	case OutcomeBlocklist, OutcomeBadDestination:
		return "", TrafficRefusedPlatform
	case OutcomeNoSNI:
		return "", TrafficRefusedNoHostname
	case OutcomeCapVM, OutcomeCapAccountDomain, OutcomeCapDomainFleet:
		return "", TrafficRefusedConnectionLimit
	case OutcomeBrokerPlainHTTP:
		return "", TrafficRefusedRequestRule
	}
	return "", ""
}

// TrafficGroup is a session's connections to one host and port in one
// minute. Connections counts those opened in it; the bytes are those carried
// in it, whenever their connection opened. An empty Host gathers the hosts
// past api.SandboxTrafficHostsPerMinute.
type TrafficGroup struct {
	Minute time.Time `json:"minute"`
	Host   string    `json:"host"`
	Port   int       `json:"port"`
	// Protocol is empty for TCP, which is all the gateway carries.
	Protocol    string `json:"protocol,omitempty"`
	Result      string `json:"result"`
	Connections int64  `json:"connections"`
	BytesUp     int64  `json:"bytes_up"`
	BytesDown   int64  `json:"bytes_down"`
	// Addresses are up to api.SandboxTrafficAddressesMax of the host's
	// addresses the session dialed.
	Addresses []string `json:"addresses,omitempty"`
}

// TrafficRefusal is one connection the gateway refused.
type TrafficRefusal struct {
	At     time.Time `json:"at"`
	Host   string    `json:"host"`
	Port   int       `json:"port"`
	Reason string    `json:"reason"`
	// Protocol is empty for TCP, and for a lookup, which has no port.
	Protocol string `json:"protocol,omitempty"`
}

// TrafficBatch is what a session added since the last acknowledged batch.
// Seq acknowledges it on the next request; 0 is an empty batch.
type TrafficBatch struct {
	Seq      int64            `json:"seq"`
	Groups   []TrafficGroup   `json:"groups,omitempty"`
	Refusals []TrafficRefusal `json:"refusals,omitempty"`
	// RefusalsDropped counts refusals left out of Refusals.
	RefusalsDropped int64 `json:"refusals_dropped,omitempty"`
	// Resent: this batch was handed out before, and what came since waits
	// for its acknowledgement.
	Resent bool `json:"resent,omitempty"`
}

type trafficKey struct {
	minute int64
	host   string
	port   int
	result string
}

type trafficCount struct {
	connections, up, down int64
	addresses             []string
}

// AddTrafficAddress adds addr to a group's addresses, up to
// api.SandboxTrafficAddressesMax.
func AddTrafficAddress(addresses []string, addr netip.Addr) []string {
	if s := addr.Unmap().String(); addr.IsValid() && len(addresses) < api.SandboxTrafficAddressesMax && !slices.Contains(addresses, s) {
		return append(addresses, s)
	}
	return addresses
}

// trafficHost is host as the log keeps it. Code in the sandbox chose the
// name, so one that is not plain text becomes the address it dialed.
func trafficHost(host string, dst netip.AddrPort) string {
	return cmp.Or(api.SandboxTrafficHost(host), dst.Addr().Unmap().String())
}

// trafficSession is one session's uncollected traffic.
type trafficSession struct {
	sandboxID string
	collected time.Time
	groups    map[trafficKey]*trafficCount
	perMin    map[int64]int
	refusals  []TrafficRefusal
	dropped   int64
	conns     map[*TrafficConn]struct{}
	// unacked is the batch handed out last, resent until acknowledged.
	unacked *TrafficBatch
}

// Traffic counts the traffic of the sessions their nodes collect: from a
// session's first Collect until none came for the lifetime. A node that does
// not ask costs nothing. See NewTraffic.
type Traffic struct {
	now func() time.Time
	ttl time.Duration

	mu       sync.Mutex
	seq      int64
	sessions map[netip.Addr]*trafficSession
}

// NewTraffic follows a session for ttl after its last collection. Sequences
// start at the clock, so one from before a restart acknowledges nothing.
func NewTraffic(ttl time.Duration, now func() time.Time) *Traffic {
	if now == nil {
		now = time.Now
	}
	return &Traffic{now: now, ttl: ttl, seq: now().UnixMicro(), sessions: map[netip.Addr]*trafficSession{}}
}

// TrafficAckAll is the ack of a node's first request for a session.
const TrafficAckAll = -1

// TrafficConn is one open connection's running count.
type TrafficConn struct {
	host     string
	dst      netip.AddrPort
	up, down int64
	// counters reads the bytes carried so far; nil or false counts them
	// when the connection ends.
	counters func() (up, down int64, ok bool)
}

// sessionLocked is reg's session if its node collects it, else nil. An
// address may have passed to another session since.
func (t *Traffic) sessionLocked(reg Registration) *trafficSession {
	if s := t.sessions[reg.Addr]; s != nil && s.sandboxID == reg.SandboxID {
		return s
	}
	return nil
}

// addLocked adds to the group of host, dst's port and result in the current
// minute, or to that minute's empty host once it has too many.
func (t *Traffic) addLocked(s *trafficSession, host string, dst netip.AddrPort, result string, c trafficCount) {
	minute := t.now().Unix() / 60
	key := trafficKey{minute, host, int(dst.Port()), result}
	g := s.groups[key]
	if g == nil && s.perMin[minute] >= api.SandboxTrafficHostsPerMinute {
		key = trafficKey{minute: minute, result: result}
		g = s.groups[key]
	}
	if g == nil {
		g = &trafficCount{}
		s.groups[key] = g
		if key.host != "" {
			s.perMin[minute]++
		}
	}
	g.connections += c.connections
	g.up += c.up
	g.down += c.down
	if key.host != "" {
		g.addresses = AddTrafficAddress(g.addresses, dst.Addr())
	}
}

// Open counts a connection of reg to host at dst that was let out, and
// follows its bytes until Close. A nil Traffic counts nothing.
func (t *Traffic) Open(reg Registration, host string, dst netip.AddrPort, counters func() (up, down int64, ok bool)) *TrafficConn {
	if t == nil {
		return nil
	}
	c := &TrafficConn{host: trafficHost(host, dst), dst: dst, counters: counters}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessionLocked(reg)
	if s == nil {
		return nil
	}
	s.conns[c] = struct{}{}
	t.addLocked(s, c.host, dst, TrafficAllowed, trafficCount{connections: 1})
	return c
}

// Close ends c, whose connection carried up and down bytes in all.
func (t *Traffic) Close(reg Registration, c *TrafficConn, up, down int64) {
	if t == nil || c == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := t.sessionLocked(reg); s != nil {
		delete(s.conns, c)
		t.advanceLocked(s, c, up, down)
	}
}

// advanceLocked adds what c carried since it was last counted.
func (t *Traffic) advanceLocked(s *trafficSession, c *TrafficConn, up, down int64) {
	d := trafficCount{up: max(up-c.up, 0), down: max(down-c.down, 0)}
	c.up, c.down = max(up, c.up), max(down, c.down)
	if d.up+d.down > 0 {
		t.addLocked(s, c.host, c.dst, TrafficAllowed, d)
	}
}

// End records a connection that was not let out: a refusal, or a
// destination that could not be reached.
func (t *Traffic) End(reg Registration, host string, dst netip.AddrPort, outcome string) {
	result, refused := trafficVerdict(outcome)
	if t == nil || (result != TrafficFailed && refused == "") {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessionLocked(reg)
	switch {
	case s == nil:
	case refused == "":
		t.addLocked(s, trafficHost(host, dst), dst, result, trafficCount{connections: 1})
	case len(s.refusals) >= api.SandboxTrafficRefusalsMax:
		s.dropped++
	default:
		s.refusals = append(s.refusals, TrafficRefusal{At: t.now().UTC(), Host: api.SandboxTrafficHost(host), Port: int(dst.Port()), Reason: refused})
	}
}

// Collect answers reg's traffic: the batch handed out last again unless ack
// acknowledges it, else what came since. The first call starts the count.
// TrafficAckAll acknowledges any batch: a vmmd that restarted does not know
// its last one, which its predecessor had reported.
func (t *Traffic) Collect(reg Registration, ack int64) TrafficBatch {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessionLocked(reg)
	if s == nil {
		s = &trafficSession{sandboxID: reg.SandboxID, groups: map[trafficKey]*trafficCount{}, perMin: map[int64]int{}, conns: map[*TrafficConn]struct{}{}}
		t.sessions[reg.Addr] = s
	}
	s.collected = t.now()
	if s.unacked != nil && ack >= 0 && s.unacked.Seq != ack {
		b := *s.unacked
		b.Resent = true
		return b
	}
	s.unacked = nil
	for c := range s.conns {
		if c.counters == nil {
			continue
		}
		if up, down, ok := c.counters(); ok {
			t.advanceLocked(s, c, up, down)
		}
	}
	if len(s.groups) == 0 && len(s.refusals) == 0 && s.dropped == 0 {
		return TrafficBatch{}
	}
	b := TrafficBatch{Groups: make([]TrafficGroup, 0, len(s.groups)), Refusals: s.refusals, RefusalsDropped: s.dropped}
	for k, g := range s.groups {
		b.Groups = append(b.Groups, TrafficGroup{Minute: time.Unix(k.minute*60, 0).UTC(), Host: k.host, Port: k.port, Result: k.result,
			Connections: g.connections, BytesUp: g.up, BytesDown: g.down, Addresses: g.addresses})
	}
	slices.SortFunc(b.Groups, func(a, b TrafficGroup) int {
		return cmp.Or(a.Minute.Compare(b.Minute), cmp.Compare(a.Host, b.Host), cmp.Compare(a.Port, b.Port), cmp.Compare(a.Result, b.Result))
	})
	t.seq++
	b.Seq = t.seq
	s.unacked, s.groups, s.perMin, s.refusals, s.dropped = &b, map[trafficKey]*trafficCount{}, map[int64]int{}, nil, 0
	return b
}

// Sweep drops the sessions no node collected for the lifetime.
func (t *Traffic) Sweep() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for addr, s := range t.sessions {
		if t.now().Sub(s.collected) >= t.ttl {
			delete(t.sessions, addr)
		}
	}
}
