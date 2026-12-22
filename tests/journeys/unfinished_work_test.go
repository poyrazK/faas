package journeys

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestUnfinishedDeployWork reconnects the way an interrupted person or agent
// does (ADR-20261219224215): a first deploy is reviewed and left unsubmitted,
// then `gregale resume` without a URL lists it, with the command that
// continues it, beside the server's unfinished work from GET /v1/unfinished.
// The review changes nothing on the server and the list never wakes an app.
func TestUnfinishedDeployWork(t *testing.T) {
	tg := needs(t, tierSmoke, true)
	t.Parallel()
	s := newStory(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<h1>unfinished</h1>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	name := tg.slug("unfinished")
	var runID string
	s.step("review_first_deploy", func(t *testing.T) {
		review := object(t, tg.ok(t, 2*time.Minute, "--json", "start", dir, "--name", name).stdout)
		if runID = str(review, "run_id"); runID == "" || str(review, "status") != "review_required" {
			t.Fatalf("start review: %s", compact(review))
		}
	})
	s.check("resume_lists_it", func(t *testing.T) {
		list := object(t, tg.ok(t, time.Minute, "--json", "resume").stdout)
		items, ok := list["items"].([]any)
		if !ok {
			t.Fatalf("resume --json has no items: %s", compact(list))
		}
		found := false
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			if str(item, "command") == "" || str(item, "next.action") == "" {
				t.Fatalf("item without a next step: %s", compact(item))
			}
			if str(item, "run_id") == runID {
				found = strings.HasSuffix(str(item, "command"), "start --resume "+runID) && str(item, "app") == name
			}
		}
		if !found {
			t.Fatalf("the reviewed first deploy is not listed: %s", compact(list))
		}
	})
	s.check("plain_list_prints_commands", func(t *testing.T) {
		out := string(tg.ok(t, time.Minute, "resume").stdout)
		if !strings.Contains(out, "gregale start --resume "+runID) {
			t.Fatalf("resume did not print the continue command:\n%s", tail(out, 1000))
		}
	})
}

// TestUnfinishedWaitingWork leaves a release unfinished on the server and
// reads it back the way a reconnecting person does (ADR-20261219224215 and
// its amendment 1): a release staged with no traffic is listed with the
// promote command, scheduling it replaces that item with the schedule and
// its start time, and cancelling the schedule brings the staged release
// back. Nothing here gives the staged release traffic.
func TestUnfinishedWaitingWork(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	slug := tg.app(t, "waiting")
	s := newStory(t)

	var v2 string
	s.step("stage_v2_without_traffic", func(t *testing.T) {
		tg.deployVersion(t, slug, "v1")
		v2 = str(tg.deployVersion(t, slug, "v2", "--no-traffic"), "id")
	})
	s.check("resume_lists_staged_release", func(t *testing.T) {
		item := unfinishedFor(t, tg, v2, "release")
		if item == nil {
			t.Fatalf("the staged release %s is not listed", v2)
		}
		want := "release traffic promote --app " + slug + " --deployment " + v2
		if str(item, "status") != "staged" || str(item, "next.action") != "promote" || !strings.HasSuffix(str(item, "command"), want) {
			t.Fatalf("staged release item = %s, want status staged and command %q", compact(item), want)
		}
	})
	s.step("schedule_it", func(t *testing.T) {
		tg.ok(t, time.Minute, "release", "schedule", "set", v2, "--app", slug, "--at", "+6h")
		t.Cleanup(func() { tg.run(t, time.Minute, "release", "schedule", "cancel", v2, "--app", slug) })
	})
	s.check("resume_lists_schedule_instead", func(t *testing.T) {
		item := unfinishedFor(t, tg, v2, "scheduled_release")
		if item == nil {
			if unfinishedFor(t, tg, v2, "release") != nil {
				t.Skip("this Gregale release does not list scheduled releases as unfinished work yet")
			}
			t.Fatalf("the scheduled release %s is not listed", v2)
		}
		if str(item, "app") != slug || str(item, "next.action") != "wait" || !strings.HasSuffix(str(item, "command"), "release schedule list") {
			t.Fatalf("scheduled release item = %s, want a wait step and the schedule list command", compact(item))
		}
		if covered := unfinishedFor(t, tg, v2, "release"); covered != nil {
			t.Fatalf("the staged release is listed beside its schedule: %s", compact(covered))
		}
	})
	s.step("cancel_schedule", func(t *testing.T) {
		tg.ok(t, time.Minute, "release", "schedule", "cancel", v2, "--app", slug)
	})
	s.check("resume_lists_staged_release_again", func(t *testing.T) {
		if item := unfinishedFor(t, tg, v2, "scheduled_release"); item != nil {
			t.Fatalf("a cancelled schedule is still listed: %s", compact(item))
		}
		if unfinishedFor(t, tg, v2, "release") == nil {
			t.Fatalf("the staged release %s is not listed after its schedule was cancelled", v2)
		}
	})
}

// unfinishedFor reads `gregale resume --json` and returns the item of that
// kind for the deployment, or nil.
func unfinishedFor(t *testing.T, tg *target, deployment, kind string) map[string]any {
	t.Helper()
	list := object(t, tg.ok(t, time.Minute, "--json", "resume").stdout)
	items, ok := list["items"].([]any)
	if !ok {
		t.Fatalf("resume --json has no items: %s", compact(list))
	}
	for _, raw := range items {
		item, _ := raw.(map[string]any)
		if str(item, "deployment_id") == deployment && str(item, "kind") == kind {
			return item
		}
	}
	return nil
}
