package state

import (
	"testing"
	"time"
)

// A project canary serves before its release is activated, so an aborted one
// has no activation receipt.
//
// adr: 20261225200000
func testReleaseOutcomesOfProjectCanary(t *testing.T, open func(*testing.T) Store) {
	outcomes := func(t *testing.T, f canaryStoreFixture) (candidateFailed []bool, baselineFailed bool) {
		t.Helper()
		query := ReleaseOutcomeQuery{From: time.Now().Add(-time.Hour), Until: time.Now().Add(time.Hour), Limit: 100}
		baseline := map[string]bool{}
		for i, app := range f.apps {
			query.AppIDs = append(query.AppIDs, app.ID)
			baseline[f.old[i].DeploymentID] = true
		}
		got, err := f.store.(ReleaseReportStore).ReleaseOutcomes(t.Context(), query)
		if err != nil {
			t.Fatal(err)
		}
		for _, o := range got {
			if baseline[o.DeploymentID] {
				baselineFailed = baselineFailed || o.FailedAt != nil
				continue
			}
			candidateFailed = append(candidateFailed, o.FailedAt != nil)
		}
		return candidateFailed, baselineFailed
	}
	want := func(t *testing.T, f canaryStoreFixture, when string, failed bool) {
		t.Helper()
		got, baseline := outcomes(t, f)
		if len(got) != len(f.apps) || got[0] != failed || got[1] != failed || baseline {
			t.Fatalf("%s: candidates failed = %v, baseline failed = %t; want %d candidates with failed = %t", when, got, baseline, len(f.apps), failed)
		}
	}
	regress := func(t *testing.T, f canaryStoreFixture) {
		t.Helper()
		for range 10 {
			if f.advance(t, true).Status == "rolled_back" {
				return
			}
		}
		t.Fatal("the canary was not stopped")
	}
	t.Run("aborted while it shared traffic", func(t *testing.T) {
		f := newCanaryStoreFixture(t, open(t))
		want(t, f, "while it runs", false)
		regress(t, f)
		want(t, f, "after the abort", true)
	})
	t.Run("rolled back after it took all traffic", func(t *testing.T) {
		f := newCanaryStoreFixture(t, open(t))
		for range 10 {
			if f.advance(t, false).Verification.Percent == 100 {
				break
			}
		}
		want(t, f, "at full traffic", false)
		regress(t, f)
		want(t, f, "after the rollback", true)
	})
}

func TestReleaseOutcomesOfProjectCanary(t *testing.T) {
	testReleaseOutcomesOfProjectCanary(t, func(*testing.T) Store { return NewMemStore() })
}
