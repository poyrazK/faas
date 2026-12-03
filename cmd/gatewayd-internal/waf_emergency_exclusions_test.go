// adr: 20261202210153
package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// An app's WAF emergency rule exclusions reach the gateway with the app.
func TestResolveHostCarriesWAFEmergencyExclusions(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	app := seedApp(t, store, "waf-emergency-excl", api.PlanPro)
	if _, err := store.CreateDeployment(ctx, state.Deployment{AppID: app.ID, Status: state.DeployLive}); err != nil {
		t.Fatal(err)
	}
	router := pgRouter{store: store, appsSuffix: ".gregale.dev", deploySuffix: ".gregale.dev"}
	resolved, found, err := router.ResolveHost(ctx, app.Slug+".gregale.dev")
	if err != nil || !found || resolved.WAFEmergencyExclusions != nil {
		t.Fatalf("without exclusions: %v, found=%v, err=%v", resolved.WAFEmergencyExclusions, found, err)
	}
	for _, id := range []string{"GM-0007", "GM-0002"} {
		if _, err := store.AddAppWAFEmergencyExclusion(ctx, app.ID, id, "", api.EdgeWAFEmergencyRulesMax); err != nil {
			t.Fatal(err)
		}
	}
	resolved, found, err = router.ResolveHost(ctx, app.Slug+".gregale.dev")
	if err != nil || !found || !slices.Equal(resolved.WAFEmergencyExclusions, []string{"GM-0002", "GM-0007"}) {
		t.Fatalf("exclusions = %v, found=%v, err=%v", resolved.WAFEmergencyExclusions, found, err)
	}
}

type failingWAFEmergencyExclusions struct{}

func (failingWAFEmergencyExclusions) ListAppWAFEmergencyExclusions(context.Context, string) ([]state.AppWAFEmergencyExclusion, error) {
	return nil, errors.New("permission denied for table app_waf_emergency_exclusions")
}

func (failingWAFEmergencyExclusions) AddAppWAFEmergencyExclusion(context.Context, string, string, string, int) (bool, error) {
	return false, nil
}

func (failingWAFEmergencyExclusions) RemoveAppWAFEmergencyExclusion(context.Context, string, string) (bool, error) {
	return false, nil
}

// A failed exclusions read does not fail the app's resolve: the app is
// served and checked against every active rule.
func TestWAFEmergencyExclusionsReadFailureFailsSafe(t *testing.T) {
	if got := wafEmergencyExclusionsFrom(context.Background(), failingWAFEmergencyExclusions{}, "app-1"); got != nil {
		t.Fatalf("exclusions = %v, want none", got)
	}
}

// Emergency events are sampled per rule and app under a cap on them all,
// so a scan across many apps leaves room in the queue for customers' own
// rule events.
func TestSampleWAFEmergencyEventCapsShare(t *testing.T) {
	c := newEdgeRuleHitCounter()
	admitted := 0
	for app := range 1000 {
		for range edgeRuleEmergencyEventsPerRuleApp + 2 {
			if c.SampleWAFEmergencyEvent("rule", fmt.Sprint("app-", app)) {
				admitted++
			}
		}
	}
	if admitted != edgeRuleEmergencyEventsMax {
		t.Fatalf("admitted %d emergency events, want the cap %d", admitted, edgeRuleEmergencyEventsMax)
	}
	if !c.SampleEdgeRuleDetection("own-rule") {
		t.Fatal("a customer's own rule was refused after an emergency flood")
	}
	c.drainEvents()
	if !c.SampleWAFEmergencyEvent("rule", "app-0") {
		t.Fatal("the cap did not reset with the interval")
	}
}
