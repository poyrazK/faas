// adr: 20261107122928 — amendment 6: the quiet pause delay schedd asks vmmd
// for on functions is hot runtime config (quiet_pause_after_ms), bounded by
// api.QuietPauseAfterMillisMin and api.QuietPauseAfterMillis.
package sched_test

import (
	"context"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestSetQuietPauseAfterMillisBounds(t *testing.T) {
	engine := sched.XNewEngine(t, state.NewMemStore(), &sched.FakeVMM{}, &sched.FakeNotifier{}, "1.10.0")
	for _, ms := range []int{0, api.QuietPauseAfterMillisMin, 1000, api.QuietPauseAfterMillis} {
		if err := engine.SetQuietPauseAfterMillis(ms); err != nil {
			t.Fatalf("SetQuietPauseAfterMillis(%d) = %v, want nil", ms, err)
		}
	}
	for _, ms := range []int{-1, 1, api.QuietPauseAfterMillisMin - 1, api.QuietPauseAfterMillis + 1} {
		if err := engine.SetQuietPauseAfterMillis(ms); err == nil {
			t.Fatalf("SetQuietPauseAfterMillis(%d) = nil, want an error", ms)
		}
	}
}

func TestWakeUsesHotQuietPauseDelay(t *testing.T) {
	for _, tc := range []struct {
		name string
		typ  state.AppType
		set  int
		want int64
	}{
		{name: "function, override", typ: state.AppTypeFunction, set: 250, want: 250},
		{name: "function, override cleared", typ: state.AppTypeFunction, set: 0, want: api.QuietPauseAfterMillis},
		{name: "service stays unpaused", typ: "", set: 250, want: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			store := state.NewMemStore()
			acct, err := store.CreateAccount(ctx, "u@example.com", api.PlanPro)
			if err != nil {
				t.Fatal(err)
			}
			app, err := store.CreateApp(ctx, state.App{AccountID: acct.ID, Slug: "quiet", Type: tc.typ,
				RAMMB: 256, MaxConcurrency: 4, IdleTimeoutS: 60})
			if err != nil {
				t.Fatal(err)
			}
			dep, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Kind: state.DeploymentKindImage,
				ImageDigest: "sha256:quiet", Status: state.DeployLive})
			if err != nil {
				t.Fatal(err)
			}
			vmm := &sched.FakeVMM{}
			engine := sched.XNewEngine(t, store, vmm, &sched.FakeNotifier{}, "1.10.0")
			// A previous value is replaced, and 0 clears it.
			if err := engine.SetQuietPauseAfterMillis(500); err != nil {
				t.Fatal(err)
			}
			if err := engine.SetQuietPauseAfterMillis(tc.set); err != nil {
				t.Fatal(err)
			}
			if _, err := engine.Wake(ctx, app.ID, dep.ID, "", ""); err != nil {
				t.Fatalf("Wake: %v", err)
			}
			if got := (*vmm.LastColdBootSpec()).QuietPauseAfterMS; got != tc.want {
				t.Fatalf("cold boot quiet_pause_after_ms = %d, want %d", got, tc.want)
			}
		})
	}
}
