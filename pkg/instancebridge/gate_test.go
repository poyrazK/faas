package instancebridge

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

func TestQuiesceRefusesWhileBusyOrRecentlyActive(t *testing.T) {
	now := time.Unix(1000, 0)
	c := &Counters{now: func() time.Time { return now }}
	endReq := mustAdmit(t, c.AdmitRequest)
	if c.Quiesce(0) {
		t.Fatal("quiesced with a request in flight")
	}
	endReq()
	endSession := mustAdmit(t, c.AdmitSession)
	if c.Quiesce(0) {
		t.Fatal("quiesced with a session open")
	}
	endSession()
	if c.Quiesce(time.Second) {
		t.Fatal("quiesced although the last session ended less than the idle time ago")
	}
	now = now.Add(time.Second)
	if !c.Quiesce(time.Second) || c.GateState() != GateQuiet {
		t.Fatal("did not quiesce an instance idle for the idle time")
	}
	if !c.Quiesce(time.Hour) {
		t.Fatal("a quiet gate must answer IDLE again")
	}
	c.Open()
	if c.GateState() != GateOpen {
		t.Fatal("gate not open after Open")
	}
	c.Open() // no-op on an open gate
}

func TestQuietGateHoldsUntilOpen(t *testing.T) {
	c := &Counters{ResumeWait: time.Minute}
	if !c.Quiesce(0) {
		t.Fatal("fresh counters did not quiesce")
	}
	admitted := make(chan func(), 1)
	go func() {
		end, err := c.AdmitRequest(context.Background())
		if err != nil {
			t.Error(err)
			return
		}
		admitted <- end
	}()
	waitFor(t, func() bool { _, pending, _ := c.pendingResume(); return pending })
	if c.Quiesce(0) != true {
		t.Fatal("a quiet gate must stay quiet")
	}
	select {
	case <-admitted:
		t.Fatal("a quiet gate admitted a request")
	case <-time.After(20 * time.Millisecond):
	}
	c.Open()
	end := <-admitted
	if s := c.Snapshot(); s.Inflight != 1 {
		t.Fatalf("stats = %+v, want the held request in flight", s)
	}
	if c.Quiesce(0) {
		t.Fatal("quiesced with the released request in flight")
	}
	end()
}

func TestQuietGateRefusesAfterResumeWait(t *testing.T) {
	c := &Counters{ResumeWait: 20 * time.Millisecond}
	c.Quiesce(0)
	if _, err := c.AdmitSession(context.Background()); !errors.Is(err, ErrResuming) {
		t.Fatalf("err = %v, want ErrResuming", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.AdmitRequest(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the caller's cancellation", err)
	}
	if s := c.Snapshot(); s.Busy() {
		t.Fatalf("stats = %+v: refused work must not count", s)
	}
	if _, pending, _ := c.pendingResume(); pending {
		t.Fatal("a resume is still pending with nothing held")
	}
}

func TestControlGateRoundTrip(t *testing.T) {
	path, ln := controlListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &Counters{ResumeWait: time.Minute}
	go func() { _ = ServeControl(ctx, ln, "inst-1", c) }()
	client, err := DialControl(ctx, path, "inst-1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	end := mustAdmit(t, c.AdmitRequest)
	if idle, err := client.Quiesce(ctx, 0); err != nil || idle {
		t.Fatalf("quiesce = %v, %v; want BUSY", idle, err)
	}
	end()
	if idle, err := client.Quiesce(ctx, 0); err != nil || !idle {
		t.Fatalf("quiesce = %v, %v; want IDLE", idle, err)
	}
	if s, err := client.Stats(ctx); err != nil || s.Gate != GateQuiet {
		t.Fatalf("stats = %+v, %v; want a quiet gate", s, err)
	}

	watcher := dialWatcher(t, ctx, path)
	events := make(chan error, 4)
	go func() {
		for {
			err := watcher.Next()
			events <- err
			if err != nil {
				return
			}
		}
	}()
	held := make(chan error, 3)
	for range 3 {
		go func() {
			end, err := c.AdmitRequest(ctx)
			if err == nil {
				end()
			}
			held <- err
		}()
	}
	if err := <-events; err != nil {
		t.Fatalf("watch: %v", err)
	}
	waitFor(t, func() bool { c.mu.Lock(); defer c.mu.Unlock(); return c.held == 3 })
	select {
	case err := <-events:
		t.Fatalf("a second event for one burst: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if err := client.Open(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := <-held; err != nil {
			t.Fatalf("held request: %v", err)
		}
	}
	_ = watcher.Close()
}

// A watcher that connects during a burst (vmmd restarted) gets the event.
func TestWatcherConnectingDuringABurstGetsTheEvent(t *testing.T) {
	path, ln := controlListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &Counters{ResumeWait: time.Minute}
	go func() { _ = ServeControl(ctx, ln, "inst-1", c) }()
	c.Quiesce(0)
	done := make(chan error, 1)
	go func() {
		end, err := c.AdmitRequest(ctx)
		if err == nil {
			end()
		}
		done <- err
	}()
	waitFor(t, func() bool { _, pending, _ := c.pendingResume(); return pending })
	watcher := dialWatcher(t, ctx, path)
	defer func() { _ = watcher.Close() }()
	if err := watcher.Next(); err != nil {
		t.Fatalf("watch: %v", err)
	}
	c.Open()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func dialWatcher(t *testing.T, ctx context.Context, path string) *ResumeWatcher {
	t.Helper()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	w, err := NewResumeWatcher(ctx, conn, "inst-1")
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	return w
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("condition not met within 5s")
		}
		time.Sleep(time.Millisecond)
	}
}
