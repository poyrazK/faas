package instancebridge

// Slice 3 of the bridge gate: frozen and closing (gate.go).

import (
	"bufio"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFreezeRefusesWhileBusyThenRefusesNewWork(t *testing.T) {
	c := &Counters{}
	end := mustAdmit(t, c.AdmitSession)
	if c.Freeze(0) {
		t.Fatal("froze with a session open")
	}
	end()
	if !c.Freeze(0) || c.GateState() != GateFrozen {
		t.Fatalf("Freeze of an idle gate: state %q", c.GateState())
	}
	if _, err := c.AdmitRequest(context.Background()); !errors.Is(err, ErrFrozen) {
		t.Fatalf("request at a frozen gate: %v, want ErrFrozen", err)
	}
	if _, err := c.AdmitSession(context.Background()); !errors.Is(err, ErrFrozen) {
		t.Fatalf("session at a frozen gate: %v, want ErrFrozen", err)
	}
	if c.Quiesce(0) || c.GateState() != GateFrozen {
		t.Fatal("a quiesce of a frozen gate answered IDLE or changed it")
	}
	c.Open()
	mustAdmit(t, c.AdmitRequest)()
}

// A quiet gate holding work is not idle: freezing it would strand the work.
func TestFreezeOfAQuietGateWithHeldWorkIsBusy(t *testing.T) {
	c := &Counters{ResumeWait: time.Minute}
	if !c.Quiesce(0) {
		t.Fatal("quiesce of an idle gate")
	}
	admitted := make(chan error, 1)
	go func() {
		end, err := c.AdmitRequest(context.Background())
		if err == nil {
			end()
		}
		admitted <- err
	}()
	waitFor(t, func() bool { _, pending, _ := c.pendingResume(); return pending })
	if c.Freeze(0) {
		t.Fatal("froze a quiet gate with work held")
	}
	c.Open()
	if err := <-admitted; err != nil {
		t.Fatalf("held request after the reopen: %v", err)
	}
	if !c.Quiesce(0) || !c.Freeze(0) || c.GateState() != GateFrozen {
		t.Fatalf("an idle quiet gate did not freeze: %q", c.GateState())
	}
}

func TestRetireEndsSessionsAfterTheGrace(t *testing.T) {
	c := &Counters{}
	sctx, end, err := c.AdmitSessionContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer end()
	endReq := mustAdmit(t, c.AdmitRequest)
	defer endReq()
	started := time.Now()
	n, err := c.Retire(context.Background(), 50*time.Millisecond, CloseTeardown)
	if err != nil || n != 1 {
		t.Fatalf("Retire = %d, %v; want 1 session ended", n, err)
	}
	if time.Since(started) < 50*time.Millisecond {
		t.Fatal("Retire did not wait out the grace for open work")
	}
	if reason, ok := RetiredReason(sctx); !ok || reason != CloseTeardown {
		t.Fatalf("session context: reason %q, %v", reason, ok)
	}
	if _, err := c.AdmitSession(context.Background()); !errors.Is(err, ErrClosing) {
		t.Fatalf("session at a closing gate: %v, want ErrClosing", err)
	}
	c.Open()
	if c.GateState() != GateClosing || c.Quiesce(0) || c.Freeze(0) {
		t.Fatalf("a closing gate left closing: %q", c.GateState())
	}
}

func TestRetireReturnsOnceOpenWorkEnds(t *testing.T) {
	c := &Counters{}
	sctx, end, err := c.AdmitSessionContext(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(20*time.Millisecond, end)
	started := time.Now()
	n, err := c.Retire(context.Background(), MaxCloseGrace, CloseDrain)
	if err != nil || n != 0 {
		t.Fatalf("Retire = %d, %v; want nothing left to end", n, err)
	}
	if time.Since(started) > 5*time.Second {
		t.Fatal("Retire waited past the end of the open work")
	}
	if _, ok := RetiredReason(sctx); ok {
		t.Fatal("a session that ended on its own reads as retired")
	}
}

func TestRetireRefusesWorkHeldAtAQuietGate(t *testing.T) {
	c := &Counters{ResumeWait: time.Minute}
	c.Quiesce(0)
	held := make(chan error, 1)
	go func() {
		_, err := c.AdmitRequest(context.Background())
		held <- err
	}()
	waitFor(t, func() bool { _, pending, _ := c.pendingResume(); return pending })
	if _, err := c.Retire(context.Background(), 0, CloseTeardown); err != nil {
		t.Fatal(err)
	}
	if err := <-held; !errors.Is(err, ErrClosing) {
		t.Fatalf("held request: %v, want ErrClosing", err)
	}
}

func TestControlFreezeAndClose(t *testing.T) {
	path, ln := controlListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &Counters{}
	go func() { _ = ServeControl(ctx, ln, "inst-1", c) }()
	client, err := DialControl(ctx, path, "inst-1")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()

	end := mustAdmit(t, c.AdmitRequest)
	if frozen, err := client.Freeze(ctx, 0); err != nil || frozen {
		t.Fatalf("freeze = %v, %v; want BUSY", frozen, err)
	}
	end()
	if frozen, err := client.Freeze(ctx, 0); err != nil || !frozen {
		t.Fatalf("freeze = %v, %v; want IDLE", frozen, err)
	}
	if gate, err := client.Gate(ctx); err != nil || gate != GateFrozen {
		t.Fatalf("gate = %q, %v; want frozen", gate, err)
	}
	if err := client.Open(ctx); err != nil {
		t.Fatal(err)
	}
	_, endSession, err := c.AdmitSessionContext(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer endSession()
	if n, err := client.Retire(ctx, 0, CloseTeardown); err != nil || n != 1 {
		t.Fatalf("close = %d, %v; want 1 session ended", n, err)
	}
	if gate, err := client.Gate(ctx); err != nil || gate != GateClosing {
		t.Fatalf("gate = %q, %v; want closing", gate, err)
	}
	if _, err := client.Retire(ctx, 0, "whim"); err == nil {
		t.Fatal("close with an unknown reason was sent")
	}
}

// A slice 2 bridge answers FREEZE and CLOSE with an error: ErrUnsupported.
func TestControlFreezeFromSlice2Bridge(t *testing.T) {
	for _, call := range []func(*ControlClient) error{
		func(c *ControlClient) error { _, err := c.Freeze(context.Background(), 0); return err },
		func(c *ControlClient) error { _, err := c.Retire(context.Background(), 0, CloseTeardown); return err },
	} {
		server, clientConn := net.Pipe()
		go func() {
			r := bufio.NewReader(server)
			_, _ = r.ReadString('\n')
			_, _ = server.Write([]byte("HELLO inst-1\n"))
			_, _ = r.ReadString('\n')
			_, _ = server.Write([]byte("ERR unknown request\n"))
			_ = server.Close()
		}()
		client, err := NewControlClient(context.Background(), clientConn, "inst-1")
		if err != nil {
			t.Fatal(err)
		}
		if err := call(client); !errors.Is(err, ErrUnsupported) {
			t.Fatalf("got %v, want ErrUnsupported", err)
		}
	}
}

func TestFrozenReadyError(t *testing.T) {
	c := &Counters{}
	path := bridgeSocketWith(t, c)
	c.Freeze(0)
	_, _, err := session(t, path, KindTCP, 1)
	var dial *DialError
	if !errors.As(err, &dial) || !dial.Frozen() || dial.Resuming() || dial.Closing() {
		t.Fatalf("session at a frozen gate: %v, want a frozen DialError", err)
	}
}

// A retired TCP session ends cleanly for both ends: the client reads a clean
// end and the guest reads EOF, never a reset.
func TestRetiredTCPSessionEndsClean(t *testing.T) {
	c := &Counters{}
	path := bridgeSocketWith(t, c)
	guestEOF := make(chan error, 1)
	port := tcpGuest(t, func(g net.Conn) {
		_, _ = g.Write([]byte("hello"))
		_, err := io.ReadAll(g)
		guestEOF <- err
	})
	_, r, err := session(t, path, KindTCP, port)
	if err != nil {
		t.Fatal(err)
	}
	frames := NewFrameReader(r)
	buf := make([]byte, 5)
	if _, err := io.ReadFull(frames, buf); err != nil || string(buf) != "hello" {
		t.Fatalf("client read %q, %v", buf, err)
	}
	if n, err := c.Retire(context.Background(), 0, CloseTeardown); err != nil || n != 1 {
		t.Fatalf("Retire = %d, %v", n, err)
	}
	if rest, err := io.ReadAll(frames); err != nil || len(rest) != 0 {
		t.Fatalf("client read %q, %v; want a clean end", rest, err)
	}
	select {
	case err := <-guestEOF:
		if err != nil {
			t.Fatalf("guest read: %v, want EOF", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("guest never saw the session end")
	}
	waitFor(t, func() bool { return !c.Snapshot().Busy() })
}

// TestPropertyNeverFrozenWithOpenWork races workers against a vmmd that
// freezes, thaws and reopens. Admitted work must never overlap a freeze;
// work refused at the frozen gate is the gateway's wake, not a violation.
func TestPropertyNeverFrozenWithOpenWork(t *testing.T) {
	for seed := range uint64(40) {
		rng := rand.New(rand.NewPCG(seed, 3))
		workers, rounds := 2+rng.IntN(6), 50+rng.IntN(100)
		c := &Counters{ResumeWait: time.Minute}
		var frozen atomic.Bool
		var violations, refused atomic.Int64
		ctx, cancel := context.WithCancel(context.Background())
		var wg sync.WaitGroup
		for w := range workers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := rand.New(rand.NewPCG(seed, uint64(w)+2))
				for range rounds {
					admit := c.AdmitRequest
					if r.IntN(2) == 0 {
						admit = c.AdmitSession
					}
					end, err := admit(ctx)
					if errors.Is(err, ErrFrozen) {
						refused.Add(1)
						continue
					}
					if err != nil {
						violations.Add(1)
						return
					}
					if frozen.Load() {
						violations.Add(1)
					}
					if r.IntN(3) == 0 {
						time.Sleep(time.Duration(r.IntN(50)) * time.Microsecond)
					}
					if frozen.Load() {
						violations.Add(1)
					}
					end()
				}
			}()
		}
		vmmdDone := make(chan struct{})
		go func() {
			defer close(vmmdDone)
			r := rand.New(rand.NewPCG(seed, 99))
			for ctx.Err() == nil {
				// Sometimes from a quiet gate, as fcvm.Freeze after a quiet
				// pause's resume.
				if r.IntN(2) == 0 && c.Quiesce(0) {
					c.Open()
				}
				if c.Freeze(0) {
					frozen.Store(true)
					time.Sleep(time.Duration(r.IntN(30)) * time.Microsecond)
					frozen.Store(false) // thaw, then reopen
					c.Open()
				}
				time.Sleep(time.Duration(r.IntN(20)) * time.Microsecond)
			}
		}()
		wg.Wait()
		cancel()
		<-vmmdDone
		c.Open()
		if n := violations.Load(); n != 0 {
			t.Fatalf("seed %d: %d admitted requests or sessions overlapped a freeze", seed, n)
		}
		if s := c.Snapshot(); s.Busy() {
			t.Fatalf("seed %d: counters %+v after every worker ended", seed, s)
		}
	}
}
