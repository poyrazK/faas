package journeys

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestOldTabProtection opens a tab on v1, deploys v2 and checks what the tab
// still gets (ADR-20261225160000): its own script, and Next.js's own requests
// from v1; page loads, API calls and unknown files from v2. A Next.js build
// carries its deployment ID.
func TestOldTabProtection(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	skipHidden(t, hiddenCapabilities(t, tg), "old-tab-protection")
	slug := tg.app(t, "old-tab")
	source := func(version string) string {
		src := fixtureSource(t, "old-tab-web")
		if err := os.WriteFile(filepath.Join(src, "version.txt"), []byte(version+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return src
	}
	script := map[string]string{"Sec-Fetch-Dest": "script"}
	s := newStory(t)

	var base, oldID string
	s.step("turn_it_on", func(t *testing.T) {
		receipt := tg.deploy(t, slug, "--path", source("v1"))
		if base = strings.TrimRight(str(receipt, "app_url"), "/"); base == "" {
			base = tg.appURL(slug)
		}
		app := object(t, tg.ok(t, time.Minute, "app", slug, "--max-concurrency", "2", "--old-tab-protection").stdout)
		if app["old_tab_protection"] != true || num(app, "revision_pin_ttl_seconds") != 86400 {
			t.Fatalf("app = %s", compact(app))
		}
		eventually(t, "responses name their release", 2*time.Minute, 2*time.Second, func() (bool, string) {
			r := get(base + "/")
			oldID = r.header.Get("X-Gregale-Revision")
			return r.status == http.StatusOK && oldID != "", r.String()
		})
	})
	s.step("deploy_v2", func(t *testing.T) {
		tg.deploy(t, slug, "--path", source("v2"), "--rollout", "immediate")
		expectVersion(t, base, "v2", 3*time.Minute)
	})
	s.check("old_tab_gets_its_script", func(t *testing.T) {
		eventually(t, "v1's script loads", time.Minute, 2*time.Second, func() (bool, string) {
			r := fetch(http.MethodGet, base+"/assets/app-v1.js", script)
			return r.status == http.StatusOK && strings.Contains(string(r.body), `"v1"`) && r.header.Get("X-Gregale-Revision") == oldID, r.String()
		})
		if r := fetch(http.MethodGet, base+"/assets/app-v2.js", script); r.status != http.StatusOK || !strings.Contains(string(r.body), `"v2"`) {
			t.Fatalf("v2's script: %s", r)
		}
	})
	s.check("next_requests_follow_the_tab", func(t *testing.T) {
		if seen := servedVersions(base, 5, map[string]string{"X-Deployment-Id": oldID}); seen["v1"] != 5 {
			t.Fatalf("requests with v1's ID were served %v", seen)
		}
	})
	s.check("everything_else_gets_v2", func(t *testing.T) {
		if seen := servedVersions(base, 5, nil); seen["v2"] != 5 {
			t.Fatalf("page loads were served %v", seen)
		}
		if r := get(base + "/assets/app-v1.js"); r.status != http.StatusNotFound {
			t.Fatalf("v1's script without a browser: %s", r)
		}
		if r := fetch(http.MethodGet, base+"/assets/app-v0.js", script); r.status != http.StatusNotFound || !strings.HasPrefix(string(r.body), "v2") {
			t.Fatalf("a script no release has: %s", r)
		}
	})
	s.check("next_build_carries_its_id", func(t *testing.T) {
		next := tg.app(t, "old-tab-next")
		src := fixtureSource(t, "nextjs-standalone")
		tg.deploy(t, next, "--path", src)
		tg.ok(t, time.Minute, "app", next, "--max-concurrency", "2", "--old-tab-protection")
		tg.deploy(t, next, "--path", src, "--rollout", "immediate")
		eventually(t, "the page's files name its release", 3*time.Minute, 5*time.Second, func() (bool, string) {
			r := get(tg.appURL(next) + "/")
			id := r.header.Get("X-Gregale-Revision")
			return id != "" && strings.Contains(string(r.body), "dpl="+id), "revision " + id + ": " + tail(string(r.body), 400)
		})
	})
}
