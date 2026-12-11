package main

// adr: 20261017 connection survival, P2 slice 5b (reported exchanges)

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/bridgecompletion"
	"github.com/onebox-faas/faas/pkg/instancebridge"
)

func reportedRequest() *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/fn?x=1", nil)
	r.Header.Set(instancebridge.ReportHeader, "1")
	r.Header.Set("X-Faas-Invocation-Id", "inv-7")
	r.Header.Set("traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
	return r
}

// eventWatcher serves counters' control socket and returns an EVENTS
// connection that already receives events.
func eventWatcher(t *testing.T, counters *instancebridge.Counters) *instancebridge.EventWatcher {
	t.Helper()
	dir, err := os.MkdirTemp("", "ibrep")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "c.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = instancebridge.ServeControl(ctx, ln, "inst", counters) }()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	w, err := instancebridge.NewEventWatcher(ctx, conn, "inst")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = w.Close() })
	// Events queued before the bridge read EVENTS are not sent: raise stuck
	// events until one arrives.
	got := make(chan struct{})
	go func() {
		for {
			if ev, err := w.Next(); err != nil || ev.Kind == instancebridge.EventStuck {
				close(got)
				return
			}
		}
	}()
	for {
		counters.ReportStuck()
		select {
		case <-got:
			return w
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func next(t *testing.T, w *instancebridge.EventWatcher) instancebridge.Event {
	t.Helper()
	for {
		ev, err := w.Next()
		if err != nil {
			t.Fatal(err)
		}
		if ev.Kind != instancebridge.EventStuck {
			return ev
		}
	}
}

// forwardd's exchange reports its invocation and guest outcome, and its
// trace is the instance's in-flight trace while it runs.
func TestReportedExchangeReportsInvokeAndGuestOutcome(t *testing.T) {
	counters := &instancebridge.Counters{}
	w := eventWatcher(t, counters)
	guestFails := true
	handler := countRequests(reportExchanges(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if tp, _, ok := counters.OnlyInflight(); !ok || tp != r.Header.Get("traceparent") {
			t.Errorf("in-flight trace %q %v", tp, ok)
		}
		if guestFails {
			rw.Header().Set(bridgecompletion.GuestErrorHeader, "x")
			rw.WriteHeader(http.StatusBadGateway)
			return
		}
		rw.WriteHeader(http.StatusOK)
	}), counters), counters)

	handler.ServeHTTP(httptest.NewRecorder(), reportedRequest())
	if ev := next(t, w); ev.Kind != instancebridge.EventInvoke || ev.Invoke["invocation_id"] != "inv-7" || ev.Invoke["uri"] != "/fn?x=1" {
		t.Fatalf("invoke event %+v", ev)
	}
	if ev := next(t, w); ev.Kind != instancebridge.EventGuestError || ev.Streak != 1 {
		t.Fatalf("guest event %+v", ev)
	}
	guestFails = false
	handler.ServeHTTP(httptest.NewRecorder(), reportedRequest())
	_ = next(t, w) // invoke
	if ev := next(t, w); ev.Kind != instancebridge.EventGuestOK {
		t.Fatalf("recovery event %+v", ev)
	}
}

// Past the cap vmmd set, forwardd's exchange gets a 429 naming the cap and
// never reaches the guest; vmmd's own requests pass.
func TestReportedExchangePastTheCapIsRefused(t *testing.T) {
	counters := &instancebridge.Counters{}
	counters.SetHTTPCap(1)
	release := make(chan struct{})
	entered := make(chan struct{}, 2)
	handler := countRequests(reportExchanges(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		entered <- struct{}{}
		<-release
	}), counters), counters)
	go handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil)) // vmmd's
	<-entered
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, reportedRequest())
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get(instancebridge.BusyHeader) != "1 2" {
		t.Fatalf("past the cap: %d %q", rec.Code, rec.Header().Get(instancebridge.BusyHeader))
	}
	close(release)
	select {
	case <-entered:
		t.Fatal("a refused exchange reached the guest")
	default:
	}
}

// A handler still running stuckAfter after its client left is reported;
// one that returns in time, or whose client stays, is not.
func TestWatchStuck(t *testing.T) {
	old := stuckAfter
	stuckAfter = 20 * time.Millisecond
	t.Cleanup(func() { stuckAfter = old })
	for _, tc := range []struct {
		name        string
		cancel      bool
		returnFirst bool
		want        bool
	}{
		{"client left, handler hangs", true, false, true},
		{"client left, handler returns", true, true, false},
		{"client stays", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			reported := make(chan struct{}, 1)
			finished := make(chan struct{})
			go func() { watchStuck(ctx, done, func() { reported <- struct{}{} }); close(finished) }()
			if tc.returnFirst {
				close(done)
			}
			if tc.cancel {
				cancel()
			}
			select {
			case <-reported:
				if !tc.want {
					t.Fatal("reported stuck")
				}
			case <-time.After(100 * time.Millisecond):
				if tc.want {
					t.Fatal("not reported stuck")
				}
			}
			if !tc.returnFirst {
				close(done)
			}
			<-finished
		})
	}
}
