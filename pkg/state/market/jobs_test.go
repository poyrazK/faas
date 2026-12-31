// adr: 20261224104108

package market_test

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/market"
	marketstore "github.com/onebox-faas/faas/pkg/state/market"
)

func TestJobsSettleFromTheirFinalState(t *testing.T) {
	for name, tc := range map[string]struct {
		state   string
		meters  map[string]int64
		charged int64
		running bool
		outcome string
	}{
		"completed":           {state: "completed", meters: map[string]int64{"pages": 7, "words": 900}, charged: 700, outcome: "succeeded"},
		"completed, no units": {state: "completed", outcome: "succeeded"},
		"over the maximum":    {state: "completed", meters: map[string]int64{"pages": 99}, charged: 1000, outcome: "succeeded"},
		"dead letter":         {state: "dead_letter", meters: map[string]int64{"pages": 7}, outcome: "failed"},
		"still running":       {state: "dispatching", meters: map[string]int64{"pages": 7}, running: true},
	} {
		t.Run(name, func(t *testing.T) {
			s, pool := open(t)
			ctx := t.Context()
			tm := shop(t, s, market.Price{Model: market.PerUnit, Millicents: 100, Unit: "pages", MaxUnitsPerCall: 10}, 5000, 5000)
			call, job := uuid.NewString(), uuid.NewString()
			if err := s.Reserve(ctx, call, tm, "", now, time.Minute); err != nil {
				t.Fatal(err)
			}
			if err := s.AttachJob(ctx, call, job, now.Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if owner, err := s.JobCall(ctx, job); err != nil || owner.ID != call {
				t.Fatalf("attached to %s, %v", owner, err)
			}
			if _, err := s.JobCall(ctx, uuid.NewString()); !errors.Is(err, marketstore.ErrNotFound) {
				t.Fatalf("another job serves a call: %v", err)
			}
			if _, err := pool.Exec(ctx, `INSERT INTO invocations (id,state,result) VALUES ($1,$2,'{"summary":"ok"}')`, job, tc.state); err != nil {
				t.Fatal(err)
			}
			if tc.meters != nil {
				if err := s.ReportJob(ctx, job, tc.meters, false); err != nil {
					t.Fatal(err)
				}
			}
			// The job keeps the reservation past the first expiry.
			if n, err := s.ReleaseExpired(ctx, now.Add(2*time.Minute), 10); err != nil || n != 0 {
				t.Fatalf("released %d, %v", n, err)
			}
			if _, err := s.Call(ctx, other, call, now); !errors.Is(err, marketstore.ErrNotFound) {
				t.Fatalf("another organization read the call: %v", err)
			}
			got, err := s.Call(ctx, org, call, now)
			if err != nil {
				t.Fatal(err)
			}
			if got.Running != tc.running || got.Outcome != tc.outcome || got.ChargedMillicents != tc.charged || (got.Result != nil) != (tc.outcome == "succeeded") {
				t.Fatalf("call %+v", got)
			}
			// Reading settled it, so the sweep finds nothing more.
			if n, err := s.SettleJobs(ctx, now, 10); err != nil || n != 0 {
				t.Fatalf("settled %d again, %v", n, err)
			}
			reserved := int64(0)
			if tc.running {
				reserved = 1000
			}
			wantBalance(t, s, 5000-tc.charged, reserved)
		})
	}
}

func TestSweepSettlesUnreadJobsAndRepeatsKeepTheFirstCall(t *testing.T) {
	s, pool := open(t)
	ctx := t.Context()
	tm := shop(t, s, perCall(1000), 5000, 5000)
	first, second, job := uuid.NewString(), uuid.NewString(), uuid.NewString()
	for _, call := range []string{first, second} {
		if err := s.Reserve(ctx, call, tm, "read", now, time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := s.AttachJob(ctx, call, job, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if owner, err := s.JobCall(ctx, job); err != nil || owner != (marketstore.ServedCall{ID: first, Tool: "read"}) {
			t.Fatalf("attached to %s, %v", owner, err)
		}
	}
	if _, err := s.Settle(ctx, second, marketstore.Result{Outcome: market.Platform}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.ReportJob(ctx, job, nil, true); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO invocations (id,state) VALUES ($1,'completed')`, job); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SettleJobs(ctx, now, 10); err != nil || n != 1 {
		t.Fatalf("settled %d, %v", n, err)
	}
	wantBalance(t, s, 4000, 0)
	if err := s.AttachJob(ctx, first, uuid.NewString(), now); !errors.Is(err, marketstore.ErrNotOpen) {
		t.Fatalf("a settled call took another job: %v", err)
	}
}

// A full queue refuses the first call after it named its job. The buyer's
// retry gets the job, and pays for it; once the job exists nobody else does.
func TestARetryTakesTheJobOfACallThatNeverStoredIt(t *testing.T) {
	s, pool := open(t)
	ctx := t.Context()
	tm := shop(t, s, perCall(1000), 5000, 5000)
	job := uuid.NewString()
	attach := func(want string) string {
		t.Helper()
		call := uuid.NewString()
		if err := s.Reserve(ctx, call, tm, "", now, time.Minute); err != nil {
			t.Fatal(err)
		}
		if err := s.AttachJob(ctx, call, job, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if want == "" {
			want = call
		}
		if owner, err := s.JobCall(ctx, job); err != nil || owner.ID != want {
			t.Fatalf("the job serves %s, want %s (%v)", owner, want, err)
		}
		return call
	}
	free := func(call string) {
		t.Helper()
		if _, err := s.Settle(ctx, call, marketstore.Result{Outcome: market.Platform}, now); err != nil {
			t.Fatal(err)
		}
	}
	free(attach(""))
	retry := attach("")
	if _, err := pool.Exec(ctx, `INSERT INTO invocations (id,state) VALUES ($1,'completed')`, job); err != nil {
		t.Fatal(err)
	}
	if n, err := s.SettleJobs(ctx, now, 10); err != nil || n != 1 {
		t.Fatalf("settled %d, %v", n, err)
	}
	free(attach(retry))
	wantBalance(t, s, 4000, 0)
}

func TestPersonalOrgAndPaidRoutes(t *testing.T) {
	s, pool := open(t)
	ctx := t.Context()
	if got, err := s.PersonalOrg(ctx, buyer); err != nil || got != org {
		t.Fatalf("personal organization %s, %v", got, err)
	}
	if _, err := s.PersonalOrg(ctx, seller); !errors.Is(err, marketstore.ErrNotFound) {
		t.Fatalf("an account without one: %v", err)
	}
	if used, err := s.HostInUse(ctx); err != nil || used {
		t.Fatalf("host in use without a listing: %v, %v", used, err)
	}
	tm := shop(t, s, perCall(1000), 0, 0)
	if used, err := s.HostInUse(ctx); err != nil || !used {
		t.Fatalf("host not in use with a listing: %v, %v", used, err)
	}
	content := func(raw string) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE market_listing_revisions SET content=$1::jsonb`, raw); err != nil {
			t.Fatal(err)
		}
	}
	paid := func(want int) {
		t.Helper()
		if got, err := s.PaidRoutes(ctx); err != nil || len(got) != want || want == 1 && got[0] != (marketstore.PaidRoute{AppID: app, Method: "POST", Path: "/v1"}) {
			t.Fatalf("paid routes %+v, %v; want %d", got, err, want)
		}
	}
	content(`{"method":"POST","path":"/v1"}`)
	paid(1)
	if err := s.Suspend(ctx, tm.ListingID, "review"); err != nil {
		t.Fatal(err)
	}
	paid(1)
	if err := s.LiftSuspension(ctx, tm.ListingID); err != nil {
		t.Fatal(err)
	}
	paid(0)
}
