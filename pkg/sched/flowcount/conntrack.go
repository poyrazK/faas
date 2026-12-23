package flowcount

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"net"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// Runner is the local exec surface. pkg/wire.ExecRunner satisfies it
// structurally; tests provide a fake.
type Runner interface {
	Output(ctx context.Context, argv []string) ([]byte, error)
}

// DefaultTTL matches schedd's reaper tick (pkg/sched/loop.go: reaperT = 10 s).
// The reader never refreshes more often than this — every Warm within the TTL
// of the previous one is a no-op against the runner.
const DefaultTTL = 10 * time.Second

// DefaultBinPath is the Ubuntu 24.04 location of conntrack from the
// conntrack-tools package. Override via the WithBinPath option.
const DefaultBinPath = "/usr/sbin/conntrack"

// ErrUnavailable reports that the conntrack binary is not installed, as on a
// split-box control plane that hosts no VMs and reaps on compute-side
// telemetry. Warm still poisons the cache, so Open and Snapshot fail open.
var ErrUnavailable = errors.New("flowcount: conntrack binary unavailable")

// DefaultMaxIdle bounds how long an established flow with no traffic still
// counts as open (ADR-20261107122928 amendment 11). conntrack keeps an idle
// established entry for nf_conntrack_tcp_timeout_established (five days by
// default), so a peer that completes a handshake and goes silent would
// otherwise hold an instance running, and billed, for days.
const DefaultMaxIdle = 10 * time.Minute

// establishedTimeoutPath holds the kernel's idle lifetime of an established
// conntrack entry; each packet resets the entry's timer to it.
const establishedTimeoutPath = "/proc/sys/net/netfilter/nf_conntrack_tcp_timeout_established"

// defaultEstablishedTimeout is the kernel default for establishedTimeoutPath.
const defaultEstablishedTimeout = 432000 * time.Second

// DefaultMaxSummaries bounds the number of endpoint summaries retained for
// each instance. The conntrack table itself may be large and untrusted input
// must not turn a telemetry snapshot into an unbounded allocation.
const DefaultMaxSummaries = 32

// FlowSummary is a bounded aggregate of conntrack entries observed for one
// instance. Count is the number of original-direction entries represented by
// the summary; reply-direction tuples are deliberately not counted again.
//
// This is an endpoint-level snapshot, not packet accounting. It intentionally
// leaves byte counts and latency to a later eBPF-backed adapter.
type FlowSummary struct {
	InstanceID string
	Protocol   string
	RemoteIP   string
	RemotePort uint16
	State      string
	Direction  string
	Count      int64
}

// Snapshotter is the optional flow-detail surface alongside FlowCounter.
// Implementations return a defensive copy so callers can enrich telemetry
// without coupling it to the reader's cache.
type Snapshotter interface {
	Snapshot(context.Context, string) ([]FlowSummary, error)
}

// InboundCounter is the optional direction split alongside FlowCounter:
// OpenInbound counts only the flows a peer opened toward the instance
// (original-direction destination is the instance), one per flow. Flows the
// guest opened itself are left out. Same fail-open contract as Open.
type InboundCounter interface {
	OpenInbound(context.Context, string) (int64, error)
}

// Option configures a Reader at construction time.
type Option func(*Reader)

// WithBinPath overrides the conntrack binary path. Useful for tests and for
// non-standard paths on custom images.
func WithBinPath(p string) Option {
	return func(r *Reader) { r.binPath = p }
}

// WithClock replaces time.Now for the cache TTL (tests).
func WithClock(now func() time.Time) Option {
	return func(r *Reader) {
		if now != nil {
			r.now = now
		}
	}
}

// WithTTL overrides the cache lifetime. Tests use a tiny value to exercise
// the refresh path without sleeping.
func WithTTL(d time.Duration) Option {
	return func(r *Reader) { r.ttl = d }
}

// WithMaxSummaries limits the number of distinct endpoint summaries retained
// per instance. Values less than one restore DefaultMaxSummaries.
func WithMaxSummaries(max int) Option {
	return func(r *Reader) {
		if max > 0 {
			r.maxSummaries = max
		}
	}
}

// WithMaxIdle overrides DefaultMaxIdle. Values less than one restore it.
func WithMaxIdle(d time.Duration) Option {
	return func(r *Reader) {
		if d > 0 {
			r.maxIdle = d
		}
	}
}

// WithEstablishedTimeout sets the kernel's established-entry timeout instead
// of reading it from /proc (tests, or hosts that hide /proc/sys).
func WithEstablishedTimeout(d time.Duration) Option {
	return func(r *Reader) {
		if d > 0 {
			r.establishedTimeout = d
		}
	}
}

// Reader is the production pkg/sched.FlowCounter. It shells out to conntrack
// on Warm (at most once per TTL) and serves Open calls from the parsed cache.
//
// Concurrency: all methods are safe for concurrent use. schedd's runReaper
// calls Open once per instance sequentially, but the mutex guards against
// future parallel reapers or external probes.
//
// Cache layout: counts is keyed by instance.ID. hostIndex is the reverse
// lookup the parser uses — both are rebuilt on every successful Warm so a
// re-used IP slot (park → wake, see pkg/fcvm/alloc.go) can't leak flows
// from the previous owner. The cache-fresh branch rebuilds both anyway;
// the cost of re-parsing the cached `out` would just trade complexity for
// nothing at our scale.
type Reader struct {
	runner       Runner
	binPath      string
	ttl          time.Duration
	maxSummaries int
	// maxIdle and establishedTimeout drop established flows that have
	// carried no packet for maxIdle: an entry's remaining timeout is
	// establishedTimeout minus its idle time.
	maxIdle            time.Duration
	establishedTimeout time.Duration

	mu        sync.Mutex
	hostIndex map[string]string        // IP -> instance.ID, rebuilt on each Warm
	counts    map[string]int64         // instance.ID -> open-flow count
	inbound   map[string]int64         // instance.ID -> flows a peer opened toward it
	summaries map[string][]FlowSummary // instance.ID -> bounded endpoint summaries
	cacheAt   time.Time                // when the cache was last successfully filled
	cachedOut []byte                   // last successful conntrack output, reused on cache-fresh Warm
	failed    bool                     // latch: true after a failed Warm, cleared on next successful Warm
	now       func() time.Time         // clock; time.Now unless WithClock
	readGen   uint64                   // bumped by every stored conntrack read
}

// NewReader constructs a Reader with sensible defaults (DefaultBinPath,
// DefaultTTL). runner is typically wire.ExecRunner{}.
func NewReader(runner Runner, opts ...Option) *Reader {
	if runner == nil {
		panic("flowcount: nil runner")
	}
	r := &Reader{
		runner:       runner,
		binPath:      DefaultBinPath,
		ttl:          DefaultTTL,
		maxSummaries: DefaultMaxSummaries,
		maxIdle:      DefaultMaxIdle,
		now:          time.Now,
	}
	for _, opt := range opts {
		opt(r)
	}
	if r.establishedTimeout <= 0 {
		r.establishedTimeout = readEstablishedTimeout()
	}
	return r
}

// Warm records the current set of live instances and refreshes the cache if
// the previous Warm is older than TTL (or has never been called). schedd's
// runReaper calls this once per tick before iterating.
//
// On exec / parse / ctx error, the cache is left untouched, the failure latch
// is set, and the error is returned. Open will return (0, err) until the next
// successful Warm. This is the fail-open contract pinned by
// TestRunReaperFlowCounterErrorFailsOpen.
//
// Race window: WAKING instances appear in the warm list before vmmd's
// SetInstanceRuntime lands host_ip in PG (see pkg/state/pgstore.go's
// SetInstanceRuntime and the engine boot path that precedes the RUNNING
// transition). Such instances have an empty HostIP and are silently
// skipped by buildHostIndex; their flows are counted on the next tick
// after the veth is up. Worst case: one tick (~10 s) of stale
// LastRequest-only reaping for a freshly-waking instance.
func (r *Reader) Warm(ctx context.Context, instances []state.Instance) error {
	// With no live instances there is nothing to attribute. Clear prior state
	// so a later wake takes a fresh snapshot, and avoid invoking conntrack at
	// all while a scale-to-zero host is idle.
	if len(instances) == 0 {
		r.mu.Lock()
		r.hostIndex = map[string]string{}
		r.counts = map[string]int64{}
		r.inbound = map[string]int64{}
		r.summaries = map[string][]FlowSummary{}
		r.cacheAt = time.Time{}
		r.cachedOut = nil
		r.failed = false
		r.mu.Unlock()
		return nil
	}
	hostIndex := buildHostIndex(instances)
	r.mu.Lock()
	cacheFresh := !r.failed && !r.cacheAt.IsZero() && r.now().Sub(r.cacheAt) < r.ttl
	if cacheFresh && r.cachedOut != nil && maps.Equal(hostIndex, r.hostIndex) {
		// Same conntrack read, same warm list: the parsed counts are
		// already these. vmmd's capacity publisher warms every second,
		// and a public entry node's table can be large, so re-parsing
		// only when the table or the instances change matters.
		r.mu.Unlock()
		return nil
	}
	var out []byte
	reused := false
	gen := r.readGen
	if cacheFresh && r.cachedOut != nil {
		reused = true
		// Cache is fresh: re-parse the cached conntrack output against the
		// new warm list. This is the load-bearing bit — re-using `out` but
		// recomputing counts means a re-used IP slot (pkg/fcvm/alloc.go
		// recycles 10.100.x.y on park→wake) can't leak flows from the
		// previous instance to a freshly-keyed new one.
		out = r.cachedOut
	}
	r.mu.Unlock()

	if out == nil {
		// Cache miss or expired: shell out and parse. Done outside the lock
		// so a slow conntrack call doesn't block other Readers — a single
		// reader is the only production user, so contention is theoretical.
		var err error
		// No -n: in conntrack(8) -n is --src-nat, a filter that keeps only
		// SNATed flows (guest → internet), so inbound flows were never
		// seen. --state ESTABLISHED leaves out handshakes, SYN-flood
		// entries and closing flows in conntrack itself, so a public
		// entry node's large table never reaches this process.
		out, err = r.runner.Output(ctx, []string{r.binPath, "-L", "-p", "tcp", "--state", "ESTABLISHED"})
		if err != nil {
			r.mu.Lock()
			r.failed = true
			r.mu.Unlock()
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
				return fmt.Errorf("%w: %w", ErrUnavailable, err)
			}
			return fmt.Errorf("flowcount: conntrack: %w", err)
		}
		out = dropIdleFlows(out, r.establishedTimeout, r.maxIdle)
	}

	counts := parseConntrack(out, hostIndex)
	inbound := parseInboundFlows(out, hostIndex)
	summaries := parseFlowSummaries(out, hostIndex, r.maxSummaries)

	r.mu.Lock()
	if reused && r.readGen != gen {
		// A concurrent Warm stored a fresher read while this one re-parsed
		// the old output; keep the fresher state.
		r.mu.Unlock()
		return nil
	}
	r.hostIndex = hostIndex
	r.counts = counts
	r.inbound = inbound
	r.summaries = summaries
	// cacheAt is when the conntrack table was read, not when it was last
	// re-parsed. Refreshing it on a cache hit kept the snapshot fresh forever
	// for any caller that warms more often than the TTL: vmmd's capacity
	// publisher warms every second, so one conntrack read served a vmmd's
	// whole lifetime and stale flows kept idle instances from parking until
	// vmmd restarted (metering review 2026-11-23).
	if !reused {
		r.cacheAt = r.now()
		r.readGen++
	}
	r.cachedOut = out
	r.failed = false
	r.mu.Unlock()
	return nil
}

// Open returns the cached open-flow count for instanceID. See package doc for
// the fail-open contract.
func (r *Reader) Open(_ context.Context, instanceID string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failed {
		return 0, fmt.Errorf("flowcount: cache poisoned by prior Warm failure (fail-open)")
	}
	if r.counts == nil {
		// Warm hasn't run yet (or hasn't succeeded). Returning 0 + nil here
		// matches the "instance with no flows" semantic — the reaper still
		// applies LastRequest-only reaping, which is the safe default.
		return 0, nil
	}
	return r.counts[instanceID], nil
}

// OpenInbound returns the cached count of flows a peer opened toward
// instanceID. It shares Open's fail-open latch: after a failed Warm it
// returns an error rather than a stale zero.
func (r *Reader) OpenInbound(_ context.Context, instanceID string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failed {
		return 0, fmt.Errorf("flowcount: cache poisoned by prior Warm failure (fail-open)")
	}
	value, ok := r.inbound[instanceID]
	if !ok {
		// Not in the last read (never warmed, or warmed out): unknown, so
		// the caller keeps the total rather than trusting a zero.
		return 0, fmt.Errorf("flowcount: instance %s not in the last conntrack read", instanceID)
	}
	return value, nil
}

// Snapshot returns the bounded endpoint summary for instanceID. It shares
// Warm's fail-open latch with Open so a caller never mistakes stale detail for
// a fresh snapshot after a conntrack failure.
func (r *Reader) Snapshot(_ context.Context, instanceID string) ([]FlowSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failed {
		return nil, fmt.Errorf("flowcount: cache poisoned by prior Warm failure (fail-open)")
	}
	return append([]FlowSummary(nil), r.summaries[instanceID]...), nil
}

// buildHostIndex maps the per-instance host-side IP (10.100.x.y, see
// pkg/fcvm/alloc.go) to the instance ID. Instances with empty HostIP are
// skipped — they haven't been assigned a veth yet (WAKING / COLD_BOOTING
// states, or the SetInstanceRuntime call hasn't landed).
//
// If two instances somehow share an IP, the last one wins. The §6.2-5
// invariant (alloc_property_test.go) makes that impossible in production; the
// silent overwrite here is the safest behavior in a degraded test world.
func buildHostIndex(instances []state.Instance) map[string]string {
	idx := make(map[string]string, len(instances))
	for _, ins := range instances {
		if ins.HostIP == "" {
			continue
		}
		idx[ins.HostIP] = ins.ID
	}
	return idx
}

// parseConntrack walks the conntrack -L output and counts, per instance, the
// number of flows whose src= or dst= matches an IP in hostIndex. Bidirectional:
// a flow initiated by the instance (src match) and a flow initiated by a peer
// (dst match) both increment.
//
// Empty hostIndex → empty result. Empty input → empty result.
//
// The parser is intentionally tolerant of unknown lines (extra fields, locale
// variations, [ASSURED] markers) — anything that doesn't parse cleanly as a
// conntrack -L line is skipped, not failed. The contract is "best-effort
// count"; an unparseable line is not an error.
//
// conntrack -L -p tcp emits one line per flow, e.g.:
//
//	tcp      6 431999 ESTABLISHED src=10.100.0.5 dst=93.184.216.34 sport=42301 dport=443 [ASSURED] src=93.184.216.34 dst=10.100.0.5 sport=443 dport=42301
//
// Each line carries an original-direction tuple (src=/dst= before [ASSURED])
// and a reply-direction tuple (src=/dst= after). A connection is one flow
// that occupies both directions, so each matching IP increments once per
// tuple per line — an instance's outgoing flow matches as src in the
// original tuple and dst in the reply tuple (count +2 per flow).
//
// Only open flows count (openFlow): closed flows, unfinished handshakes and
// unanswered probes are skipped. A half-closed WebSocket or a slow TLS
// handshake (TCP already established) is the exact case where we want the
// instance to stay alive.
func parseConntrack(data []byte, hostIndex map[string]string) map[string]int64 {
	counts := make(map[string]int64, len(hostIndex))
	if len(hostIndex) == 0 || len(data) == 0 {
		return counts
	}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if len(line) == 0 || !openFlow(line) {
			continue
		}
		for _, addr := range extractAllAddrs(line, "src=") {
			if id, ok := hostIndex[addr]; ok {
				counts[id]++
			}
		}
		for _, addr := range extractAllAddrs(line, "dst=") {
			if id, ok := hostIndex[addr]; ok {
				counts[id]++
			}
		}
	}
	return counts
}

// parseInboundFlows counts, per instance, the flows whose original-direction
// destination is the instance: a peer (the bridge, another app, a client of
// an exposed port) opened them. Unlike parseConntrack it counts each flow
// once and ignores flows the guest opened, so an instance whose only open
// flows are its own outbound connections counts zero.
func parseInboundFlows(data []byte, hostIndex map[string]string) map[string]int64 {
	// Every warmed instance gets an entry, so OpenInbound can tell a real
	// zero from an instance this read never saw.
	counts := make(map[string]int64, len(hostIndex))
	for _, id := range hostIndex {
		counts[id] = 0
	}
	if len(hostIndex) == 0 || len(data) == 0 {
		return counts
	}
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if !openFlow(line) {
			continue
		}
		flow, ok := parseOriginalTuple(line)
		if !ok {
			continue
		}
		if id, ok := hostIndex[flow.dst]; ok {
			counts[id]++
			continue
		}
		// A peer that reached the instance through a NAT in the host
		// namespace (a published port, another app via the node address)
		// leaves the instance only in the reply tuple: the reply's source
		// is the instance and the flow was not the instance's own.
		srcs := extractAllAddrs(line, "src=")
		if len(srcs) < 2 {
			continue
		}
		replyID, ok := hostIndex[srcs[1]]
		if !ok {
			continue
		}
		if origID, own := hostIndex[flow.src]; own && origID == replyID {
			continue
		}
		counts[replyID]++
	}
	return counts
}

type flowSummaryKey struct {
	protocol   string
	remoteIP   string
	remotePort uint16
	state      string
	direction  string
}

// parseFlowSummaries keeps at most maxPerInstance distinct keys per instance.
// Like the counts it lists only open flows (openFlow), so a summary explains
// exactly what keeps an instance running. It only inspects the original-direction tuple before conntrack's reply
// marker, so a bidirectional flow produces one outbound or inbound summary,
// not two mirrored entries.
func parseFlowSummaries(data []byte, hostIndex map[string]string, maxPerInstance int) map[string][]FlowSummary {
	result := make(map[string][]FlowSummary, len(hostIndex))
	if len(hostIndex) == 0 || len(data) == 0 || maxPerInstance <= 0 {
		return result
	}

	buckets := make(map[string]map[flowSummaryKey]int64, len(hostIndex))
	for _, line := range bytes.Split(data, []byte{'\n'}) {
		if !openFlow(line) {
			continue
		}
		flow, ok := parseOriginalTuple(line)
		if !ok {
			continue
		}

		candidates := []struct {
			localIP    string
			remoteIP   string
			remotePort uint16
			direction  string
		}{
			{localIP: flow.src, remoteIP: flow.dst, remotePort: flow.dport, direction: "outbound"},
			{localIP: flow.dst, remoteIP: flow.src, remotePort: flow.sport, direction: "inbound"},
		}
		for _, candidate := range candidates {
			instanceID, known := hostIndex[candidate.localIP]
			if !known {
				continue
			}
			key := flowSummaryKey{
				protocol:   flow.protocol,
				remoteIP:   candidate.remoteIP,
				remotePort: candidate.remotePort,
				state:      flow.state,
				direction:  candidate.direction,
			}
			bucket := buckets[instanceID]
			if bucket == nil {
				bucket = make(map[flowSummaryKey]int64, maxPerInstance)
				buckets[instanceID] = bucket
			}
			if _, exists := bucket[key]; !exists && len(bucket) >= maxPerInstance {
				continue
			}
			bucket[key]++
		}
	}

	for instanceID, bucket := range buckets {
		rows := make([]FlowSummary, 0, len(bucket))
		for key, count := range bucket {
			rows = append(rows, FlowSummary{
				InstanceID: instanceID,
				Protocol:   key.protocol,
				RemoteIP:   key.remoteIP,
				RemotePort: key.remotePort,
				State:      key.state,
				Direction:  key.direction,
				Count:      count,
			})
		}
		sort.Slice(rows, func(i, j int) bool {
			if rows[i].RemoteIP != rows[j].RemoteIP {
				return rows[i].RemoteIP < rows[j].RemoteIP
			}
			if rows[i].RemotePort != rows[j].RemotePort {
				return rows[i].RemotePort < rows[j].RemotePort
			}
			if rows[i].Direction != rows[j].Direction {
				return rows[i].Direction < rows[j].Direction
			}
			if rows[i].Protocol != rows[j].Protocol {
				return rows[i].Protocol < rows[j].Protocol
			}
			return rows[i].State < rows[j].State
		})
		result[instanceID] = rows
	}
	return result
}

type originalTuple struct {
	protocol string
	state    string
	src      string
	dst      string
	sport    uint16
	dport    uint16
}

func parseOriginalTuple(line []byte) (originalTuple, bool) {
	var tuple originalTuple
	if marker := bytes.IndexByte(line, '['); marker >= 0 {
		line = line[:marker]
	}
	fields := strings.Fields(string(line))
	if len(fields) < 4 {
		return tuple, false
	}
	tuple.protocol = fields[0]
	tuple.state = fields[3]
	var haveSrc, haveDst, haveSport, haveDport bool
	for _, field := range fields[4:] {
		switch {
		case strings.HasPrefix(field, "src=") && !haveSrc:
			tuple.src, haveSrc = strings.TrimPrefix(field, "src="), true
		case strings.HasPrefix(field, "dst=") && !haveDst:
			tuple.dst, haveDst = strings.TrimPrefix(field, "dst="), true
		case strings.HasPrefix(field, "sport=") && !haveSport:
			tuple.sport, haveSport = parsePort(strings.TrimPrefix(field, "sport="))
		case strings.HasPrefix(field, "dport=") && !haveDport:
			tuple.dport, haveDport = parsePort(strings.TrimPrefix(field, "dport="))
		}
	}
	if !haveSrc || !haveDst || !haveSport || !haveDport || net.ParseIP(tuple.src) == nil || net.ParseIP(tuple.dst) == nil {
		return originalTuple{}, false
	}
	return tuple, true
}

// openFlow reports whether a conntrack -L line is a connection that is open
// right now, so it can keep an instance awake. It skips, without parsing
// the tuples or allocating:
//   - fully closed flows (TIME_WAIT, CLOSE): conntrack keeps them up to
//     120 s after the last byte, and counting them would hold an instance
//     that long after every request;
//   - handshakes that have not completed (SYN_SENT, SYN_RECV) and flows the
//     other side never answered ([UNREPLIED]): a port scan or a SYN flood
//     against a published port leaves one per probe, and a public entry
//     node's table can hold a million of them (ADR-20261103163954 §4).
//
// Established and half-closed flows (CLOSE_WAIT, FIN_WAIT, LAST_ACK) count:
// a half-closed WebSocket is exactly the case G7 keeps alive.
func openFlow(line []byte) bool {
	switch string(stateField(line)) {
	case "", "TIME_WAIT", "CLOSE", "SYN_SENT", "SYN_RECV":
		return false
	}
	return !bytes.Contains(line, []byte("[UNREPLIED]"))
}

// stateField returns the fourth whitespace-separated field of line (the TCP
// state in "tcp 6 431999 ESTABLISHED src=…"), or nil.
func stateField(line []byte) []byte { return nthField(line, 3) }

// nthField returns the n-th (0-based) whitespace-separated field of line
// without allocating, or nil.
func nthField(line []byte, n int) []byte {
	field := 0
	i := 0
	for i < len(line) {
		for i < len(line) && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		start := i
		for i < len(line) && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		if start == i {
			return nil
		}
		if field == n {
			return line[start:i]
		}
		field++
	}
	return nil
}

// dropIdleFlows removes established flows that have carried no packet for
// maxIdle. The third field of a conntrack line is the entry's remaining
// timeout in seconds; every packet resets it to establishedTimeout, so the
// flow has been idle for establishedTimeout minus that. Lines it cannot
// read are kept (the parsers decide), and with an established timeout no
// longer than maxIdle nothing can be told apart, so nothing is dropped.
func dropIdleFlows(out []byte, establishedTimeout, maxIdle time.Duration) []byte {
	if maxIdle <= 0 || establishedTimeout <= maxIdle || len(out) == 0 {
		return out
	}
	minRemaining := int64((establishedTimeout - maxIdle) / time.Second)
	kept := make([]byte, 0, len(out))
	for _, line := range bytes.Split(out, []byte{'\n'}) {
		if len(line) == 0 {
			continue
		}
		if string(stateField(line)) == "ESTABLISHED" {
			if remaining, err := strconv.ParseInt(string(nthField(line, 2)), 10, 64); err == nil && remaining <= minRemaining {
				continue
			}
		}
		kept = append(kept, line...)
		kept = append(kept, '\n')
	}
	return kept
}

// readEstablishedTimeout reads the kernel's established-entry timeout,
// falling back to the kernel default when /proc is not readable.
func readEstablishedTimeout() time.Duration {
	raw, err := os.ReadFile(establishedTimeoutPath)
	if err != nil {
		return defaultEstablishedTimeout
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
	if err != nil || seconds <= 0 {
		return defaultEstablishedTimeout
	}
	return time.Duration(seconds) * time.Second
}

func parsePort(value string) (uint16, bool) {
	parsed, err := strconv.ParseUint(value, 10, 16)
	if err != nil {
		return 0, false
	}
	return uint16(parsed), true
}

// extractAllAddrs returns every value following the marker (e.g. "src=") on
// the line, bounded by the next whitespace or '[' (conntrack's [ASSURED] /
// [UNREPLIED] annotation). The reply-direction tuple after [ASSURED] is
// matched here too, so a single flow increments the matching instance twice
// (once per direction).
func extractAllAddrs(line []byte, marker string) []string {
	var out []string
	rest := line
	for {
		i := bytes.Index(rest, []byte(marker))
		if i < 0 {
			return out
		}
		rest = rest[i+len(marker):]
		end := len(rest)
		for j, b := range rest {
			if b == ' ' || b == '\t' || b == '[' {
				end = j
				break
			}
		}
		out = append(out, string(rest[:end]))
		// Advance past the value so the next search starts at the next marker.
		if end < len(rest) {
			rest = rest[end:]
		} else {
			return out
		}
	}
}
