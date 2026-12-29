package main_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/api/canary"
)

// adr: 20261224150000 — the customer stage flags and what they combine with.
func TestCanaryAudienceFlags(t *testing.T) {
	const who = "customer:ref:acme, plan:pro,cohort:beta"
	safe, preset := true, ""
	flags := main.CanaryAudienceFlags(who, "2h")
	if err := main.ApplyCanaryAudience(flags, map[string]bool{"safe": true}, false, &safe, &preset); err != nil {
		t.Fatal(err)
	}
	// A safe rollout waits for 100%, which a stage of hours would hang.
	if safe || preset != api.DefaultReleaseCanaryPreset {
		t.Fatalf("safe=%v preset=%q", safe, preset)
	}
	spec := &api.CanaryPresetSpec{Preset: preset}
	if err := main.AddCanaryAudience(flags, spec); err != nil {
		t.Fatal(err)
	}
	if a := spec.Audience; a == nil || a.Duration != "2h" || !slices.Equal(a.Customers, []string{"ref:acme"}) ||
		!slices.Equal(a.Plans, []string{"pro"}) || !slices.Equal(a.Cohorts, []string{"beta"}) {
		t.Fatalf("audience = %+v", spec.Audience)
	}

	for _, tc := range []struct {
		name, who, duration, preset string
		explicit                    map[string]bool
		noTraffic                   bool
	}{
		{name: "duration alone", duration: "1h", explicit: map[string]bool{"canary-audience-for": true}},
		{name: "empty", explicit: map[string]bool{"canary-audience": true}},
		{name: "no traffic", who: who, noTraffic: true},
		{name: "traffic percent", who: who, explicit: map[string]bool{"traffic-percent": true}},
		{name: "all at once", who: who, preset: "none"},
	} {
		safe, preset := false, tc.preset
		if err := main.ApplyCanaryAudience(main.CanaryAudienceFlags(tc.who, tc.duration), tc.explicit, tc.noTraffic, &safe, &preset); err == nil {
			t.Errorf("%s: accepted", tc.name)
		}
	}
	for _, bad := range [][2]string{{"acme", ""}, {"user:1", ""}, {"customer:ref:", ""}, {"plan:pro,", ""}, {who, "1m"}, {who, "48h"}, {who, "soon"}} {
		if err := main.AddCanaryAudience(main.CanaryAudienceFlags(bad[0], bad[1]), &api.CanaryPresetSpec{Preset: "adaptive"}); err == nil {
			t.Errorf("%q for %q: accepted", bad[0], bad[1])
		}
	}
}

func TestCustomerStageIsNotShownAsNoTraffic(t *testing.T) {
	d := api.DeploymentResponse{CanaryTotalSteps: 5, RolloutState: "rolling_out",
		CanaryAudience: &canary.AudienceRequest{Audience: canary.Audience{Plans: []string{"pro"}}},
		RolloutHold: &api.RolloutDecision{Rule: api.RolloutRuleHoldInsufficient,
			Candidate: &api.RolloutDecisionSample{Requests: 7}, Stable: &api.RolloutDecisionSample{Requests: 900}}}
	var out strings.Builder
	main.RenderRolloutDecisions(&out, d)
	if got := out.String(); !strings.Contains(got, "at the customer stage (step 1/5)") || !strings.Contains(got, "7 of 20 requests from the chosen customers so far") {
		t.Fatalf("customer stage renders as:\n%s", got)
	}
	d.CanaryStep, d.TrafficPercent, d.RolloutHold = 2, 10, nil
	out.Reset()
	main.RenderRolloutDecisions(&out, d)
	if got := out.String(); !strings.Contains(got, "at 10% traffic (step 3/5)") {
		t.Fatalf("later stage renders as:\n%s", got)
	}
}
