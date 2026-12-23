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
