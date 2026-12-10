package instancebridge

// adr: 20261017 connection survival, P2 slice 5b (reported exchanges)

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"
)

func serveTestControl(t *testing.T, c *Counters) string {
	t.Helper()
	path, ln := controlListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = ServeControl(ctx, ln, "inst", c) }()
	return path
}

func dialEvents(t *testing.T, path string) *EventWatcher {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewEventWatcher(context.Background(), conn, "inst")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	return w
}

// syncEvents waits until the bridge sends w events: events queued before it
// read EVENTS are not sent. It raises sync invokes until one arrives;
// nextEvent skips any later ones.
func syncEvents(t *testing.T, c *Counters, w *EventWatcher) {
	t.Helper()
	stop := make(chan struct{})
	go func() {
		for {
			c.ReportInvoke(map[string]string{"source": "sync"})
			select {
			case <-stop:
				return
			case <-time.After(10 * time.Millisecond):
			}
		}
	}()
	defer close(stop)
	if got := readEvent(t, w, false); !isSync(got) {
		t.Fatalf("sync event %+v", got)
	}
}

func isSync(e Event) bool { return e.Kind == EventInvoke && e.Invoke["source"] == "sync" }

// nextEvent is the next event that is not a sync invoke.
func nextEvent(t *testing.T, w *EventWatcher) Event {
	t.Helper()
	return readEvent(t, w, true)
}

func readEvent(t *testing.T, w *EventWatcher, skipSync bool) Event {
	t.Helper()
	ch := make(chan Event, 1)
	errCh := make(chan error, 1)
	go func() {
		for {
			e, err := w.Next()
			if err != nil {
				errCh <- err
				return
			}
			if !skipSync || !isSync(e) {
				ch <- e
				return
			}
		}
	}()
	select {
	case e := <-ch:
		return e
	case err := <-errCh:
		t.Fatalf("next event: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return Event{}
}

// vmmd learns of forwardd's guest failures, recoveries, invocations and
// stuck exchanges in order; only the first success after failures is sent.
func TestEventsCarryReportedExchanges(t *testing.T) {
	c := &Counters{}
	w := dialEvents(t, serveTestControl(t, c))
	syncEvents(t, c, w)
	c.ReportGuest(false) // no failure before: nothing
	c.ReportGuest(true)
	c.ReportGuest(true)
	c.ReportGuest(false)
	c.ReportGuest(false)
	c.ReportInvoke(map[string]string{"invocation_id": "inv-1", "method": "POST"})
	c.ReportStuck()

	want := []Event{{Kind: EventGuestError, Streak: 1}, {Kind: EventGuestError, Streak: 2}, {Kind: EventGuestOK}}
	for _, ev := range want {
		if got := nextEvent(t, w); got.Kind != ev.Kind || got.Streak != ev.Streak {
			t.Fatalf("event %+v, want %+v", got, ev)
		}
	}
	if got := nextEvent(t, w); got.Kind != EventInvoke || got.Invoke["invocation_id"] != "inv-1" || got.Invoke["method"] != "POST" {
		t.Fatalf("invoke event %+v", got)
	}
	if got := nextEvent(t, w); got.Kind != EventStuck {
		t.Fatalf("stuck event %+v", got)
	}
}

// A quiet gate's resume reaches an EVENTS watcher as it does a WATCH one.
func TestEventsCarryResume(t *testing.T) {
	c := &Counters{}
	w := dialEvents(t, serveTestControl(t, c))
	if !c.Quiesce(0) {
		t.Fatal("idle gate refused quiesce")
	}
	go func() { _, _ = c.AdmitRequest(context.Background()) }()
	if got := nextEvent(t, w); got.Kind != EventResume {
		t.Fatalf("event %+v, want RESUME", got)
	}
	c.Open()
}

// The cap counts every request in flight, vmmd's too, and refuses only the
// reported one past it.
func TestHTTPCapRefusesReportedExchangesPastIt(t *testing.T) {
	c := &Counters{}
	client, err := DialControl(context.Background(), serveTestControl(t, c), "inst")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	if err := client.SetHTTPCap(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	endVMMD := mustAdmit(t, c.AdmitRequest) // a request vmmd forwards
	endForwardd := mustAdmit(t, c.AdmitRequest)
	_, err = c.BeginReported("", time.Time{})
	var busy *BusyError
	if !errors.As(err, &busy) || busy.Limit != 1 || busy.Observed != 2 {
		t.Fatalf("past the cap: %v", err)
	}
	endForwardd()
	endVMMD()
	end := mustAdmit(t, c.AdmitRequest)
	release, err := c.BeginReported("", time.Time{})
	if err != nil {
		t.Fatalf("under the cap: %v", err)
	}
	release()
	end()
}

// INFLIGHT names the one reported exchange in flight, and nothing when
// anything else is in flight.
func TestInflightNamesTheOnlyReportedExchange(t *testing.T) {
	c := &Counters{}
	client, err := DialControl(context.Background(), serveTestControl(t, c), "inst")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	tp := "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"
	deadline := time.UnixMilli(1_900_000_000_000)
	end := mustAdmit(t, c.AdmitRequest)
	release, err := c.BeginReported(tp, deadline)
	if err != nil {
		t.Fatal(err)
	}
	gotTP, gotDeadline, ok, err := client.Inflight(context.Background())
	if err != nil || !ok || gotTP != tp || !gotDeadline.Equal(deadline) {
		t.Fatalf("inflight = %q %v %v %v", gotTP, gotDeadline, ok, err)
	}
	endSession := mustAdmit(t, c.AdmitSession)
	if _, _, ok, err := client.Inflight(context.Background()); ok || err != nil {
		t.Fatalf("inflight with a session open = %v %v", ok, err)
	}
	endSession()
	release()
	end()
	if _, _, ok, err := client.Inflight(context.Background()); ok || err != nil {
		t.Fatalf("inflight when idle = %v %v", ok, err)
	}
	if total, err := client.Reported(context.Background()); err != nil || total != 1 {
		t.Fatalf("reported = %d %v, want 1", total, err)
	}
}

// A bridge from before reported exchanges refuses each request; the client
// reports ErrUnsupported so vmmd keeps WATCH.
func TestReportsUnsupportedByOlderBridge(t *testing.T) {
	path, ln := controlListener(t)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 256)
				_, _ = conn.Read(buf)
				_, _ = fmt.Fprintf(conn, "HELLO inst\n")
				_, _ = conn.Read(buf)
				_, _ = fmt.Fprintf(conn, "ERR unknown request\n")
			}()
		}
	}()
	t.Cleanup(func() { _ = ln.Close() })
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewEventWatcher(context.Background(), conn, "inst")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Next(); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("events from an older bridge: %v", err)
	}
	client, err := DialControl(context.Background(), path, "inst")
	if err != nil {
		t.Fatal(err)
	}
	if err := client.SetHTTPCap(context.Background(), 3); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("httpcap on an older bridge: %v", err)
	}
	client, err = DialControl(context.Background(), path, "inst")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Reported(context.Background()); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("reported on an older bridge: %v", err)
	}
}

func TestInvocationMetadataAndRequestTrace(t *testing.T) {
	headers := [][2]string{{"X-Faas-Invocation-Id", "inv"}, {"traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01"}, {"X-Faas-Deadline-Ms", "1500"}}
	meta := InvocationMetadata("GET", "/x?y=1", headers)
	if meta["invocation_id"] != "inv" || meta["method"] != "GET" || meta["uri"] != "/x?y=1" || meta["traceparent"] == "" {
		t.Fatalf("metadata %v", meta)
	}
	if InvocationMetadata("GET", "/", [][2]string{{"Accept", "*/*"}}) != nil {
		t.Fatal("a plain request is an invocation")
	}
	now := time.Unix(100, 0)
	tp, deadline := RequestTrace(headers, now)
	if tp != headers[1][1] || !deadline.Equal(now.Add(1500*time.Millisecond)) {
		t.Fatalf("trace %q %v", tp, deadline)
	}
	tp, deadline = RequestTrace(append(headers, [2]string{"traceparent", headers[1][1]}), now)
	if tp != "" || deadline.IsZero() {
		t.Fatalf("two traceparents kept one: %q", tp)
	}
}

// An OPEN watcher gets the reported exchanges in flight at once and at each
// change; a plain EVENTS watcher gets none.
func TestOpenEvents(t *testing.T) {
	c := &Counters{}
	path := serveTestControl(t, c)
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewOpenEventWatcher(context.Background(), conn, "inst")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	if got := nextEvent(t, w); got.Kind != EventOpen || got.Open != 0 {
		t.Fatalf("first event %+v, want OPEN 0", got)
	}
	release, err := c.BeginReported("", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if got := nextEvent(t, w); got.Kind != EventOpen || got.Open != 1 {
		t.Fatalf("after begin %+v, want OPEN 1", got)
	}
	release()
	if got := nextEvent(t, w); got.Kind != EventOpen || got.Open != 0 {
		t.Fatalf("after end %+v, want OPEN 0", got)
	}

	plain := dialEvents(t, path)
	syncEvents(t, c, plain)
	release, err = c.BeginReported("", time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	release()
	c.ReportStuck()
	if got := nextEvent(t, plain); got.Kind != EventStuck {
		t.Fatalf("plain watcher got %+v, want only STUCK", got)
	}
}
