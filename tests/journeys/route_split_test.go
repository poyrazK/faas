package journeys

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// routeSplitMinutes is how many wall-clock minutes the journey drives the
// app. The detector wants at least 3 memory peaks, 80% of them on one route,
// and that route in at most 30% of the app's active minutes
// (ADR-20261121170000 amendment 1): /grow runs in 3 of 12.
const routeSplitMinutes = 12

// TestRouteSplit moves a memory-heavy route of an app to its own app with
// the CLI and undoes it (ADR-20261121170000 amendments 2, 3 and 6). The
// probe's /grow retains 256 MB in 3 of 12 minutes while / is called every
// minute; `app scale --suggest` must name /grow, `--apply-split` must move it
// to a new app that serves it on the app's own URL, the new app must not
// answer on its own URL, and `--undo-split` must bring /grow back and delete
// the new app. Peaks are recorded only while the route_resource_peaks
// platform flag is on for the account.
func TestRouteSplit(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug, base := tg.deployProbe(t, "split")
	var splitID, routeApp string
	// Registered after the app's own cleanup, so it runs first: a split left
	// behind by a failed step is undone (deleting its route's app) before
	// the app goes.
	t.Cleanup(func() {
		if splitID != "" && !(tg.keep && t.Failed()) {
			if res := tg.run(t, 2*time.Minute, "app", "scale", slug, "--suggest", "--undo-split", splitID); res.exit != 0 {
				t.Logf("warning: could not undo split %s: %s", splitID, res.problem())
			}
		}
		if routeApp != "" && !(tg.keep && t.Failed()) {
			if res := tg.run(t, 2*time.Minute, "app", "delete", routeApp, "--yes"); res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
				t.Logf("warning: could not delete the route's app %s: %s", routeApp, res.problem())
			}
		}
	})
	s := newStory(t)

	if !s.step("heavy_route_traffic", func(t *testing.T) { driveRouteSplitTraffic(t, base) }) {
		return
	}
	if !routeResourcesRecorded(t, tg, slug) {
		t.Skip("no resource minutes recorded for the app: route resource peaks are not released to this account (platform flag route_resource_peaks)")
	}
	s.step("suggests_the_heavy_route", func(t *testing.T) {
		eventually(t, "a split of /grow suggested", 6*time.Minute, 20*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "app", "scale", slug, "--suggest", "--since", "1h")
			if res.exit != 0 {
				return false, res.problem()
			}
			doc := object(t, res.stdout)
			if !strings.Contains(str(doc, "split.route"), "/grow") {
				return false, fmt.Sprintf("no /grow split yet (resource minutes %s, memory peaks %s): %s",
					str(doc, "resource_minutes"), str(doc, "high_memory_minutes"), tail(string(res.stdout), 600))
			}
			return true, ""
		})
	})
	s.step("apply_split", func(t *testing.T) {
		split := object(t, tg.ok(t, 2*time.Minute, "app", "scale", slug, "--suggest", "--since", "1h", "--apply-split").stdout)
		splitID, routeApp = str(split, "id"), str(split, "target_slug")
		if splitID == "" || routeApp == "" || !strings.Contains(str(split, "route"), "/grow") {
			t.Fatalf("apply printed no split of /grow: %s", compact(split))
		}
		eventually(t, "the split done", 10*time.Minute, 10*time.Second, func() (bool, string) {
			split, ok := routeSplitByID(t, tg, slug, splitID)
			switch phase := str(split, "phase"); {
			case !ok:
				return false, "split not listed"
			case phase == "rolled_back" || phase == "undone":
				t.Fatalf("split ended %s: %s", phase, compact(split))
			case phase != "done":
				return false, "phase " + phase
			}
			return true, ""
		})
	})
	s.check("route_served_by_the_route_app", func(t *testing.T) {
		expectGrowServedBy(t, tg, base, routeApp, slug)
	})
	s.check("other_paths_stay", func(t *testing.T) {
		if r := get(base + "/"); r.status != http.StatusOK {
			t.Fatalf("GET / after the split: %s", r)
		}
	})
	s.check("route_app_not_served_directly", func(t *testing.T) {
		// The block rule answers 403 ip_denied; a gateway with the route-only
		// mark (amendment 6) answers 404 before any rule runs.
		r := get(tg.appURL(routeApp) + "/grow?mb=1")
		if r.status != http.StatusForbidden && r.status != http.StatusNotFound {
			t.Fatalf("the route's app answered on its own URL: %s", r)
		}
	})
	s.step("undo_split", func(t *testing.T) {
		tg.ok(t, 2*time.Minute, "app", "scale", slug, "--suggest", "--undo-split", splitID)
		eventually(t, "the split undone", 10*time.Minute, 10*time.Second, func() (bool, string) {
			split, _ := routeSplitByID(t, tg, slug, splitID)
			return str(split, "phase") == "undone", "phase " + str(split, "phase")
		})
		splitID = ""
	})
	s.check("route_back_on_the_app", func(t *testing.T) {
		expectGrowServedBy(t, tg, base, slug, routeApp)
	})
	s.check("route_app_deleted", func(t *testing.T) {
		eventually(t, "the route's app deleted", 3*time.Minute, 10*time.Second, func() (bool, string) {
			res := tg.run(t, time.Minute, "app", "get", routeApp)
			if res.exit != 0 && strings.Contains(res.problem(), "not_found") {
				return true, ""
			}
			return str(objectOrNil(res.stdout), "status") == "deleted", "app get: " + res.problem() + " " + tail(string(res.stdout), 300)
		})
		routeApp = ""
	})
}

// driveRouteSplitTraffic calls / once a minute for routeSplitMinutes and, in
// three of those minutes, has /grow retain 256 MB, released the next minute
// so each /grow minute is a fresh rise.
func driveRouteSplitTraffic(t *testing.T, base string) {
	t.Helper()
	grow := map[int]bool{1: true, 5: true, 9: true}
	for minute := range routeSplitMinutes {
		// Start each slot a few seconds into a wall-clock minute, as the
		// platform buckets resources and routes by minute.
		next := time.Now().Truncate(time.Minute).Add(time.Minute + 5*time.Second)
		time.Sleep(time.Until(next))
		if r := get(base + "/"); r.status != http.StatusOK {
			t.Fatalf("GET / in minute %d: %s", minute, r)
		}
		switch {
		case grow[minute]:
			for range 2 {
				if r := get(base + "/grow?mb=128"); r.status != http.StatusOK {
					t.Fatalf("GET /grow in minute %d: %s", minute, r)
				}
			}
		case grow[minute-1]:
			r := get(base + "/release")
			if r.status != http.StatusOK {
				t.Fatalf("GET /release in minute %d: %s", minute, r)
			}
			// Memory still held makes the next /grow no fresh rise, and the
			// detector then has too few peaks to suggest a split.
			if doc := object(t, r.body); field(doc, "buffers_mb") == nil || num(doc, "buffers_mb") >= 128 {
				t.Fatalf("GET /release in minute %d did not free what /grow held: %s", minute, r)
			}
		}
	}
}

// routeResourcesRecorded reports whether the app has any resource minute
// within a few minutes of its traffic. None means the account does not
// record them; a recording account has some within a minute or two.
func routeResourcesRecorded(t *testing.T, tg *target, slug string) bool {
	t.Helper()
	deadline := time.Now().Add(4 * time.Minute)
	for {
		res := tg.run(t, time.Minute, "metric", "resources", slug, "--since", "1h")
		if res.exit == 0 && num(objectOrNil(res.stdout), "resource_minutes") > 0 {
			return true
		}
		if time.Now().After(deadline) {
			t.Logf("metric resources: %s %s", res.problem(), tail(string(res.stdout), 300))
			return false
		}
		time.Sleep(20 * time.Second)
	}
}

// expectGrowServedBy sends /grow with a fresh marker and waits for its log
// line in served's logs; it must never appear in other's.
func expectGrowServedBy(t *testing.T, tg *target, base, served, other string) {
	t.Helper()
	marker := "split-" + tg.runID + "-" + randomHex(t, 6)
	eventually(t, "/grow answered", 2*time.Minute, 5*time.Second, func() (bool, string) {
		r := get(base + "/grow?mb=1&marker=" + marker)
		return r.status == http.StatusOK, r.String()
	})
	get(base + "/release")
	eventually(t, "the marker in "+served+"'s logs", 3*time.Minute, 5*time.Second, func() (bool, string) {
		res := tg.run(t, time.Minute, "logs", served, "--grep", marker, "--since", "15m")
		if res.exit != 0 {
			return false, res.problem()
		}
		return strings.Contains(string(res.stdout), marker), "marker not in output: " + tail(string(res.stdout), 300)
	})
	if res := tg.run(t, time.Minute, "logs", other, "--grep", marker, "--since", "15m"); strings.Contains(string(res.stdout), marker) {
		t.Fatalf("%s served /grow too: %s", other, tail(string(res.stdout), 300))
	}
}

// routeSplitByID finds one split in `app scale --split-status`.
func routeSplitByID(t *testing.T, tg *target, slug, id string) (map[string]any, bool) {
	t.Helper()
	res := tg.run(t, time.Minute, "app", "scale", slug, "--suggest", "--split-status")
	if res.exit != 0 {
		return nil, false
	}
	list, _ := field(objectOrNil(res.stdout), "splits").([]any)
	for _, s := range list {
		if m, ok := s.(map[string]any); ok && str(m, "id") == id {
			return m, true
		}
	}
	return nil, false
}

// objectOrNil decodes one JSON object, or returns nil.
func objectOrNil(out []byte) map[string]any {
	docs, err := decodeObjects(out)
	if err != nil || len(docs) != 1 {
		return nil
	}
	return docs[0]
}
