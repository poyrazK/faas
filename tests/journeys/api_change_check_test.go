package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestAPIChangeCheck deploys an app with an OpenAPI document and then removes
// an operation from it (ADR-20270101120000).
func TestAPIChangeCheck(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "api-change-check")
	slug := tg.app(t, "apicheck")
	s := newStory(t)
	source := func(t *testing.T, version string, paths ...string) string {
		t.Helper()
		dir := probeSource(t, version)
		doc := "openapi: 3.1.0\ninfo: {title: probe, version: '1'}\npaths:\n"
		for _, path := range paths {
			doc += "  " + path + ":\n    get:\n      responses:\n        200: {description: ok}\n"
		}
		if err := os.WriteFile(filepath.Join(dir, "openapi.yaml"), []byte(doc), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	check := func(t *testing.T, revision string) map[string]any {
		t.Helper()
		return object(t, tg.ok(t, time.Minute, "release", "api-changes", revision, "--app", slug).stdout)
	}

	if !s.step("first_release_has_nothing_to_break", func(t *testing.T) {
		tg.deploy(t, slug, "--path", source(t, "v1", "/", "/ready"))
		if got := check(t, "v1"); str(got, "status") != "first_release" || str(got, "document") != "openapi.yaml" {
			t.Fatalf("check of the first release: %s", compact(got))
		}
	}) {
		return
	}
	s.step("removed_route_is_reported_with_its_caller", func(t *testing.T) {
		if res := get(tg.appURL(slug) + "/ready"); res.status != http.StatusOK {
			t.Fatalf("GET /ready = %d %v", res.status, res.err)
		}
		tg.deploy(t, slug, "--path", source(t, "v2", "/"), "--rollout", "immediate")
		// Telemetry arrives in batches.
		eventually(t, "the removed route lists its call", 3*time.Minute, 10*time.Second, func() (bool, string) {
			got := check(t, "v2")
			changes := items(got, "changes")
			if str(got, "status") != "breaking" || len(changes) != 1 || str(changes[0], "kind") != "operation_removed" || str(changes[0], "path") != "/ready" {
				t.Fatalf("check of the second release: %s", compact(got))
			}
			return str(got, "callers_status") == "not_on_plan" || num(changes[0], "callers.requests") >= 1, compact(got)
		})
	})
	s.step("blocked_deploy_leaves_the_release_serving", func(t *testing.T) {
		tg.ok(t, time.Minute, "app", "update", slug, "--api-change-check", "block")
		res := tg.run(t, 5*time.Minute, "deploy", "--name", slug, "--path", source(t, "v3", "/other"), "--yes", "--wait")
		if res.exit == 0 || res.problemCode() != "api_changes_found" {
			t.Fatalf("deploy: exit %d, %s; want api_changes_found", res.exit, res.problem())
		}
		if left := tg.run(t, time.Minute, "release", "api-changes", "v3", "--app", slug); left.exit == 0 {
			t.Fatalf("the refused deploy left a release: %s", tail(string(left.stdout), 800))
		}
	})
	s.step("accepted_deploy_goes_on", func(t *testing.T) {
		tg.deploy(t, slug, "--path", source(t, "v3", "/other"), "--rollout", "immediate", "--accept-api-changes")
		if got := check(t, "v3"); str(got, "status") != "breaking" || got["accepted"] != true {
			t.Fatalf("check of the accepted release: %s", compact(got))
		}
	})
}
