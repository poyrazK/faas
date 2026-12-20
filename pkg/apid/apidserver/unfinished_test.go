package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// GET /v1/unfinished lists releases that have not gone live and staged ones,
// newest first, and leaves out serving, failed and deleted ones
// (ADR-20261219224215).
func TestUnfinishedListsReleasesInFlight(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.MustSeedApp(t, e, "unfinished-web")
	now := time.Now().UTC().Truncate(time.Second)
	gone := now
	for _, d := range []state.Deployment{
		{ID: strings.Repeat("a", 32), Status: state.DeployBuilding, CreatedAt: now.Add(-time.Minute)},
		{ID: strings.Repeat("b", 32), Status: state.DeployImaging, CreatedAt: now.Add(-3 * time.Hour)},
		{ID: strings.Repeat("c", 32), Status: state.DeployLive, CreatedAt: now},
		{ID: strings.Repeat("d", 32), Status: state.DeployFailed, CreatedAt: now},
		{ID: strings.Repeat("e", 32), Status: state.DeployBuilding, CreatedAt: now, DeletedAt: &gone},
		{ID: strings.Repeat("1", 32), Status: state.DeployLive, TrafficPercentExplicit: true, CreatedAt: now.Add(time.Minute)},
		// Staged before the release now serving: history, never promoted back.
		{ID: strings.Repeat("2", 32), Status: state.DeployLive, TrafficPercentExplicit: true, CreatedAt: now.Add(-10 * time.Minute)},
		// A named environment has its own promotion flow.
		{ID: strings.Repeat("3", 32), Status: state.DeployBuilding, Scope: "staging", CreatedAt: now},
	} {
		d.AppID, d.Kind, d.ImageDigest = app, state.DeploymentKindImage, "sha256:"+strings.Repeat("f", 64)
		if _, err := (*e.Store()).CreateDeployment(t.Context(), d); err != nil {
			t.Fatal(err)
		}
	}
	rec := e.Do(t, http.MethodGet, "/v1/unfinished", nil, nil)
	var out api.UnfinishedWork
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &out) != nil {
		t.Fatalf("GET /v1/unfinished: %d %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("unfinished work must not be cached")
	}
	if len(out.Items) != 3 || out.Truncated {
		t.Fatalf("items = %+v", out)
	}
	staged, building, stuck := out.Items[0], out.Items[1], out.Items[2]
	if staged.DeploymentID != strings.Repeat("1", 32) || staged.Status != "staged" || staged.Next.Action != api.UnfinishedActionPromote || !staged.Next.RequiresApproval {
		t.Fatalf("staged = %+v", staged)
	}
	if building.DeploymentID != strings.Repeat("a", 32) || building.App != "unfinished-web" || building.Kind != api.UnfinishedKindRelease ||
		building.Status != "building" || building.Next.Action != api.UnfinishedActionWait {
		t.Fatalf("building = %+v", building)
	}
	if stuck.DeploymentID != strings.Repeat("b", 32) || stuck.Next.Action != api.UnfinishedActionInspect {
		t.Fatalf("stuck = %+v", stuck)
	}
}

func TestUnfinishedIsEmptyWithNothingInProgress(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	rec := e.Do(t, http.MethodGet, "/v1/unfinished", nil, nil)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != `{"items":[]}` {
		t.Fatalf("GET /v1/unfinished: %d %s", rec.Code, rec.Body.String())
	}
}
