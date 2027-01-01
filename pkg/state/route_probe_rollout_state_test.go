package state_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/db/pgtest"
	"github.com/onebox-faas/faas/pkg/state"
)

// setRolloutState moves a deployment's rollout to state without touching its
// traffic split, the way an aborted canary kept its split in production.
type setRolloutState func(t *testing.T, deploymentID, rolloutState string)

// adr: 847
func TestRouteProbeTargetsSkipEndedRolloutsMemStore(t *testing.T) {
	for _, ended := range []string{"aborted", "complete"} {
		t.Run(ended, func(t *testing.T) {
			s := state.NewMemStore()
			checkRouteProbeTargetsSkipEndedRollout(t, s, ended, func(t *testing.T, id, rolloutState string) {
				t.Helper()
				if err := s.SetDeploymentCanaryState(t.Context(), id, "balanced", 0, 4, time.Now().Add(-time.Hour), rolloutState); err != nil {
					t.Fatal(err)
				}
			})
		})
	}
}

// adr: 847
// Only "aborted": deployments_app_scope_live_uniq forbids a completed rollout
// beside its live predecessor, so Postgres cannot hold the "complete" case.
func TestRouteProbeTargetsSkipEndedRolloutsPostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	checkRouteProbeTargetsSkipEndedRollout(t, state.NewPgStore(pool), "aborted", func(t *testing.T, id, rolloutState string) {
		t.Helper()
		if _, err := pool.Exec(t.Context(), "UPDATE deployments SET rollout_state = $2 WHERE id = $1", id, rolloutState); err != nil {
			t.Fatal(err)
		}
	})
}

// checkRouteProbeTargetsSkipEndedRollout: a canary candidate that still
// carries traffic is a target of all three probe listers (ADR-847 opted-in
// routes, ADR-1446 default path, ADR-20261022082305 synthetic gates) while its
// rollout is pending or rolling out, and of none once the rollout ended.
// Before this rule, aborted canaries that kept their split were probed every
// minute and their instances never went idle (ADR-847 amendment 3).
func checkRouteProbeTargetsSkipEndedRollout(t *testing.T, s state.Store, ended string, set setRolloutState) {
	t.Helper()
	ctx := t.Context()
	account, app, stable, candidate := healthFixture(t, s)
	zero := int64(0)
	route := api.RouteHealthRoute{Method: "GET", Path: "/reports/{id}", Probe: &api.RouteHealthProbe{Path: "/reports/7"}}
	if _, err := s.(state.RouteHealthStore).SetRouteHealthGate(ctx, account.ID, app.ID, api.SetRouteHealthGateRequest{Mode: "report", ExpectedRevision: &zero, Routes: []api.RouteHealthRoute{route}}); err != nil {
		t.Fatal(err)
	}
	check, err := s.(state.SyntheticCheckStore).CreateSyntheticCheck(ctx, state.SyntheticCheck{AccountID: account.ID, AppID: app.ID, Name: "checkout",
		Method: "GET", Path: "/checkout", ExpectedStatus: 200, TimeoutMS: 5000, IntervalSeconds: 300, Enabled: true}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.(state.ReleaseGateStore).CreateReleaseGate(ctx, state.ReleaseGate{AccountID: account.ID, AppID: app.ID, Name: "checkout-probe",
		Kind: state.ReleaseGateSynthetic, SyntheticCheckID: check.ID, MinSamples: 6, CreatedBy: "user:test"}, 10, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	for _, inFlight := range []string{"pending", "rolling_out"} {
		set(t, candidate.ID, inFlight)
		got := probeTargetCandidates(ctx, t, s)
		for lister, ids := range got {
			if len(ids) != 1 || ids[0] != candidate.ID {
				t.Fatalf("rollout %s: %s targets = %v, want [%s] (stable %s)", inFlight, lister, ids, candidate.ID, stable.ID)
			}
		}
	}

	set(t, candidate.ID, ended)
	for lister, ids := range probeTargetCandidates(ctx, t, s) {
		if len(ids) != 0 {
			t.Fatalf("rollout %s: %s targets = %v, want none", ended, lister, ids)
		}
	}
}

// customerStage is a canary ladder that starts with chosen customers.
const customerStage = `[{"percent":0,"duration":"1h","audience":{"customers":["acme"]}},{"percent":10,"duration":"5m"},{"percent":100,"duration":"0s"}]`

// adr: 20261224150000 — a customer stage serves at 0% and is probed like any
// canary stage; a staged release at 0% is not.
func TestRouteProbeTargetsIncludeCustomerStageMemStore(t *testing.T) {
	s := state.NewMemStore()
	checkCustomerStageProbed(t, s, func(id, preset, stages string) {
		d := (*s.Deployments())[id]
		d.TrafficPercent, d.CanaryPreset, d.CanaryStages = 0, preset, []byte(stages)
		(*s.Deployments())[id] = d
	})
}

func TestRouteProbeTargetsIncludeCustomerStagePostgres(t *testing.T) {
	pool := pgtest.OpenMigrated(t)
	if err := db.MigrateUp(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	checkCustomerStageProbed(t, state.NewPgStore(pool), func(id, preset, stages string) {
		if _, err := pool.Exec(t.Context(), `UPDATE deployments SET traffic_percent = 0, traffic_percent_explicit = true, rollout_state = 'rolling_out',
			canary_preset = $2, canary_total_steps = 3, canary_stages = $3::jsonb WHERE id = $1`, id, preset, stages); err != nil {
			t.Fatal(err)
		}
	})
}

func checkCustomerStageProbed(t *testing.T, s state.Store, set func(id, preset, stages string)) {
	t.Helper()
	ctx := t.Context()
	account, app, _, candidate := healthFixture(t, s)
	zero := int64(0)
	route := api.RouteHealthRoute{Method: "GET", Path: "/reports/{id}", Probe: &api.RouteHealthProbe{Path: "/reports/7"}}
	if _, err := s.(state.RouteHealthStore).SetRouteHealthGate(ctx, account.ID, app.ID, api.SetRouteHealthGateRequest{Mode: "report", ExpectedRevision: &zero, Routes: []api.RouteHealthRoute{route}}); err != nil {
		t.Fatal(err)
	}
	check, err := s.(state.SyntheticCheckStore).CreateSyntheticCheck(ctx, state.SyntheticCheck{AccountID: account.ID, AppID: app.ID, Name: "checkout",
		Method: "GET", Path: "/checkout", ExpectedStatus: 200, TimeoutMS: 5000, IntervalSeconds: 300, Enabled: true}, 10)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.(state.ReleaseGateStore).CreateReleaseGate(ctx, state.ReleaseGate{AccountID: account.ID, AppID: app.ID, Name: "checkout-probe",
		Kind: state.ReleaseGateSynthetic, SyntheticCheckID: check.ID, MinSamples: 6, CreatedBy: "user:test"}, 10, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	stages := s.(state.CanaryAudienceStageReader)
	for _, tc := range []struct {
		name, preset, stages string
		want                 int
	}{
		{"customer stage", "custom", customerStage, 1},
		{"dark release", "custom", `[{"percent":0,"duration":"1h"},{"percent":10,"duration":"5m"},{"percent":100,"duration":"0s"}]`, 0},
	} {
		set(candidate.ID, tc.preset, tc.stages)
		for lister, ids := range probeTargetCandidates(ctx, t, s) {
			if len(ids) != tc.want {
				t.Errorf("%s: %s targets = %v, want %d", tc.name, lister, ids, tc.want)
			}
		}
		if active, err := stages.AppInCanaryAudienceStage(ctx, app.ID); err != nil || active != (tc.want == 1) {
			t.Errorf("%s: app in customer stage = %v, %v", tc.name, active, err)
		}
		if pg, ok := s.(*state.PgStore); ok {
			report, err := pg.GetRouteHealthReport(ctx, account.ID, app.ID, candidate.ID)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := json.Marshal(report)
			if blocked := strings.Contains(string(body), "candidate_not_in_flight"); blocked != (tc.want == 0) {
				t.Errorf("%s: route health not in flight = %v: %s", tc.name, blocked, body)
			}
		}
	}

	// The first recorded wait of the step starts an approval's timeout.
	set(candidate.ID, "custom", customerStage)
	holds, at := s.(state.RolloutHoldStartReader), time.Now().UTC().Truncate(time.Second).Add(time.Minute)
	if _, held, err := holds.FirstRolloutHoldAt(ctx, candidate.ID, api.RolloutRuleHoldAwaitingApproval); err != nil || held {
		t.Fatalf("held before any wait: %v, %v", held, err)
	}
	for _, when := range []time.Time{at, at.Add(2 * api.RolloutHoldRefreshInterval)} {
		decision, _ := json.Marshal(api.ManualRolloutDecision(api.RolloutRuleHoldAwaitingApproval, "waiting", 0, 0, when))
		if recorded, _, err := s.(state.RolloutDecisionStore).RecordRolloutHold(ctx, state.RolloutHoldParams{DeploymentID: candidate.ID,
			Rule: api.RolloutRuleHoldAwaitingApproval, Decision: decision, Actor: "test", At: when}); err != nil || !recorded {
			t.Fatalf("record hold: %v, %v", recorded, err)
		}
	}
	if first, held, err := holds.FirstRolloutHoldAt(ctx, candidate.ID, api.RolloutRuleHoldAwaitingApproval); err != nil || !held || !first.Equal(at) {
		t.Fatalf("first hold = %v, %v, %v; want %v", first, held, err, at)
	}
}

// probeTargetCandidates returns each probe lister's candidate IDs.
func probeTargetCandidates(ctx context.Context, t *testing.T, s state.Store) map[string][]string {
	t.Helper()
	out := map[string][]string{"route": {}, "default": {}, "synthetic": {}}
	routes, err := s.(state.RouteProbeStore).ListRouteProbeTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range routes {
		out["route"] = append(out["route"], tg.CandidateID)
	}
	defaults, err := s.(state.DefaultRouteProbeStore).ListDefaultRouteProbeTargets(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range defaults {
		out["default"] = append(out["default"], tg.CandidateID)
	}
	synthetic, err := s.(state.ReleaseGateProbeStore).ListSyntheticGateProbeTargets(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, tg := range synthetic {
		out["synthetic"] = append(out["synthetic"], tg.CandidateID)
	}
	return out
}
