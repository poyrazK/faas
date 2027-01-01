// spec: §11 — no VM starts before the host ruleset holds its rules.
package fcvm

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/netns"
)

// gatedRenderer holds each load until release is closed and keeps the
// sources the ruleset it loaded names.
type gatedRenderer struct {
	fakeHostRenderer
	began   chan struct{}
	release chan struct{}
	loaded  map[netip.Addr]bool
	fail    func(call int) error
}

func (r *gatedRenderer) Render(ctx context.Context) error {
	r.mu.Lock()
	r.renderCalls++
	call := r.renderCalls
	r.mu.Unlock()
	if call == 1 {
		close(r.began)
	}
	<-r.release
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.fail != nil {
		if err := r.fail(call); err != nil {
			return err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.loaded = map[netip.Addr]bool{}
	for _, rule := range netns.ActiveHostPolicyForRender().SMTPAllowlistRules {
		r.loaded[rule.SourceIP] = true
	}
	return nil
}

func gatedManager(t *testing.T) (*Manager, *gatedRenderer) {
	t.Helper()
	old := *netns.ActiveHostPolicyForRender()
	t.Cleanup(func() { netns.SwapActiveHostPolicy(old) })
	m := newTestManager(&fakeRunner{}, &fakeVMM{})
	r := &gatedRenderer{began: make(chan struct{}), release: make(chan struct{})}
	m.SetHostRenderer(r)
	m.perAppAllowlist = map[string][]netip.Prefix{"app": {netip.MustParsePrefix("203.0.113.0/24")}}
	return m, r
}

func addLive(m *Manager, i int) netip.Addr {
	ip := netip.AddrFrom4([4]byte{10, 100, 0, byte(i + 2)})
	m.mu.Lock()
	m.live[fmt.Sprintf("instance-%d", i)] = &Instance{AppID: "app", Lease: Lease{HostIP: ip}}
	m.mu.Unlock()
	return ip
}

// waitJoined blocks until a load runs and another gathers callers.
func waitJoined(t *testing.T, m *Manager) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		m.hostRenders.mu.Lock()
		joined := m.hostRenders.next != nil
		m.hostRenders.mu.Unlock()
		if joined {
			time.Sleep(20 * time.Millisecond)
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("no update waited for the running load")
		}
	}
}

func TestHostRenderBurstSharesLoads(t *testing.T) {
	m, r := gatedManager(t)
	ctx := context.Background()
	first := make(chan error, 1)
	addLive(m, 0)
	go func() { first <- m.renderHostSMTPAllowlistRules(ctx, false) }()
	<-r.began
	var wg sync.WaitGroup
	for i := 1; i <= 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ip := addLive(m, i)
			if err := m.renderHostSMTPAllowlistRules(ctx, false); err != nil {
				t.Error(err)
			}
			r.mu.Lock()
			defer r.mu.Unlock()
			if !r.loaded[ip] {
				t.Errorf("start %d went on before its rules were loaded", i)
			}
		}()
	}
	waitJoined(t, m)
	close(r.release)
	wg.Wait()
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	// The first load, the shared one, and any for a goroutine that ran late.
	if r.renderCalls > 5 {
		t.Fatalf("21 updates took %d loads", r.renderCalls)
	}
}

func TestHostRenderFailureReachesItsBatchOnly(t *testing.T) {
	m, r := gatedManager(t)
	broken := errors.New("nft failed")
	r.fail = func(call int) error {
		if call == 1 {
			return broken
		}
		return nil
	}
	first, second := make(chan error, 1), make(chan error, 1)
	go func() { first <- m.renderHostSMTPAllowlistRules(context.Background(), false) }()
	<-r.began
	go func() { second <- m.renderHostSMTPAllowlistRules(context.Background(), false) }()
	waitJoined(t, m)
	close(r.release)
	if err := <-first; !errors.Is(err, broken) {
		t.Fatalf("first update: %v, want the load's failure", err)
	}
	if err := <-second; err != nil {
		t.Fatalf("second update: %v", err)
	}
}

// A start that is cancelled stops waiting and does not fail the others.
func TestHostRenderCancelledCaller(t *testing.T) {
	m, r := gatedManager(t)
	ctx, cancel := context.WithCancel(context.Background())
	gone, stays := make(chan error, 1), make(chan error, 1)
	go func() { gone <- m.renderHostSMTPAllowlistRules(ctx, false) }()
	<-r.began
	cancel()
	if err := <-gone; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled update: %v", err)
	}
	go func() { stays <- m.renderHostSMTPAllowlistRules(context.Background(), false) }()
	waitJoined(t, m)
	close(r.release)
	if err := <-stays; err != nil {
		t.Fatal(err)
	}
}

// One forced repair makes the load it shares a forced one.
func TestHostRenderBatchKeepsForce(t *testing.T) {
	var b hostRenderBatches
	began, release := make(chan struct{}), make(chan struct{})
	var forced []bool
	load := func(_ context.Context, force bool) error {
		if len(forced) == 0 {
			close(began)
		}
		forced = append(forced, force)
		<-release
		return nil
	}
	var wg sync.WaitGroup
	start := func(force bool) {
		wg.Add(1)
		go func() { defer wg.Done(); _ = b.run(context.Background(), force, load) }()
	}
	start(false)
	<-began
	start(true)
	start(false)
	time.Sleep(50 * time.Millisecond)
	close(release)
	wg.Wait()
	if len(forced) < 2 || forced[0] || !forced[1] {
		t.Fatalf("loads forced = %v, want the second forced", forced)
	}
}

// A failure would reach every caller of a shared load, so it is tried again;
// a caller alone in its load gets its own failure, as before.
func TestHostRenderRetriesSharedLoad(t *testing.T) {
	broken := errors.New("nft failed")
	for _, tc := range []struct {
		name             string
		callers, failing int
		wantLoads        int
		wantErr          error
	}{
		{"one failure is hidden from all", 5, 1, 2, nil},
		{"a lasting failure reaches all", 5, 9, 2, broken},
		{"a caller alone is not retried", 1, 1, 1, broken},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var b hostRenderBatches
			began, release := make(chan struct{}), make(chan struct{})
			go func() {
				_ = b.run(context.Background(), false, func(context.Context, bool) error {
					close(began)
					<-release
					return nil
				})
			}()
			<-began
			loads := 0
			load := func(context.Context, bool) error {
				loads++
				if loads <= tc.failing {
					return broken
				}
				return nil
			}
			errs := make(chan error, tc.callers)
			for range tc.callers {
				go func() { errs <- b.run(context.Background(), true, load) }()
			}
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
				b.mu.Lock()
				joined := b.next != nil && b.next.callers == tc.callers
				b.mu.Unlock()
				if joined {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("callers did not share a load")
				}
			}
			close(release)
			for range tc.callers {
				if err := <-errs; !errors.Is(err, tc.wantErr) {
					t.Errorf("err = %v, want %v", err, tc.wantErr)
				}
			}
			if loads != tc.wantLoads {
				t.Errorf("%d loads, want %d", loads, tc.wantLoads)
			}
		})
	}
}
