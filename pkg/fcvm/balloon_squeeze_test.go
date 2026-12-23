// adr: 20261205174347 — an idle sandbox session's balloon is squeezed to the
// guest's free memory and page cache before its freeze and always deflated
// again; a VM without balloon statistics is left alone.
package fcvm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBalloonAPI is Firecracker's balloon API: PATCH /balloon sets the
// target, and each GET /balloon/statistics moves the guest's balloon fillStep
// MiB towards it.
type fakeBalloonAPI struct {
	mu        sync.Mutex
	noStats   bool
	noReport  bool
	freeMiB   int64
	cacheMiB  int64
	shmemMiB  int64 // part of cacheMiB the guest cannot free
	fillStep  int
	target    int
	actual    int
	patches   []int
	statsGets int
}

func (f *fakeBalloonAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodPatch && r.URL.Path == "/balloon":
		var body struct {
			AmountMiB int `json:"amount_mib"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.target = body.AmountMiB
		f.patches = append(f.patches, body.AmountMiB)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodGet && r.URL.Path == "/balloon/statistics":
		f.statsGets++
		if f.noStats {
			http.Error(w, `{"fault_message":"Statistics are not enabled"}`, http.StatusBadRequest)
			return
		}
		switch {
		case f.actual < f.target:
			f.actual = min(f.target, f.actual+f.fillStep)
		case f.actual > f.target:
			f.actual = max(f.target, f.actual-f.fillStep)
		}
		st := map[string]any{"target_mib": f.target, "actual_mib": f.actual}
		if !f.noReport {
			st["free_memory"] = f.freeMiB << 20
			st["disk_caches"] = f.cacheMiB << 20
			st["available_memory"] = (f.freeMiB + f.cacheMiB - f.shmemMiB) << 20
		}
		_ = json.NewEncoder(w).Encode(st)
	default:
		http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
	}
}

func (f *fakeBalloonAPI) patchList() []int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.patches)
}

// squeezeVMM is a JailerVMM whose instance "sandbox-a" talks to api.
func squeezeVMM(t *testing.T, api *fakeBalloonAPI) *JailerVMM {
	t.Helper()
	srv := httptest.NewServer(api)
	t.Cleanup(srv.Close)
	addr := strings.TrimPrefix(srv.URL, "http://")
	client := &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", addr)
		},
	}}
	return &JailerVMM{clients: map[string]*http.Client{"sandbox-a": client}}
}

func shortSqueezeBudgets(t *testing.T) {
	t.Helper()
	inflate, deflate, poll := squeezeInflateBudget, squeezeDeflateBudget, squeezePoll
	squeezeInflateBudget, squeezeDeflateBudget, squeezePoll = 300*time.Millisecond, 200*time.Millisecond, 5*time.Millisecond
	t.Cleanup(func() { squeezeInflateBudget, squeezeDeflateBudget, squeezePoll = inflate, deflate, poll })
}

func TestSqueezeGuestMemory(t *testing.T) {
	shortSqueezeBudgets(t)
	for _, tc := range []struct {
		name        string
		api         *fakeBalloonAPI
		wantErr     error
		wantPatches []int
		wantTarget  int
		wantReached int
	}{
		{
			// 500 free + 370 cache - 64 headroom.
			name: "worked session", api: &fakeBalloonAPI{freeMiB: 500, cacheMiB: 370, fillStep: 300},
			wantPatches: []int{806, 0}, wantTarget: 806, wantReached: 806,
		},
		{
			// 300 MB of the cache is tmpfs: 500 + 370 - 300 - 64.
			name: "tmpfs is not reclaimable", api: &fakeBalloonAPI{freeMiB: 500, cacheMiB: 370, shmemMiB: 300, fillStep: 300},
			wantPatches: []int{506, 0}, wantTarget: 506, wantReached: 506,
		},
		{
			// The guest fills what it can; the squeeze still deflates.
			name: "guest never fills", api: &fakeBalloonAPI{freeMiB: 500, cacheMiB: 370},
			wantPatches: []int{806, 0}, wantTarget: 806,
		},
		{
			name: "too little to give", api: &fakeBalloonAPI{freeMiB: 60, cacheMiB: 50, fillStep: 300},
		},
		{
			name: "no statistics", api: &fakeBalloonAPI{noStats: true}, wantErr: ErrSqueezeUnavailable,
		},
		{
			name: "no report yet", api: &fakeBalloonAPI{noReport: true}, wantErr: ErrSqueezeUnavailable,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := tc.api
			rep, err := squeezeVMM(t, api).SqueezeGuestMemory(t.Context(), Lease{Instance: "sandbox-a"})
			if !errors.Is(err, tc.wantErr) || (tc.wantErr == nil && err != nil) {
				t.Fatalf("SqueezeGuestMemory error = %v, want %v", err, tc.wantErr)
			}
			if got := api.patchList(); !slices.Equal(got, tc.wantPatches) {
				t.Fatalf("balloon PATCHes = %v, want %v", got, tc.wantPatches)
			}
			if rep.TargetMiB != tc.wantTarget || rep.ReachedMiB != tc.wantReached {
				t.Fatalf("report = %+v, want target %d reached %d", rep, tc.wantTarget, tc.wantReached)
			}
		})
	}
}

// TestSqueezeDeflatesAfterCancel pins that a squeeze whose caller gave up
// still deflates: a balloon left inflated would hold the guest's memory.
func TestSqueezeDeflatesAfterCancel(t *testing.T) {
	shortSqueezeBudgets(t)
	api := &fakeBalloonAPI{freeMiB: 500, cacheMiB: 370}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(20*time.Millisecond, cancel)
	if _, err := squeezeVMM(t, api).SqueezeGuestMemory(ctx, Lease{Instance: "sandbox-a"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("SqueezeGuestMemory after cancel = %v, want context.Canceled", err)
	}
	if got := api.patchList(); !slices.Equal(got, []int{806, 0}) {
		t.Fatalf("balloon PATCHes = %v, want [806 0]", got)
	}
}

func TestWithSandboxBalloonStats(t *testing.T) {
	balloon := func() VMConfig { return VMConfig{Balloon: &Balloon{DeflateOnOOM: true, FreePageReporting: true}} }
	for _, tc := range []struct {
		name     string
		squeeze  bool
		instance string
		cfg      VMConfig
		want     int
	}{
		{name: "sandbox session", squeeze: true, instance: "sandbox-x", cfg: balloon(), want: sandboxBalloonStatsIntervalS},
		{name: "squeeze off", instance: "sandbox-x", cfg: balloon()},
		{name: "app VM", squeeze: true, instance: "app-x", cfg: balloon()},
		{name: "no balloon", squeeze: true, instance: "sandbox-x", cfg: VMConfig{}, want: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := (&JailerVMM{}).WithSandboxBalloonSqueeze(tc.squeeze).withSandboxBalloonStats(Lease{Instance: tc.instance}, tc.cfg)
			if tc.want < 0 {
				if got.Balloon != nil {
					t.Fatalf("balloon attached: %+v", got.Balloon)
				}
				return
			}
			if got.Balloon.StatsPollingIntervalS != tc.want {
				t.Fatalf("stats interval = %d, want %d", got.Balloon.StatsPollingIntervalS, tc.want)
			}
			if tc.cfg.Balloon.StatsPollingIntervalS != 0 {
				t.Fatal("withSandboxBalloonStats changed the caller's balloon")
			}
		})
	}
}

// squeezingVMM is a freezingVMM that can squeeze.
type squeezingVMM struct {
	*freezingVMM
	squeezeErr error
	// during runs inside the squeeze.
	during func()
}

func (v *squeezingVMM) SqueezeGuestMemory(_ context.Context, l Lease) (BalloonSqueeze, error) {
	v.callsMu.Lock()
	v.calls = append(v.calls, "squeeze:"+l.Instance)
	v.callsMu.Unlock()
	if v.during != nil {
		v.during()
	}
	return BalloonSqueeze{TargetMiB: 800, ReachedMiB: 800, BeforeAnonBytes: 550 << 20, AfterAnonBytes: 140 << 20}, v.squeezeErr
}

func TestFreezeSqueezesBeforeThePause(t *testing.T) {
	for _, tc := range []struct {
		name       string
		squeeze    bool
		squeezeErr error
		wantCalls  []string
	}{
		{name: "squeeze and reclaim", squeeze: true, wantCalls: []string{"squeeze:f", "pause:f", "reclaim:f"}},
		{name: "squeeze unavailable", squeeze: true, squeezeErr: ErrSqueezeUnavailable, wantCalls: []string{"squeeze:f", "pause:f", "reclaim:f"}},
		{name: "squeeze fails", squeeze: true, squeezeErr: fmt.Errorf("boom"), wantCalls: []string{"squeeze:f", "pause:f", "reclaim:f"}},
		{name: "no squeeze asked", wantCalls: []string{"pause:f", "reclaim:f"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &squeezingVMM{freezingVMM: &freezingVMM{fakeVMM: &fakeVMM{}, resident: 90 << 20}, squeezeErr: tc.squeezeErr}
			m := newTestManager(&fakeRunner{}, v)
			if _, err := m.Wake(t.Context(), admissionWake("f")); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Destroy(context.Background(), "f") })
			rep, err := m.Freeze(t.Context(), "f", FreezeOptions{Squeeze: tc.squeeze, Reclaim: true})
			if err != nil {
				t.Fatalf("Freeze: %v", err)
			}
			if got := v.callList(); !slices.Equal(got, tc.wantCalls) {
				t.Fatalf("VMM calls = %v, want %v", got, tc.wantCalls)
			}
			if tc.squeeze != (rep.Squeeze.TargetMiB == 800) {
				t.Fatalf("report squeeze = %+v", rep.Squeeze)
			}
			if frozen, _ := m.FrozenState("f"); !frozen {
				t.Fatal("instance not frozen")
			}
		})
	}
}

// droppingVMM is a squeezingVMM whose guest can drop its page cache.
type droppingVMM struct {
	*squeezingVMM
	dropErr error
}

func (v *droppingVMM) DropGuestCaches(_ context.Context, l Lease) error {
	v.callsMu.Lock()
	v.calls = append(v.calls, "drop:"+l.Instance)
	v.callsMu.Unlock()
	return v.dropErr
}

// TestFreezeDropsCachesBeforeTheSqueeze pins amendment 5's order, and that
// no failed drop stops a freeze.
func TestFreezeDropsCachesBeforeTheSqueeze(t *testing.T) {
	all := []string{"drop:f", "squeeze:f", "pause:f", "reclaim:f"}
	for _, tc := range []struct {
		name      string
		drop      bool
		dropErr   error
		wantCalls []string
		wantTimed bool
	}{
		{name: "drop, squeeze, reclaim", drop: true, wantCalls: all, wantTimed: true},
		{name: "drop unavailable", drop: true, dropErr: ErrDropCachesUnavailable, wantCalls: all},
		{name: "drop fails", drop: true, dropErr: fmt.Errorf("boom"), wantCalls: all, wantTimed: true},
		{name: "no drop asked", wantCalls: all[1:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := &droppingVMM{squeezingVMM: &squeezingVMM{freezingVMM: &freezingVMM{fakeVMM: &fakeVMM{}, resident: 90 << 20}}, dropErr: tc.dropErr}
			m := newTestManager(&fakeRunner{}, v)
			if _, err := m.Wake(t.Context(), admissionWake("f")); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = m.Destroy(context.Background(), "f") })
			rep, err := m.Freeze(t.Context(), "f", FreezeOptions{DropCaches: tc.drop, Squeeze: true, Reclaim: true})
			if err != nil {
				t.Fatalf("Freeze: %v", err)
			}
			if got := v.callList(); !slices.Equal(got, tc.wantCalls) {
				t.Fatalf("VMM calls = %v, want %v", got, tc.wantCalls)
			}
			if tc.wantTimed != (rep.DropCaches > 0) {
				t.Fatalf("report drop = %v, want timed %v", rep.DropCaches, tc.wantTimed)
			}
			if frozen, _ := m.FrozenState("f"); !frozen {
				t.Fatal("instance not frozen")
			}
		})
	}
}

// TestFreezeRefusesForwardThatArrivesDuringTheDrop pins that a call arriving
// during the cache drop ends the freeze before the squeeze starts.
func TestFreezeRefusesForwardThatArrivesDuringTheDrop(t *testing.T) {
	act := newFakeQuietActivity()
	v := &arrivingDropVMM{droppingVMM: &droppingVMM{squeezingVMM: &squeezingVMM{freezingVMM: &freezingVMM{fakeVMM: &fakeVMM{}}}}}
	v.arrive = func() { act.set("f", 1, time.Now()) }
	m := newTestManager(&fakeRunner{}, v).WithFreeze(FreezeConfig{Activity: act})
	if _, err := m.Wake(t.Context(), admissionWake("f")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "f") })
	if _, err := m.Freeze(t.Context(), "f", FreezeOptions{DropCaches: true, Squeeze: true, Reclaim: true}); !errors.Is(err, ErrInstanceBusy) {
		t.Fatalf("Freeze = %v, want ErrInstanceBusy", err)
	}
	if got := v.callList(); !slices.Equal(got, []string{"drop:f"}) {
		t.Fatalf("VMM calls = %v, want only the drop", got)
	}
}

// arrivingDropVMM is a droppingVMM during whose drop a call arrives.
type arrivingDropVMM struct {
	*droppingVMM
	arrive func()
}

func (v *arrivingDropVMM) DropGuestCaches(ctx context.Context, l Lease) error {
	err := v.droppingVMM.DropGuestCaches(ctx, l)
	v.arrive()
	return err
}

// TestDropGuestCachesOnlySandboxSessions pins that an app VM's guest is
// never asked: it has no sandbox port.
func TestDropGuestCachesOnlySandboxSessions(t *testing.T) {
	if err := (&JailerVMM{}).DropGuestCaches(t.Context(), Lease{Instance: "app-x"}); !errors.Is(err, ErrDropCachesUnavailable) {
		t.Fatalf("DropGuestCaches(app) = %v, want ErrDropCachesUnavailable", err)
	}
}

// TestFreezeRefusesForwardThatArrivesDuringTheSqueeze pins that a request
// reaching the guest while the squeeze runs keeps it running.
func TestFreezeRefusesForwardThatArrivesDuringTheSqueeze(t *testing.T) {
	act := newFakeQuietActivity()
	v := &squeezingVMM{freezingVMM: &freezingVMM{fakeVMM: &fakeVMM{}}}
	v.during = func() { act.set("f", 1, time.Now()) }
	m := newTestManager(&fakeRunner{}, v).WithFreeze(FreezeConfig{Activity: act})
	if _, err := m.Wake(t.Context(), admissionWake("f")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "f") })
	if _, err := m.Freeze(t.Context(), "f", FreezeOptions{Squeeze: true, Reclaim: true}); !errors.Is(err, ErrInstanceBusy) {
		t.Fatalf("Freeze = %v, want ErrInstanceBusy", err)
	}
	if got := v.callList(); !slices.Equal(got, []string{"squeeze:f"}) {
		t.Fatalf("VMM calls = %v, want only the squeeze", got)
	}
	if frozen, _ := m.FrozenState("f"); frozen {
		t.Fatal("instance frozen with a forward in flight")
	}
}

// TestSqueezeRunning pins the running-session squeeze: it squeezes a running
// guest, leaves a frozen one alone, and yields to an operation in flight.
func TestSqueezeRunning(t *testing.T) {
	v := &squeezingVMM{freezingVMM: &freezingVMM{fakeVMM: &fakeVMM{}, resident: 90 << 20}}
	m := newTestManager(&fakeRunner{}, v)
	if _, err := m.Wake(t.Context(), admissionWake("f")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Destroy(context.Background(), "f") })

	rep, err := m.SqueezeRunning(t.Context(), "f")
	if err != nil || rep.TargetMiB != 800 {
		t.Fatalf("SqueezeRunning(running) = %+v, %v", rep, err)
	}
	if _, err := m.SqueezeRunning(t.Context(), "missing"); err == nil {
		t.Fatal("SqueezeRunning(missing) succeeded")
	}

	// Another operation holds the instance: the squeeze yields.
	_, _, flight, err := m.registerLiveInstanceFlight(t.Context(), "f")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.SqueezeRunning(t.Context(), "f"); !errors.Is(err, ErrInstanceBusy) {
		t.Fatalf("SqueezeRunning during another operation = %v, want ErrInstanceBusy", err)
	}
	m.finishInstanceFlight("f", flight)

	if _, err := m.Freeze(t.Context(), "f", FreezeOptions{}); err != nil {
		t.Fatal(err)
	}
	if rep, err := m.SqueezeRunning(t.Context(), "f"); err != nil || rep.TargetMiB != 0 {
		t.Fatalf("SqueezeRunning(frozen) = %+v, %v; want no squeeze", rep, err)
	}
	if got := v.callList(); !slices.Equal(got, []string{"squeeze:f", "pause:f"}) {
		t.Fatalf("VMM calls = %v, want one squeeze then the freeze's pause", got)
	}
}
