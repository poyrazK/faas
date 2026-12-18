// Tests for the conntrack-backed flow counter. The parser is exercised
// directly against canned conntrack -L output (the part most likely to break
// on Ubuntu updates); the Reader is exercised end-to-end with a fakeRunner so
// we can pin TTL behavior, fail-open semantics, and the warm-list reindex
// without shelling out.

package flowcount

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/wire"
)

// fakeRunner returns canned conntrack output (or an error) and records how
// many times it was invoked. Used by the Reader tests below.
type fakeRunner struct {
	out      []byte
	err      error
	calls    atomic.Int32
	lastArgs atomic.Pointer[[]string]
}

func (f *fakeRunner) Output(_ context.Context, args []string) ([]byte, error) {
	f.calls.Add(1)
	f.lastArgs.Store(&args)
	return f.out, f.err
}

// cannedConntrack is a realistic conntrack -L -p tcp snippet with one
// flow per (src,dst) combination the tests need.
const cannedConntrack = `tcp      6 431999 ESTABLISHED src=10.100.0.5 dst=93.184.216.34 sport=42301 dport=443 [ASSURED] src=93.184.216.34 dst=10.100.0.5 sport=443 dport=42301
tcp      6 120 TIME_WAIT src=10.100.0.5 dst=93.184.216.34 sport=42302 dport=80 [ASSURED] src=93.184.216.34 dst=10.100.0.5 sport=80 dport=42302
tcp      6 431999 ESTABLISHED src=10.100.0.7 dst=8.8.8.8 sport=51234 dport=53 src=8.8.8.8 dst=10.100.0.7 sport=53 dport=51234
tcp      6 431999 ESTABLISHED src=10.100.0.5 dst=10.100.0.6 sport=6000 dport=7000 src=10.100.0.6 dst=10.100.0.5 sport=7000 dport=6000
`

// makeInstances builds a warm list with the given IP -> ID pairs. Empty IPs
// are skipped (the production path skips WAKING instances without a veth).
func makeInstances(pairs ...[2]string) []state.Instance {
	out := make([]state.Instance, 0, len(pairs))
	for _, p := range pairs {
		ip, id := p[0], p[1]
		if ip == "" {
			continue
		}
		out = append(out, state.Instance{ID: id, HostIP: ip})
	}
	return out
}

func TestParseConntrack_CountsBidirectionalFlows(t *testing.T) {
	// Canned output has four lines. The parser finds every src= and dst=
	// token per line (including the reply-direction tuple after [ASSURED])
	// and increments for each one that matches a known host.
	//
	//   Line 1: ESTABLISHED, 10.100.0.5 <-> 93.184.216.34 — inst-A matches
	//           twice (src= + dst=) = +2
	//   Line 2: TIME_WAIT, same pair — fully closed, skipped
	//   Line 3: ESTABLISHED, 10.100.0.7 <-> 8.8.8.8 — inst-B +2
	//   Line 4: ESTABLISHED, 10.100.0.5 <-> 10.100.0.6 — inst-A +2, inst-C +2
	//
	// Expected: inst-A=4, inst-B=2, inst-C=2.
	idx := map[string]string{
		"10.100.0.5": "inst-A",
		"10.100.0.7": "inst-B",
		"10.100.0.6": "inst-C",
	}
	counts := parseConntrack([]byte(cannedConntrack), idx)
	want := map[string]int64{
		"inst-A": 4,
		"inst-B": 2,
		"inst-C": 2,
	}
	for id, w := range want {
		if got := counts[id]; got != w {
			t.Errorf("counts[%q] = %d, want %d", id, got, w)
		}
	}
	if len(counts) != len(want) {
		t.Errorf("unexpected extra entries: %v", counts)
	}
}

// ADR-20261107122928 amendment 10: only flows a peer opened toward an
// instance count as inbound, once per flow. In the canned output inst-A and
// inst-B only dial out; line 4 is inst-A dialing inst-C, inbound for inst-C.
func TestParseInboundFlows_CountsOnlyPeerOpenedFlows(t *testing.T) {
	idx := map[string]string{
		"10.100.0.5": "inst-A",
		"10.100.0.7": "inst-B",
		"10.100.0.6": "inst-C",
	}
	counts := parseInboundFlows([]byte(cannedConntrack), idx)
	if counts["inst-A"] != 0 || counts["inst-B"] != 0 || counts["inst-C"] != 1 || len(counts) != 3 {
		t.Fatalf("inbound counts = %v, want inst-A=0 inst-B=0 inst-C=1", counts)
	}
	// A client reaching inst-B through a host DNAT (node 203.0.113.5:8080 ->
	// 10.100.0.7:3000) leaves inst-B only in the reply tuple; inst-A's own
	// SNATed outbound flow (reply dst is the node) is not inbound.
	nat := `tcp      6 300 ESTABLISHED src=198.51.100.9 dst=203.0.113.5 sport=50000 dport=8080 [ASSURED] src=10.100.0.7 dst=198.51.100.9 sport=3000 dport=50000
tcp      6 300 ESTABLISHED src=10.100.0.5 dst=140.82.112.3 sport=40000 dport=443 [ASSURED] src=140.82.112.3 dst=203.0.113.5 sport=443 dport=40000
`
	if got := parseInboundFlows([]byte(nat), idx); got["inst-A"] != 0 || got["inst-B"] != 1 || got["inst-C"] != 0 {
		t.Fatalf("NAT inbound counts = %v, want only inst-B=1", got)
	}
	if got := parseInboundFlows(nil, idx); len(got) != 3 || got["inst-A"] != 0 {
		t.Fatalf("empty input counts = %v, want a zero per warmed instance", got)
	}
}

func TestReader_OpenInboundSplitsDirection(t *testing.T) {
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner, WithTTL(time.Hour))
	insts := makeInstances(
		[2]string{"10.100.0.5", "inst-A"},
		[2]string{"10.100.0.6", "inst-C"},
	)
	if _, err := r.OpenInbound(context.Background(), "inst-A"); err == nil {
		t.Fatal("OpenInbound before Warm: want an unknown error, not a zero")
	}
	if err := r.Warm(context.Background(), insts); err != nil {
		t.Fatalf("Warm: %v", err)
	}
	if got, _ := r.Open(context.Background(), "inst-A"); got != 4 {
		t.Fatalf("inst-A total = %d, want 4", got)
	}
	if got, err := r.OpenInbound(context.Background(), "inst-A"); err != nil || got != 0 {
		t.Fatalf("inst-A inbound = %d, %v; want 0 (outbound only)", got, err)
	}
	if got, err := r.OpenInbound(context.Background(), "inst-C"); err != nil || got != 1 {
		t.Fatalf("inst-C inbound = %d, %v; want 1", got, err)
	}
	if _, err := r.OpenInbound(context.Background(), "never-warmed"); err == nil {
		t.Fatal("OpenInbound for an instance outside the read: want an unknown error")
	}

	runner.err = errors.New("boom")
	failing := NewReader(runner)
	_ = failing.Warm(context.Background(), insts)
	if _, err := failing.OpenInbound(context.Background(), "inst-C"); err == nil {
		t.Fatal("OpenInbound after a failed Warm returned no error; want fail-open error")
	}
}

func TestParseConntrack_EmptyInputs(t *testing.T) {
	if got := parseConntrack(nil, map[string]string{"10.0.0.1": "x"}); len(got) != 0 {
		t.Errorf("empty input should produce empty counts, got %v", got)
	}
	if got := parseConntrack([]byte("tcp 6 1 ESTABLISHED src=10.0.0.1 dst=2.2.2.2"), nil); len(got) != 0 {
		t.Errorf("empty hostIndex should produce empty counts, got %v", got)
	}
}

func TestParseConntrack_TolerantOfUnknownLines(t *testing.T) {
	// Mixed bag: a valid line, a malformed line, and an empty line. The
	// parser must not panic on malformed input; valid tokens are still
	// counted.
	data := "tcp 6 1 ESTABLISHED src=10.100.0.5 dst=1.1.1.1 sport=1 dport=80\n" +
		"garbage that conntrack would never emit\n" +
		"\n"
	idx := map[string]string{"10.100.0.5": "A"}
	counts := parseConntrack([]byte(data), idx)
	// One valid line, one src=10.100.0.5 hit + one dst= (1.1.1.1, miss) = +1.
	if counts["A"] != 1 {
		t.Errorf("counts[A] = %d, want 1 (only the valid line should increment)", counts["A"])
	}
}

// adr: 127 — bounded flow summaries provide the next stable seam for async
// endpoint-to-infrastructure observability without changing the G7 counter.
func TestParseFlowSummaries_AttributesOriginalDirection(t *testing.T) {
	idx := map[string]string{
		"10.100.0.5": "inst-A",
		"10.100.0.7": "inst-B",
		"10.100.0.6": "inst-C",
	}
	data := []byte(cannedConntrack + "tcp 6 431999 ESTABLISHED src=10.100.0.5 dst=93.184.216.34 sport=42303 dport=443 [ASSURED] src=93.184.216.34 dst=10.100.0.5 sport=443 dport=42303\n")
	got := parseFlowSummaries(data, idx, DefaultMaxSummaries)

	want := map[string][]FlowSummary{
		"inst-A": {
			{InstanceID: "inst-A", Protocol: "tcp", RemoteIP: "10.100.0.6", RemotePort: 7000, State: "ESTABLISHED", Direction: "outbound", Count: 1},
			{InstanceID: "inst-A", Protocol: "tcp", RemoteIP: "93.184.216.34", RemotePort: 443, State: "ESTABLISHED", Direction: "outbound", Count: 2},
		},
		"inst-B": {
			{InstanceID: "inst-B", Protocol: "tcp", RemoteIP: "8.8.8.8", RemotePort: 53, State: "ESTABLISHED", Direction: "outbound", Count: 1},
		},
		"inst-C": {
			{InstanceID: "inst-C", Protocol: "tcp", RemoteIP: "10.100.0.5", RemotePort: 6000, State: "ESTABLISHED", Direction: "inbound", Count: 1},
		},
	}
	for instanceID, wantRows := range want {
		if gotRows := got[instanceID]; !equalFlowSummarySlice(gotRows, wantRows) {
			t.Errorf("summaries[%q] = %#v, want %#v", instanceID, gotRows, wantRows)
		}
	}
}

func TestParseFlowSummaries_BoundsDistinctEndpoints(t *testing.T) {
	idx := map[string]string{"10.100.0.5": "inst-A"}
	data := []byte(cannedConntrack)
	got := parseFlowSummaries(data, idx, 2)
	if len(got["inst-A"]) != 2 {
		t.Fatalf("summaries[inst-A] length = %d, want 2: %#v", len(got["inst-A"]), got["inst-A"])
	}
}

func equalFlowSummarySlice(a, b []FlowSummary) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestExtractAllAddrs(t *testing.T) {
	tests := []struct {
		line, marker string
		want         []string
	}{
		// conntrack's reply-direction tuple after [ASSURED] is included —
		// the parser counts a flow in both directions.
		{"tcp 6 1 ESTABLISHED src=10.0.0.1 dst=1.1.1.1 [ASSURED] src=1.1.1.1 dst=10.0.0.1", "src=", []string{"10.0.0.1", "1.1.1.1"}},
		{"src=10.0.0.1 dst=1.1.1.1", "dst=", []string{"1.1.1.1"}},
		{"src=10.0.0.1 [ASSURED] mark=0", "src=", []string{"10.0.0.1"}},
		{"tcp 6 1 src=10.0.0.1 dst=1.1.1.1 sport=80", "sport=", []string{"80"}},
		{"no markers here", "src=", nil},
		{"", "src=", nil},
	}
	for _, tt := range tests {
		got := extractAllAddrs([]byte(tt.line), tt.marker)
		if !equalStringSlice(got, tt.want) {
			t.Errorf("extractAllAddrs(%q, %q) = %v, want %v", tt.line, tt.marker, got, tt.want)
		}
	}
}

func equalStringSlice(a, b []string) bool {
	if len(a) == 0 && len(b) == 0 {
		return true
	}
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestReader_OpenReturnsCountAfterWarm(t *testing.T) {
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner, WithTTL(time.Hour))
	insts := makeInstances(
		[2]string{"10.100.0.5", "inst-A"},
		[2]string{"10.100.0.7", "inst-B"},
	)
	if err := r.Warm(context.Background(), insts); err != nil {
		t.Fatalf("Warm: %v", err)
	}
	if got, _ := r.Open(context.Background(), "inst-A"); got != 4 {
		t.Errorf("inst-A count = %d, want 4", got)
	}
	if got, _ := r.Open(context.Background(), "inst-B"); got != 2 {
		t.Errorf("inst-B count = %d, want 2", got)
	}
	if calls := runner.calls.Load(); calls != 1 {
		t.Errorf("runner calls = %d, want 1", calls)
	}
}

// adr: 127 — Snapshot is the optional adapter surface that will feed richer
// per-instance observability without coupling callers to Reader's cache.
func TestReader_SnapshotReturnsBoundedDefensiveCopy(t *testing.T) {
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner, WithTTL(time.Hour), WithMaxSummaries(2))
	if err := r.Warm(context.Background(), makeInstances([2]string{"10.100.0.5", "inst-A"})); err != nil {
		t.Fatalf("Warm: %v", err)
	}

	first, err := r.Snapshot(context.Background(), "inst-A")
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	if len(first) != 2 {
		t.Fatalf("Snapshot length = %d, want 2", len(first))
	}
	first[0].RemoteIP = "mutated"
	second, err := r.Snapshot(context.Background(), "inst-A")
	if err != nil {
		t.Fatalf("Snapshot after mutation: %v", err)
	}
	if second[0].RemoteIP == "mutated" {
		t.Fatal("Snapshot returned a cache-backed slice")
	}
}

func TestReader_WarmEmptyFleetDoesNotReadConntrack(t *testing.T) {
	runner := &fakeRunner{err: errors.New("conntrack must not run")}
	r := NewReader(runner)
	if err := r.Warm(context.Background(), nil); err != nil {
		t.Fatalf("Warm(empty): %v", err)
	}
	if calls := runner.calls.Load(); calls != 0 {
		t.Fatalf("runner calls = %d, want 0", calls)
	}
	if got, err := r.Open(context.Background(), "absent"); err != nil || got != 0 {
		t.Fatalf("Open after empty Warm = (%d, %v), want (0, nil)", got, err)
	}
}

func TestReader_OpenOnUnknownInstanceReturnsZero(t *testing.T) {
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner, WithTTL(time.Hour))
	if err := r.Warm(context.Background(), makeInstances([2]string{"10.100.0.5", "inst-A"})); err != nil {
		t.Fatalf("Warm: %v", err)
	}
	got, err := r.Open(context.Background(), "never-seen")
	if err != nil {
		t.Errorf("Open on unknown instance should not error, got %v", err)
	}
	if got != 0 {
		t.Errorf("Open on unknown instance = %d, want 0", got)
	}
}

func TestReader_OpenBeforeWarmReturnsZeroNoError(t *testing.T) {
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner, WithTTL(time.Hour))
	got, err := r.Open(context.Background(), "anything")
	if err != nil {
		t.Errorf("Open before Warm should not error, got %v", err)
	}
	if got != 0 {
		t.Errorf("Open before Warm = %d, want 0", got)
	}
	if calls := runner.calls.Load(); calls != 0 {
		t.Errorf("runner should not have been called (Warm hadn't run), calls = %d", calls)
	}
}

func TestReader_CacheTTLTriggersRefresh(t *testing.T) {
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner, WithTTL(10*time.Millisecond))
	insts := makeInstances([2]string{"10.100.0.5", "inst-A"})

	if err := r.Warm(context.Background(), insts); err != nil {
		t.Fatalf("Warm #1: %v", err)
	}
	// Second Warm within TTL: must NOT re-exec, just reindex.
	if err := r.Warm(context.Background(), insts); err != nil {
		t.Fatalf("Warm #2: %v", err)
	}
	if calls := runner.calls.Load(); calls != 1 {
		t.Errorf("calls after second Warm within TTL = %d, want 1", calls)
	}
	// Wait past TTL.
	time.Sleep(20 * time.Millisecond)
	if err := r.Warm(context.Background(), insts); err != nil {
		t.Fatalf("Warm #3: %v", err)
	}
	if calls := runner.calls.Load(); calls != 2 {
		t.Errorf("calls after Warm past TTL = %d, want 2", calls)
	}
}

// A caller that warms more often than the TTL (vmmd's capacity publisher warms
// every second) must still get a fresh conntrack read once the TTL has passed
// since the last real read. Refreshing the cache time on every cache hit froze
// the snapshot for the reader's lifetime, so flows that had ended kept idle
// instances from parking (metering review 2026-11-23).
func TestReader_FrequentWarmsStillRefreshAfterTTL(t *testing.T) {
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	r := NewReader(runner, WithTTL(10*time.Second), WithClock(func() time.Time { return now }))
	insts := makeInstances([2]string{"10.100.0.5", "inst-A"})
	// 40 warms one second apart span four TTLs.
	for range 40 {
		if err := r.Warm(context.Background(), insts); err != nil {
			t.Fatalf("Warm: %v", err)
		}
		now = now.Add(time.Second)
	}
	if calls := runner.calls.Load(); calls != 4 {
		t.Fatalf("conntrack reads over 4 TTLs of 1 s warms = %d, want 4", calls)
	}
	// The ended flow must disappear once conntrack no longer lists it.
	runner.out = nil
	now = now.Add(10 * time.Second)
	if err := r.Warm(context.Background(), insts); err != nil {
		t.Fatalf("Warm: %v", err)
	}
	if open, err := r.Open(context.Background(), "inst-A"); err != nil || open != 0 {
		t.Fatalf("Open after the flow ended = %d, %v; want 0", open, err)
	}
}

func TestReader_FailedWarmLatchesUntilSuccess(t *testing.T) {
	runner := &fakeRunner{err: errors.New("conntrack timeout")}
	r := NewReader(runner, WithTTL(time.Hour))
	insts := makeInstances([2]string{"10.100.0.5", "inst-A"})

	warmErr := r.Warm(context.Background(), insts)
	if warmErr == nil {
		t.Fatal("Warm should have errored on fakeRunner err")
	}
	if !strings.Contains(warmErr.Error(), "conntrack timeout") {
		t.Errorf("Warm error should wrap underlying, got %v", warmErr)
	}
	// Open must fail-open: returns (0, err) per the fail-open contract.
	got, err := r.Open(context.Background(), "inst-A")
	if err == nil {
		t.Error("Open after failed Warm should return an error")
	}
	if got != 0 {
		t.Errorf("Open after failed Warm = %d, want 0", got)
	}
	// Subsequent Warm with the same failure must keep the latch: a single
	// mid-tick recovery would silently turn G7 on after a transient blip,
	// which is the wrong behavior — the reaper fails open to LastRequest.
	_ = r.Warm(context.Background(), insts)
	if _, err := r.Open(context.Background(), "inst-A"); err == nil {
		t.Error("Open should still error after repeated Warm failures")
	}

	// Now simulate recovery: fakeRunner starts returning data.
	runner.out = []byte(cannedConntrack)
	runner.err = nil
	if err := r.Warm(context.Background(), insts); err != nil {
		t.Fatalf("Warm after recovery: %v", err)
	}
	got, err = r.Open(context.Background(), "inst-A")
	if err != nil {
		t.Errorf("Open after recovered Warm should not error, got %v", err)
	}
	if got != 4 {
		t.Errorf("Open after recovered Warm = %d, want 4", got)
	}
}

// A host without the binary (the split-box control plane) reports the
// ErrUnavailable sentinel so schedd logs it once instead of every tick, and
// still fails open (H5-15).
func TestReader_MissingBinaryIsUnavailable(t *testing.T) {
	r := NewReader(wire.ExecRunner{}, WithBinPath(filepath.Join(t.TempDir(), "conntrack")))
	err := r.Warm(context.Background(), makeInstances([2]string{"10.100.0.5", "inst-A"}))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Warm with a missing binary = %v, want ErrUnavailable", err)
	}
	if _, err := r.Open(context.Background(), "inst-A"); err == nil {
		t.Fatal("Open after an unavailable Warm must fail open")
	}

	failing := NewReader(&fakeRunner{err: errors.New("conntrack timeout")})
	if err := failing.Warm(context.Background(), makeInstances([2]string{"10.100.0.5", "inst-A"})); errors.Is(err, ErrUnavailable) {
		t.Fatalf("a failing conntrack run is not a missing binary: %v", err)
	}
}

func TestReader_WarmRebuildsHostIndex(t *testing.T) {
	// First Warm: instance A is present. Second Warm: A has parked
	// (no longer in the list), B has woken. Cache must reflect the new
	// warm list on the second call even within TTL, and a previously
	// matching IP that now belongs to nobody must NOT count for the
	// parked instance — that's the slot-reuse case.
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner, WithTTL(time.Hour))
	first := makeInstances([2]string{"10.100.0.5", "inst-A"})
	if err := r.Warm(context.Background(), first); err != nil {
		t.Fatalf("Warm #1: %v", err)
	}
	if got, _ := r.Open(context.Background(), "inst-A"); got != 4 {
		t.Errorf("Warm #1 inst-A = %d, want 4", got)
	}

	second := makeInstances([2]string{"10.100.0.7", "inst-B"})
	if err := r.Warm(context.Background(), second); err != nil {
		t.Fatalf("Warm #2: %v", err)
	}
	// Within TTL: re-parse the cached conntrack output against the new
	// hostIndex. inst-A is no longer in the warm list, so its flows
	// (which still match 10.100.0.5 in the conntrack dump) must NOT be
	// counted against inst-A. This pins the slot-reuse case: a park →
	// wake where the new wake reuses the IP slot would otherwise leak
	// flows to the parked instance. inst-B (10.100.0.7) appears in the
	// conntrack output (line 3) regardless of warm list, so it counts
	// its real flows.
	if got, _ := r.Open(context.Background(), "inst-A"); got != 0 {
		t.Errorf("stale inst-A count after reindex = %d, want 0 (slot reuse)", got)
	}
	if got, _ := r.Open(context.Background(), "inst-B"); got != 2 {
		t.Errorf("inst-B count after reindex = %d, want 2 (still in cached output)", got)
	}
}

func TestReader_NewReaderPanicsOnNilRunner(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("NewReader(nil) should panic")
		}
	}()
	_ = NewReader(nil)
}

func TestReader_WarmPropagatesContextCancel(t *testing.T) {
	// A cancelled ctx must surface as a Warm error and trigger the
	// failure latch — otherwise the reaper would silently fall back to
	// stale counts on a shutdown-bound tick (the most likely silent-
	// failure mode for the G7 path).
	runner := &fakeRunner{err: context.Canceled}
	r := NewReader(runner, WithTTL(time.Hour))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if err := r.Warm(ctx, makeInstances([2]string{"10.100.0.5", "inst-A"})); err == nil {
		t.Fatal("Warm should have errored on cancelled ctx")
	}
	if got, err := r.Open(context.Background(), "inst-A"); err == nil || got != 0 {
		t.Errorf("Open after cancelled Warm: got=(%d, %v), want (0, err)", got, err)
	}
}

func TestReader_WarmIdempotent(t *testing.T) {
	// Two back-to-back Warms with the same instance list produce the
	// same counts and re-parse without re-execing (cache fresh).
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner, WithTTL(time.Hour))
	insts := makeInstances(
		[2]string{"10.100.0.5", "inst-A"},
		[2]string{"10.100.0.7", "inst-B"},
	)
	if err := r.Warm(context.Background(), insts); err != nil {
		t.Fatalf("Warm #1: %v", err)
	}
	if err := r.Warm(context.Background(), insts); err != nil {
		t.Fatalf("Warm #2: %v", err)
	}
	if got, _ := r.Open(context.Background(), "inst-A"); got != 4 {
		t.Errorf("inst-A = %d, want 4", got)
	}
	if got, _ := r.Open(context.Background(), "inst-B"); got != 2 {
		t.Errorf("inst-B = %d, want 2", got)
	}
	if calls := runner.calls.Load(); calls != 1 {
		t.Errorf("runner calls = %d, want 1 (idempotent Warm within TTL)", calls)
	}
}

func TestBuildHostIndex_SkipsEmptyHostIP(t *testing.T) {
	idx := buildHostIndex([]state.Instance{
		{ID: "a", HostIP: "10.100.0.2"},
		{ID: "b", HostIP: ""}, // WAKING, no veth yet
		{ID: "c", HostIP: "10.100.0.3"},
	})
	if len(idx) != 2 {
		t.Errorf("len(idx) = %d, want 2", len(idx))
	}
	if idx["10.100.0.2"] != "a" || idx["10.100.0.3"] != "c" {
		t.Errorf("unexpected index: %v", idx)
	}
}

// In conntrack(8) -n is --src-nat, a filter that keeps only SNATed flows.
// With it G7 saw only guest → internet flows and never an inbound or a
// platform-service flow, so the reader must list the whole table.
func TestReaderListsWholeTable(t *testing.T) {
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner)
	if err := r.Warm(context.Background(), makeInstances([2]string{"10.100.0.5", "inst-A"})); err != nil {
		t.Fatalf("Warm: %v", err)
	}
	args := runner.lastArgs.Load()
	if args == nil {
		t.Fatal("conntrack was not run")
	}
	for _, arg := range *args {
		switch arg {
		case "-n", "--src-nat", "-g", "--dst-nat":
			t.Fatalf("conntrack args %v filter the table by NAT", *args)
		}
	}
	// Only established flows leave conntrack, so a SYN flood on a public
	// entry node never reaches the reader.
	if got := strings.Join(*args, " "); !strings.HasSuffix(got, "-L -p tcp --state ESTABLISHED") {
		t.Fatalf("conntrack args = %q, want -L -p tcp --state ESTABLISHED", got)
	}
}

// A peer that completes a handshake and goes silent leaves an ESTABLISHED
// entry for nf_conntrack_tcp_timeout_established (five days by default).
// The third field is the entry's remaining timeout, reset by every packet,
// so a flow idle for DefaultMaxIdle or longer must stop counting.
func TestIdleEstablishedFlowsStopCounting(t *testing.T) {
	const est = 432000
	fresh := est - 30                                 // last packet 30 s ago
	idle := est - int(DefaultMaxIdle/time.Second) - 1 // just past the bound
	data := fmt.Sprintf(`tcp      6 %d ESTABLISHED src=198.51.100.9 dst=10.100.0.12 sport=50000 dport=8080 src=10.100.0.12 dst=198.51.100.9 sport=8080 dport=50000 [ASSURED] mark=0 use=1
tcp      6 %d ESTABLISHED src=198.51.100.10 dst=10.100.0.13 sport=50001 dport=8080 src=10.100.0.13 dst=198.51.100.10 sport=8080 dport=50001 [ASSURED] mark=0 use=1
`, fresh, idle)
	runner := &fakeRunner{out: []byte(data)}
	r := NewReader(runner, WithEstablishedTimeout(est*time.Second))
	ctx := context.Background()
	if err := r.Warm(ctx, makeInstances([2]string{"10.100.0.12", "busy"}, [2]string{"10.100.0.13", "silent"})); err != nil {
		t.Fatal(err)
	}
	if got, err := r.OpenInbound(ctx, "busy"); err != nil || got != 1 {
		t.Fatalf("OpenInbound(busy) = %d, %v; want 1", got, err)
	}
	if got, err := r.OpenInbound(ctx, "silent"); err != nil || got != 0 {
		t.Fatalf("OpenInbound(silent) = %d, %v; want 0 (idle > %s)", got, err, DefaultMaxIdle)
	}
	if got, _ := r.Open(ctx, "silent"); got != 0 {
		t.Fatalf("Open(silent) = %d, want 0", got)
	}
	// A kernel timeout no longer than the bound cannot tell idle flows
	// apart, so nothing is dropped.
	if got := dropIdleFlows([]byte(data), DefaultMaxIdle, DefaultMaxIdle); string(got) != data {
		t.Fatalf("short established timeout dropped flows: %q", got)
	}
}

// A finished connection from the host side (10.100.0.1 → instance) leaves a
// TIME_WAIT entry for up to two minutes after it ends, and a port scan or SYN flood
// against a published port leaves SYN_RECV / [UNREPLIED] entries. None of
// them is an open connection: they must not keep the instance awake or show
// in its flow summaries. A half-closed flow still does.
func TestOnlyOpenFlowsCount(t *testing.T) {
	idx := map[string]string{"10.100.0.12": "inst-A"}
	closed := `tcp      6 118 TIME_WAIT src=10.100.0.1 dst=10.100.0.12 sport=51000 dport=8080 src=10.100.0.12 dst=10.100.0.1 sport=8080 dport=51000 [ASSURED] mark=0 use=1
tcp      6 8 CLOSE src=10.100.0.1 dst=10.100.0.12 sport=51001 dport=8080 src=10.100.0.12 dst=10.100.0.1 sport=8080 dport=51001 [ASSURED] mark=0 use=1
tcp      6 110 TIME_WAIT src=198.51.100.9 dst=203.0.113.5 sport=50000 dport=8080 src=10.100.0.12 dst=198.51.100.9 sport=8080 dport=50000 [ASSURED] mark=0 use=1
tcp      6 9 SYN_RECV src=198.51.100.10 dst=203.0.113.5 sport=50001 dport=8080 src=10.100.0.12 dst=198.51.100.10 sport=8080 dport=50001 mark=0 use=1
tcp      6 50 SYN_RECV src=198.51.100.11 dst=10.100.0.12 sport=50002 dport=8080 src=10.100.0.12 dst=198.51.100.11 sport=8080 dport=50002 mark=0 use=1
tcp      6 110 SYN_SENT src=10.100.0.12 dst=93.184.216.34 sport=40000 dport=443 [UNREPLIED] src=93.184.216.34 dst=10.100.0.12 sport=443 dport=40000 mark=0 use=1
tcp      6 50 ESTABLISHED src=198.51.100.12 dst=10.100.0.12 sport=50003 dport=8080 [UNREPLIED] src=10.100.0.12 dst=198.51.100.12 sport=8080 dport=50003 mark=0 use=1
`
	if got := parseConntrack([]byte(closed), idx); got["inst-A"] != 0 {
		t.Fatalf("closed flows counted as open: %v", got)
	}
	if got := parseInboundFlows([]byte(closed), idx); got["inst-A"] != 0 || len(got) != 1 {
		t.Fatalf("closed flows counted as inbound: %v", got)
	}
	if got := parseFlowSummaries([]byte(closed), idx, DefaultMaxSummaries); len(got) != 0 {
		t.Fatalf("closed flows summarised: %v", got)
	}
	halfClosed := closed + `tcp      6 60 CLOSE_WAIT src=10.100.0.1 dst=10.100.0.12 sport=51002 dport=8080 src=10.100.0.12 dst=10.100.0.1 sport=8080 dport=51002 [ASSURED] mark=0 use=1
`
	if got := parseInboundFlows([]byte(halfClosed), idx); got["inst-A"] != 1 {
		t.Fatalf("half-closed inbound flow = %v, want inst-A=1", got)
	}
	if got := parseConntrack([]byte(halfClosed), idx); got["inst-A"] != 2 {
		t.Fatalf("half-closed open count = %v, want inst-A=2", got)
	}
}

func TestStateField(t *testing.T) {
	for line, want := range map[string]string{
		"tcp      6 431999 ESTABLISHED src=10.100.0.5": "ESTABLISHED",
		"tcp\t6\t120\tTIME_WAIT src=1":                 "TIME_WAIT",
		"tcp 6 120":                                    "",
		"":                                             "",
	} {
		if got := string(stateField([]byte(line))); got != want {
			t.Errorf("stateField(%q) = %q, want %q", line, got, want)
		}
	}
}

// vmmd warms every second; between conntrack reads the parse must not run
// again unless the warm list changed (a recycled IP gets a new owner).
func TestWarmReparsesOnlyWhenWarmListChanges(t *testing.T) {
	runner := &fakeRunner{out: []byte(cannedConntrack)}
	r := NewReader(runner, WithTTL(time.Hour))
	ctx := context.Background()
	if err := r.Warm(ctx, makeInstances([2]string{"10.100.0.5", "inst-A"})); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	first := r.counts
	r.mu.Unlock()
	if err := r.Warm(ctx, makeInstances([2]string{"10.100.0.5", "inst-A"})); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	same := r.counts
	r.mu.Unlock()
	if reflect.ValueOf(first).Pointer() != reflect.ValueOf(same).Pointer() {
		t.Fatal("unchanged warm list re-parsed the cached table")
	}
	if err := r.Warm(ctx, makeInstances([2]string{"10.100.0.5", "inst-Z"})); err != nil {
		t.Fatal(err)
	}
	if got, err := r.Open(ctx, "inst-Z"); err != nil || got != 4 {
		t.Fatalf("recycled IP: Open(inst-Z) = %d, %v; want 4", got, err)
	}
	if runner.calls.Load() != 1 {
		t.Fatalf("conntrack ran %d times within the TTL, want 1", runner.calls.Load())
	}
}
