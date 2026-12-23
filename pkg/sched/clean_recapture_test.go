// adr: 20261115113000 — a park that finds no init snapshot on its node does
// not capture the used instance; the refresher recaptures a clean boot.

package sched_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

// usedInstance seeds an app with a live deployment and no snapshot, and a
// RUNNING instance on node, as a cold-boot wake leaves it.
func (f *refreshFixture) usedInstance(t *testing.T, node string, opts ...func(*state.App)) (state.App, state.Deployment, state.Instance) {
	t.Helper()
	acct, err := f.store.CreateAccount(f.ctx, uuid.NewString()+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	seed := state.App{AccountID: acct.ID, Slug: "app-" + uuid.NewString()[:8], RAMMB: 256, MaxConcurrency: 1, IdleTimeoutS: 60}
	for _, opt := range opts {
		opt(&seed)
	}
	app, err := f.store.CreateApp(f.ctx, seed)
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	dep, err := f.store.CreateDeployment(f.ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage, ImageDigest: "sha256:abc", Status: state.DeployLive})
	if err != nil {
		t.Fatalf("CreateDeployment: %v", err)
	}
	ins, err := f.store.CreateInstanceWithMode(f.ctx, app.ID, dep.ID, string(state.StateRunning), app.RAMMB, node, uuid.NewString(), string(state.InstanceModeNormal))
	if err != nil {
		t.Fatalf("CreateInstanceWithMode: %v", err)
	}
	return app, dep, ins
}

func TestCleanRecapture_ParkDestroysInsteadOfCapturing(t *testing.T) {
	f := newRefreshFixture(t)
	_, _, ins := f.usedInstance(t, f.nodeA.ID)

	if err := f.engine.Park(f.ctx, ins.ID); err != nil {
		t.Fatalf("Park: %v", err)
	}
	if _, snaps, destroys := f.boots.XBootCounts(); snaps != 0 || destroys != 1 {
		t.Fatalf("park snapshots %d, destroys %d; want the used instance destroyed, not captured", snaps, destroys)
	}
	got, err := f.store.InstanceByID(f.ctx, ins.ID)
	if err != nil || got.State != string(state.StateStopped) {
		t.Fatalf("instance = %s (err %v), want stopped", got.State, err)
	}
	if n := f.refresher.PendingCleanRecaptures(); n != 1 {
		t.Fatalf("pending recaptures = %d, want 1", n)
	}

	f.refresher.DrainCleanRecaptures(f.ctx)
	if cold, snaps, _ := f.boots.XBootCounts(); cold != 1 || snaps != 1 {
		t.Fatalf("recapture cold boots %d, snapshots %d; want one clean boot captured", cold, snaps)
	}
	if n := f.refresher.PendingCleanRecaptures(); n != 0 {
		t.Fatalf("pending recaptures after drain = %d, want 0", n)
	}
	// Invariant 4: the parked recapture holds no resident RAM.
	if ram := f.refresher.XResidentRAMForNode(f.nodeA.ID); ram != 0 {
		t.Fatalf("node a resident RAM after the recapture parked = %d MB, want 0", ram)
	}
}

func TestCleanRecapture_OffCapturesAtPark(t *testing.T) {
	f := newRefreshFixture(t)
	if err := f.refresher.SetCleanRecapture(api.SnapshotCleanRecaptureOff); err != nil {
		t.Fatal(err)
	}
	_, _, ins := f.usedInstance(t, f.nodeA.ID)
	if err := f.engine.Park(f.ctx, ins.ID); err != nil {
		t.Fatalf("Park: %v", err)
	}
	if _, snaps, _ := f.boots.XBootCounts(); snaps != 1 {
		t.Fatalf("park snapshots = %d, want the off switch to capture as before", snaps)
	}
	if n := f.refresher.PendingCleanRecaptures(); n != 0 {
		t.Fatalf("pending recaptures = %d, want none when off", n)
	}
}

func TestCleanRecapture_ReusesASnapshotOnTheNode(t *testing.T) {
	f := newRefreshFixture(t)
	app, _ := f.app(t, f.nodeA.ID, time.Hour, state.Snapshot{})
	deps, err := f.store.LiveDeployments(f.ctx, app.ID)
	if err != nil || len(deps) != 1 {
		t.Fatalf("LiveDeployments = %v, %v", deps, err)
	}
	ins, err := f.store.CreateInstanceWithMode(f.ctx, app.ID, deps[0].ID, string(state.StateRunning), app.RAMMB, f.nodeA.ID, uuid.NewString(), string(state.InstanceModeNormal))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.engine.Park(f.ctx, ins.ID); err != nil {
		t.Fatalf("Park: %v", err)
	}
	if n := f.refresher.PendingCleanRecaptures(); n != 0 {
		t.Fatalf("pending recaptures = %d, want reuse of the node's snapshot", n)
	}
	if _, snaps, _ := f.boots.XBootCounts(); snaps != 0 {
		t.Fatalf("park snapshots = %d, want reuse", snaps)
	}
}

func TestCleanRecapture_DefersWithoutHeadroom(t *testing.T) {
	f := newRefreshFixture(t)
	_, _, ins := f.usedInstance(t, f.nodeA.ID)
	if err := f.engine.Park(f.ctx, ins.ID); err != nil {
		t.Fatalf("Park: %v", err)
	}
	sched.XFillLedger(t, f.refresher, f.nodeA.ID, api.SnapshotRefreshMaxResidencyPercent)
	f.refresher.DrainCleanRecaptures(f.ctx)
	if cold, _, _ := f.boots.XBootCounts(); cold != 0 {
		t.Fatalf("booted %d recaptures without headroom", cold)
	}
	if n := f.refresher.PendingCleanRecaptures(); n != 1 {
		t.Fatalf("pending recaptures = %d, want the deferred request kept", n)
	}
}

// customerPark parks app the way `gregale park` does: apid flips the app to
// evicted_cold, then schedd's ParkApp tears its instances down.
func (f *refreshFixture) customerPark(t *testing.T, app state.App) {
	t.Helper()
	parked := state.AppEvictedCold
	if _, err := f.store.UpdateApp(f.ctx, app.ID, state.UpdateAppParams{Status: &parked}); err != nil {
		t.Fatalf("UpdateApp: %v", err)
	}
	if _, err := f.engine.ParkApp(f.ctx, app.ID); err != nil {
		t.Fatalf("ParkApp: %v", err)
	}
}

// 2026-11-30: an app parked with `gregale park` after every wake while its
// node held no init snapshot. Each park queued a clean recapture and the
// refresher dropped every one because the app was parked, so every wake
// cold-booted (3–13 s) until the next deploy. A customer park now recaptures;
// a preview, a parked deployment and a suspended account still drop it.
func TestCleanRecapture_ParkedApp(t *testing.T) {
	for _, tc := range []struct {
		name        string
		app         func(*state.App)
		parkReason  state.ParkReason
		suspend     bool
		wantCapture bool
	}{
		{name: "customer park recaptures", wantCapture: true},
		{name: "preview keeps its cold start", app: func(a *state.App) { a.PreviewOfSlug = "parent" }},
		{name: "liveness-parked deployment drops", parkReason: state.ParkReasonLivenessExhausted},
		{name: "suspended account drops", suspend: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefreshFixture(t)
			var opts []func(*state.App)
			if tc.app != nil {
				opts = append(opts, tc.app)
			}
			app, dep, _ := f.usedInstance(t, f.nodeA.ID, opts...)
			f.customerPark(t, app)
			if n := f.refresher.PendingCleanRecaptures(); n != 1 {
				t.Fatalf("pending recaptures after the park = %d, want 1", n)
			}
			if tc.parkReason != "" {
				if err := f.store.SetDeploymentParked(f.ctx, dep.ID, string(tc.parkReason), time.Now().UTC()); err != nil {
					t.Fatalf("SetDeploymentParked: %v", err)
				}
			}
			if tc.suspend {
				if err := f.store.UpdateAccountStatus(f.ctx, app.AccountID, state.AccountSuspended); err != nil {
					t.Fatalf("UpdateAccountStatus: %v", err)
				}
			}

			f.refresher.DrainCleanRecaptures(f.ctx)
			cold, snaps, _ := f.boots.XBootCounts()
			if got := cold == 1 && snaps == 1; got != tc.wantCapture {
				t.Fatalf("recapture cold boots %d, snapshots %d; want captured=%v", cold, snaps, tc.wantCapture)
			}
			if !tc.wantCapture && cold != 0 {
				t.Fatalf("recapture cold boots %d, want none", cold)
			}
			if n := f.refresher.PendingCleanRecaptures(); n != 0 {
				t.Fatalf("pending recaptures after drain = %d, want 0", n)
			}
		})
	}
}

// The recapture boots without the app lock. The reaper parks every parked
// app on each tick, and its park destroyed any COLD_BOOTING instance that is
// not a prime boot; the recapture's boot is spared and parks itself.
func TestCleanRecapture_ReaperSparesTheBootOfAParkedApp(t *testing.T) {
	f := newRefreshFixture(t)
	app, _, _ := f.usedInstance(t, f.nodeA.ID)
	f.customerPark(t, app)

	var acted int
	var parkErr error
	f.boots.SetColdBootHook(func() { acted, parkErr = f.engine.ParkApp(f.ctx, app.ID) })
	f.refresher.DrainCleanRecaptures(f.ctx)
	if parkErr != nil || acted != 0 {
		t.Fatalf("reaper park during the recapture boot acted on %d instances (err %v), want 0", acted, parkErr)
	}
	if cold, snaps, _ := f.boots.XBootCounts(); cold != 1 || snaps != 1 {
		t.Fatalf("recapture cold boots %d, snapshots %d; want one clean boot captured", cold, snaps)
	}
	if ram := f.refresher.XResidentRAMForNode(f.nodeA.ID); ram != 0 {
		t.Fatalf("node a resident RAM after the recapture parked = %d MB, want 0", ram)
	}
}

// 2026-12-21: a recapture held the app lock for its whole upload (65 s on
// production), so a customer's request waited behind it and got 202
// wake_in_progress after 30 s. The capture runs without the lock.
func TestCleanRecapture_WakeDoesNotWaitForTheCapture(t *testing.T) {
	f := newRefreshFixture(t)
	app, _, ins := f.usedInstance(t, f.nodeA.ID)
	if err := f.engine.Park(f.ctx, ins.ID); err != nil {
		t.Fatalf("Park: %v", err)
	}

	type wakeOutcome struct {
		res sched.WakeResult
		err error
	}
	woke := make(chan wakeOutcome, 1)
	waited := false
	f.boots.SetSnapshotHook(func() {
		go func() {
			res, err := f.engine.Wake(f.ctx, app.ID, "", "", sched.TriggerGateway)
			woke <- wakeOutcome{res, err}
		}()
		select {
		case out := <-woke:
			woke <- out
		case <-time.After(5 * time.Second):
			waited = true
		}
	})
	f.refresher.DrainCleanRecaptures(f.ctx)
	out := <-woke
	if waited {
		t.Fatal("a wake waited for the recapture's capture")
	}
	if out.err != nil {
		t.Fatalf("Wake during the capture: %v", out.err)
	}
	served, err := f.store.InstanceByID(f.ctx, out.res.InstanceID)
	if err != nil || served.State != string(state.StateRunning) || state.IsRefresh(served.Mode) {
		t.Fatalf("wake served by %s in mode %s (err %v), want a running normal instance", served.State, served.Mode, err)
	}
	if cold, snaps, _ := f.boots.XBootCounts(); cold != 2 || snaps != 1 {
		t.Fatalf("cold boots %d, snapshots %d; want the recapture and the wake booted, one capture", cold, snaps)
	}
	if n := f.refresher.PendingCleanRecaptures(); n != 0 {
		t.Fatalf("pending recaptures = %d, want 0", n)
	}
	// Only the serving instance still holds memory: its own reservation, and
	// nothing left of the recapture's on the node that captured.
	if ram, want := f.refresher.XResidentRAMForNode(served.NodeID), app.RAMMB+8; ram != want {
		t.Fatalf("resident RAM on the serving node = %d MB, want %d", ram, want)
	}
	if ram := f.refresher.XResidentRAMForNode(f.nodeA.ID); served.NodeID != f.nodeA.ID && ram != 0 {
		t.Fatalf("resident RAM left on the capturing node = %d MB, want 0", ram)
	}
}

// The capture runs without the app lock, so a deletion or the watchdog can
// retire the instance meanwhile. Neither waits for the upload, and the
// finished capture is neither parked nor published.
func TestCleanRecapture_RetiredDuringTheCapture(t *testing.T) {
	for _, tc := range []struct {
		name   string
		retire func(f *refreshFixture, appID, instanceID string) error
	}{
		{name: "app deleted", retire: func(f *refreshFixture, appID, instanceID string) error {
			if err := f.store.DeleteApp(f.ctx, appID); err != nil {
				return err
			}
			_, err := f.engine.ReconcileLifecycleInstance(f.ctx, instanceID)
			return err
		}},
		{name: "watchdog", retire: func(f *refreshFixture, appID, instanceID string) error {
			return f.engine.KillStuck(f.ctx, instanceID, appID, sched.StuckSnapshotTimeout)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRefreshFixture(t)
			notifier := &sched.FakeNotifier{}
			f.engine = sched.XNewEngine(t, f.store, f.vmm, notifier, "1.10.0")
			f.refresher = sched.NewSnapshotRefresher(f.engine, nil, nil)
			app, _, ins := f.usedInstance(t, f.nodeA.ID)
			if err := f.engine.Park(f.ctx, ins.ID); err != nil {
				t.Fatalf("Park: %v", err)
			}

			refreshID := ""
			retired := make(chan error, 1)
			f.boots.SetSnapshotHook(func() {
				instances, err := f.store.ListInstancesForApp(f.ctx, app.ID)
				if err != nil {
					retired <- err
					return
				}
				for _, candidate := range instances {
					if state.IsRefresh(candidate.Mode) {
						refreshID = candidate.ID
					}
				}
				done := make(chan error, 1)
				go func(id string) { done <- tc.retire(f, app.ID, id) }(refreshID)
				select {
				case err := <-done:
					retired <- err
				case <-time.After(5 * time.Second):
					retired <- errors.New("waited for the capture")
				}
			})
			f.refresher.DrainCleanRecaptures(f.ctx)
			if err := <-retired; err != nil {
				t.Fatalf("retire during the capture: %v", err)
			}
			got, err := f.store.InstanceByID(f.ctx, refreshID)
			if err != nil || got.State != string(state.StateStopped) {
				t.Fatalf("refresh instance = %s (err %v), want stopped", got.State, err)
			}
			if n := notifier.Count(db.NotifySnapshotWritten); n != 0 {
				t.Fatalf("the retired instance's capture was published %d times", n)
			}
			if ram := f.refresher.XResidentRAMForNode(f.nodeA.ID); ram != 0 {
				t.Fatalf("node a resident RAM = %d MB, want 0", ram)
			}
		})
	}
}

func TestCleanRecapture_SettingChecksItsValues(t *testing.T) {
	f := newRefreshFixture(t)
	if err := f.refresher.SetCleanRecapture("shadow"); err == nil {
		t.Fatal("shadow accepted")
	}
	if !f.refresher.CleanRecaptureEnabled() {
		t.Fatalf("default = off, want %s", api.DefaultSnapshotCleanRecapture)
	}
}

// adr: 20261116192126 — a managed cache's memory is its data. Its park
// captures the running VM whether or not a reusable init snapshot exists, and
// never queues a clean recapture.
func TestManagedCacheParkCapturesMemory(t *testing.T) {
	for _, withSnapshot := range []bool{true, false} {
		f := newRefreshFixture(t)
		var ins state.Instance
		var app state.App
		if withSnapshot {
			app, _ = f.app(t, f.nodeA.ID, time.Hour, state.Snapshot{})
			deps, err := f.store.LiveDeployments(f.ctx, app.ID)
			if err != nil || len(deps) != 1 {
				t.Fatalf("LiveDeployments = %v, %v", deps, err)
			}
			ins, err = f.store.CreateInstanceWithMode(f.ctx, app.ID, deps[0].ID, string(state.StateRunning), app.RAMMB, f.nodeA.ID, uuid.NewString(), string(state.InstanceModeNormal))
			if err != nil {
				t.Fatal(err)
			}
		} else {
			app, _, ins = f.usedInstance(t, f.nodeA.ID)
		}
		if _, err := f.store.CreateManagedValkeyCache(f.ctx, state.ManagedValkeyCache{
			AppID: app.ID, AccountID: app.AccountID, MemoryMB: 128, EvictionPolicy: "allkeys-lru",
		}); err != nil {
			t.Fatal(err)
		}
		if err := f.engine.Park(f.ctx, ins.ID); err != nil {
			t.Fatalf("withSnapshot=%v: Park: %v", withSnapshot, err)
		}
		if _, snaps, _ := f.boots.XBootCounts(); snaps != 1 {
			t.Fatalf("withSnapshot=%v: park snapshots = %d, want the cache's memory captured", withSnapshot, snaps)
		}
		if n := f.refresher.PendingCleanRecaptures(); n != 0 {
			t.Fatalf("withSnapshot=%v: pending recaptures = %d, want none for a cache", withSnapshot, n)
		}
	}
}
