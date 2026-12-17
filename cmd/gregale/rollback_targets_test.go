package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRollbackTargetsCLI(t *testing.T) {
	now := time.Now().UTC()
	until := now.Add(time.Hour)
	target := api.AppRollbackTarget{AppRollbackProtection: api.AppRollbackProtection{DeploymentID: checkTargetID, LayerBytes: 4096, AutomaticUntil: &until}, Revision: 41, Health: "healthy", Source: "promotion", ObservedAt: &now, Ready: true}
	list := api.AppRollbackTargets{AppID: "app", CurrentDeploymentID: checkCurrentID, CurrentRevision: 43, LastHealthyDeploymentID: checkTargetID, Targets: []api.AppRollbackTarget{target}}
	writes := 0
	check := newReadinessFixture(t)
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		write := json.NewEncoder(w).Encode
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop/rollbacks/targets":
			page := list
			if before := r.URL.Query().Get("before_revision"); before != "" {
				if before != "42" {
					t.Errorf("before_revision = %q", before)
				}
				page.Targets = []api.AppRollbackTarget{}
				page.NextBeforeRevision = 0
			}
			if cursor := r.URL.Query().Get("cursor"); cursor != "" {
				if cursor != "42:"+checkTargetID || r.URL.Query().Has("before_revision") {
					t.Errorf("cursor query = %q", r.URL.RawQuery)
				}
				page.Targets = []api.AppRollbackTarget{}
				page.NextCursor = ""
				page.NextBeforeRevision = 0
			}
			_ = write(page)
		case "GET /v1/apps/shop":
			_ = write(api.AppResponse{ID: "app", Slug: "shop"})
		case "POST /v1/apps/shop/rollbacks/protect":
			var req api.AppRollbackProtectionRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.TTLSeconds != 604800 || req.TargetDeploymentID != "v41" {
				t.Errorf("protection %+v", req)
			}
			writes++
			_ = write(api.AppRollbackProtection{DeploymentID: checkTargetID, LayerBytes: 4096, ManualUntil: &until})
		case "POST /v1/apps/shop/rollback":
			var req api.RollbackRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !req.LastHealthy || req.AcknowledgeReleases || req.TargetDeploymentID == nil || *req.TargetDeploymentID != checkTargetID || req.ExpectedCurrentDeploymentID == nil || *req.ExpectedCurrentDeploymentID != checkCurrentID {
				t.Errorf("rollback %+v", req)
			}
			writes++
			op := &api.RollbackOperation{ID: "33333333-3333-4333-8333-333333333333", AppID: "app", Scope: "default", TargetDeploymentID: checkTargetID, CurrentDeploymentID: checkCurrentID, CreatedAt: now, UpdatedAt: now, Status: "preparing"}
			_ = write(api.DeploymentResponse{ID: checkTargetID, AppID: "app", Scope: "default", RollbackOperation: op})
		default:
			check.ServeHTTP(w, r)
		}
	})
	run := func(ok bool, want string, args ...string) {
		t.Helper()
		code, out, stderr := runSwitchCLI(t, serve, append([]string{"rollback"}, args...)...)
		if ok != (code == 0) || !strings.Contains(out+stderr, want) {
			t.Fatalf("%q exit %d: %s %s", args, code, out, stderr)
		}
	}
	run(true, "last healthy", "targets", "shop")
	run(true, "automatic_until", "targets", "--app", "shop", "--json")
	list.NextBeforeRevision = 42
	run(true, "--before-revision 42", "targets", "shop")
	run(true, "No more rollback targets", "targets", "shop", "--before-revision", "42")
	list.NextCursor = "42:" + checkTargetID
	run(true, "--cursor "+list.NextCursor, "targets", "shop")
	run(true, "No more rollback targets", "targets", "shop", "--cursor", list.NextCursor)
	list.NextCursor, list.NextBeforeRevision = "", 0
	run(true, "Code rollback: passed", "check", "shop", "--last-healthy", "--expected-current", "v43")
	run(false, "expected", "shop", "--last-healthy", "--expected-current=v42")
	run(false, "--last-healthy", "shop", "--last-healthy", "--acknowledge-releases")
	run(false, "--last-healthy", "shop", "--last-healthy", "--to", "v41")
	run(false, "--ttl", "protect", "shop", "--to", "v41", "--ttl", "169h")
	list.Targets[0].Ready = false
	list.Targets[0].BlockerCode = api.CodeRollbackCrossesRelease
	run(false, api.CodeRollbackCrossesRelease, "shop", "--last-healthy")
	list.Targets[0] = target
	list.Targets[0].AutomaticUntil = &now
	run(false, "fresh", "check", "shop", "--last-healthy")
	list.Targets[0] = target
	list.LastHealthyDeploymentID = ""
	run(false, "no previous", "shop", "--last-healthy")
	if writes != 0 {
		t.Fatalf("unexpected mutations %d", writes)
	}
	list.LastHealthyDeploymentID = checkTargetID
	run(true, "manual_until", "protect", "shop", "--to", "v41", "--ttl", "168h", "--json")
	run(true, "preparing", "shop", "--last-healthy", "--reason", "test", "--json")
	if writes != 2 {
		t.Fatalf("writes %d", writes)
	}
}
