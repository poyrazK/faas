// adr: 20261202210153
package main

import (
	"context"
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
