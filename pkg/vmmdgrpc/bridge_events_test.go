package vmmdgrpc

// adr: 20261017 connection survival, P2 slice 5b (bridge reports, vmmd acts)

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/fcvm/activity"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

// vmmd sets the bridge's HTTP cap, then hands each event to its handler.
func TestBridgeEventsSetCapAndDeliver(t *testing.T) {
	enableBridgeGate(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := newStreamBridgeManager(nil)
	events := make(chan instancebridge.Event, 16)
	m.setResumer(func(string) {})
	var capLimit atomic.Int64
	capLimit.Store(2)
	m.setEventHandler(func(_ *streamBridgeEntry, ev instancebridge.Event) { events <- ev }, func(string) (int, bool) { return int(capLimit.Load()), true })
	counters, entry := gateBridge(t, ctx, m, "inst-1", "inst-1")
	m.connectControl(ctx, entry)

	deadline := time.Now().Add(5 * time.Second)
	for {
		m.mu.Lock()
		reports := entry.reports
		m.mu.Unlock()
		if reports {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("vmmd never set the bridge's HTTP cap")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for range 3 {
		mustAdmitRequest(t, counters)
	}
	var busy *instancebridge.BusyError
	if _, err := counters.BeginReported("", time.Time{}); !errors.As(err, &busy) || busy.Limit != 2 {
		t.Fatalf("cap not set: %v", err)
	}
	// A changed cap reaches the bridge at the next registry pass.
	capLimit.Store(5)
	if err := m.refreshHTTPCap(ctx, entry); err != nil {
		t.Fatal(err)
	}
	release, err := counters.BeginReported("", time.Time{})
	if err != nil {
		t.Fatalf("raised cap not set: %v", err)
	}
	release()
	// The watcher may connect just after the cap: raise failures until one
	// arrives.
	for {
		counters.ReportGuest(true)
		select {
		case ev := <-events:
			if ev.Kind == instancebridge.EventOpen {
				continue // the watcher's in-flight count, sent at connect
			}
			if ev.Kind != instancebridge.EventGuestError {
				t.Fatalf("event %+v", ev)
			}
			m.closeControl(entry)
			return
		case <-time.After(20 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			t.Fatal("no event reached the handler")
		}
	}
}

func mustAdmitRequest(t *testing.T, c *instancebridge.Counters) {
	t.Helper()
	if _, err := c.AdmitRequest(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Guest failures reported by the bridge fence it at the bridge threshold
// and report the instance at the instance threshold, as vmmd's own forwards
// do; a success resets the count.
func TestBridgeGuestErrorEventsFenceAndReport(t *testing.T) {
	m := newStreamBridgeManager(nil)
	entry := &streamBridgeEntry{key: "k", instance: "inst-1"}
	m.entries[entry.mapKey()] = entry
	var fenced, reported int
	for i := 1; i <= streamBridgeInstanceReport; i++ {
		e := entry
		if fenced > 0 && e.closed {
			e = &streamBridgeEntry{key: "k2", instance: "inst-1"}
			m.entries[e.mapKey()] = e
			entry = e
		}
		v := m.noteGuestEntry(e, true)
		if v.fenceBridge {
			fenced++
			m.invalidateEntry(context.Background(), e)
		}
		if v.reportInstance {
			reported++
		}
	}
	if fenced != 2 || reported != 1 {
		t.Fatalf("fenced %d, reported %d; want 2 and 1", fenced, reported)
	}
	m.noteGuestEntry(entry, false)
	if v := m.noteGuestEntry(entry, true); v.streak != 1 {
		t.Fatalf("streak after a success = %d, want 1", v.streak)
	}
}

// Work only the bridge carries holds the instance active until the bridge
// is idle; its reported exchanges add to the request count and move the
// last activity forward.
func TestApplyBridgeActivityHoldsAndCounts(t *testing.T) {
	tracker := activity.New(nil)
	s := &Server{activity: tracker, streamBridges: newStreamBridgeManager(nil), log: slog.Default()}
	busy := bridgeActivity{instance: "inst-1", stats: instancebridge.Stats{Inflight: 1}, newReported: 3}
	s.applyBridgeActivity([]bridgeActivity{busy})
	if n, _ := tracker.Inflight("inst-1"); n != 1 {
		t.Fatalf("held inflight = %d, want 1", n)
	}
	if total, _ := tracker.Total("inst-1"); total != 3 {
		t.Fatalf("total = %d, want 3", total)
	}
	s.applyBridgeActivity([]bridgeActivity{busy}) // a second busy read holds once
	if n, _ := tracker.Inflight("inst-1"); n != 1 {
		t.Fatalf("held twice: %d", n)
	}
	lastEnd := time.Now().Add(time.Hour)
	s.applyBridgeActivity([]bridgeActivity{{instance: "inst-1", stats: instancebridge.Stats{LastEnd: lastEnd}}})
	if n, _ := tracker.Inflight("inst-1"); n != 0 {
		t.Fatalf("idle bridge still held: %d", n)
	}
	if last, _ := tracker.LastAt("inst-1"); !last.Equal(lastEnd) {
		t.Fatalf("last activity %v, want the bridge's last end %v", last, lastEnd)
	}
	// A bridge that went away releases its hold.
	s.applyBridgeActivity([]bridgeActivity{busy})
	s.applyBridgeActivity(nil)
	if n, _ := tracker.Inflight("inst-1"); n != 0 {
		t.Fatalf("hold outlived the bridge: %d", n)
	}
	// vmmd's own work in flight: no hold on top.
	tracker.Begin("inst-2")
	s.applyBridgeActivity([]bridgeActivity{{instance: "inst-2", stats: instancebridge.Stats{Inflight: 1}}})
	if n, _ := tracker.Inflight("inst-2"); n != 1 {
		t.Fatalf("held on top of vmmd's own work: %d", n)
	}
}
