package sandboxtransfer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestCompareForks: each fork answers with its own changes, a path several
// changed is listed once, and a fork that cannot be read spoils no other.
func TestCompareForks(t *testing.T) {
	f, _ := setup(t)
	f.put("a", map[string]string{"app/x": "one", "app/y": "one", "app/z": "one"})
	for _, id := range []string{"f1", "f2", "f3"} {
		f.fork("a", id)
		f.guestPoint(id, "a", false)
	}
	f.put("f1", map[string]string{"app/x": "f1", "app/same": "s", "app/own": "1"})
	f.put("f2", map[string]string{"app/x": "f2", "app/same": "s", "app/y": "f2"})
	f.put("a", map[string]string{"app/y": "the source's"}) // a conflict with f2
	end := func(id string) End { return End{id, "token-" + id, "app"} }

	got, err := Compare(context.Background(), f.client, end("a"), []End{end("f1"), end("f2"), end("f3")}, 100)
	if err != nil || len(got.Forks) != 3 {
		t.Fatalf("%+v %v", got, err)
	}
	f1, f2, f3 := got.Forks[0], got.Forks[1], got.Forks[2]
	if f1.SandboxID != "f1" || len(f1.Changes) != 3 || f1.Err != nil || f1.First || len(f2.Changes) != 2 ||
		len(f2.Conflicts) != 1 || f2.Conflicts[0].Path != "y" || len(f3.Changes) != 0 {
		t.Fatalf("forks = %+v", got.Forks)
	}
	if len(got.Overlaps) != 2 || got.Overlaps[0].Path != "same" || !got.Overlaps[0].Same || got.Overlaps[1].Path != "x" ||
		got.Overlaps[1].Same || !slices.Equal(got.Overlaps[1].Forks, []string{"f1", "f2"}) {
		t.Fatalf("overlaps = %+v", got.Overlaps)
	}
	if f.get("a", "app/x") != "one" {
		t.Fatal("a comparison changed the source")
	}
	if c := got.Capped(1); len(c.Forks[0].Changes) != 1 || c.Forks[0].Totals["changes"] != 3 || c.Totals["overlaps"] != 2 || len(got.Overlaps) != 2 || len(got.Forks[0].Changes) != 3 {
		t.Fatalf("capped = %+v", c)
	}

	// f1 has more files than the limit, f3 is small enough to be read.
	for _, name := range []string{"app/x", "app/y", "app/z"} {
		for _, id := range []string{"a", "f3"} {
			_ = os.Remove(filepath.Join(f.dirs[id], name))
		}
	}
	got, err = Compare(context.Background(), f.client, end("a"), []End{end("f1"), end("f3")}, 3)
	if err != nil || got.Forks[0].Err == nil || got.Forks[1].Err != nil {
		t.Fatalf("a fork that cannot be read: %+v %v", got, err)
	}
	for _, bad := range [][]End{nil, {end("a")}, {end("f1"), end("f1")}, make([]End, 17)} {
		if _, err := Compare(context.Background(), f.client, end("a"), bad, 100); err == nil {
			t.Errorf("%d forks were accepted", len(bad))
		}
	}
}

func TestLiveForks(t *testing.T) {
	at := time.Unix(1_700_000_000, 0)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		list := api.SandboxList{}
		switch q := r.URL.Query(); q.Get("state") + q.Get("before") {
		case "ready":
			list = api.SandboxList{Items: []api.Sandbox{{ID: "new", ForkedFrom: "a", CreatedAt: at.Add(time.Hour)}, {ID: "other", ForkedFrom: "b"}}, NextBefore: "p2"}
		case "readyp2":
			list.Items = []api.Sandbox{{ID: "old", ForkedFrom: "a", CreatedAt: at}}
		case "frozen":
			list.Items = []api.Sandbox{{ID: "old", ForkedFrom: "a", CreatedAt: at}, {ID: "a"}}
		}
		_ = json.NewEncoder(w).Encode(list)
	}))
	t.Cleanup(srv.Close)
	got, err := LiveForks(context.Background(), api.NewClient(srv.URL, "key"), "a")
	if err != nil || !slices.Equal(got, []string{"old", "new"}) {
		t.Fatalf("%v %v", got, err)
	}
}
