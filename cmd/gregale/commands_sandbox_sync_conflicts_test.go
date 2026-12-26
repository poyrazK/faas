package main_test

import (
	"encoding/json"
	"strings"
	"testing"
)

type shownConflicts struct {
	Conflicts []struct {
		Path, Remote, Kind string
		NoText             string `json:"no_text"`
		Places             []struct {
			LocalLine     int `json:"local_line"`
			Base          *string
			Local, Remote string
		}
	}
	Total int
}

// TestSandboxSessionSyncResolves: --show-conflicts answers the lines both
// sides changed and changes nothing; --resolved sends the edited file over
// the version shown, and over no newer one.
func TestSandboxSessionSyncResolves(t *testing.T) {
	local, remote, _, sync, stdout, stderr := syncFixture(t, map[string]string{"a.txt": "1\n2\n3\n", "gone.txt": "g", "b.txt": "b"}, nil)
	if code := sync(); code != 0 {
		t.Fatalf("first sync: %s", stderr)
	}
	writeFiles(t, local, map[string]string{"a.txt": "1\nL\n3\n", "new.txt": "x\nl\n", "b.txt": "mine"})
	writeFiles(t, remote, map[string]string{"app/a.txt": "1\nR\n3\n", "app/new.txt": "x\nr\n"})
	show := func() shownConflicts {
		t.Helper()
		if code := sync("--show-conflicts", "--json"); code != 0 {
			t.Fatalf("show: %s", stderr)
		}
		var out shownConflicts
		if err := json.Unmarshal([]byte(stdout.String()), &out); err != nil {
			t.Fatalf("%v: %s", err, stdout)
		}
		return out
	}
	got := show()
	if got.Total != 2 || len(got.Conflicts) != 2 {
		t.Fatalf("%+v", got)
	}
	a, added := got.Conflicts[0], got.Conflicts[1]
	if a.Path != "a.txt" || len(a.Places) != 1 || a.Places[0].LocalLine != 2 || a.Places[0].Base == nil || *a.Places[0].Base != "2\n" ||
		a.Places[0].Local != "L\n" || a.Places[0].Remote != "R\n" {
		t.Fatalf("a.txt: %+v", a)
	}
	if added.Path != "new.txt" || len(added.Places) != 1 || added.Places[0].Base != nil || added.Places[0].Remote != "r\n" {
		t.Fatalf("new.txt: %+v", added)
	}
	if textOf(t, local, "a.txt") != "1\nL\n3\n" || textOf(t, remote, "app/b.txt") != "b" {
		t.Fatal("showing the conflicts changed something")
	}
	if code := sync("--show-conflicts"); code != 0 || !strings.Contains(stdout.String(), "||||||| after the last sync\n2\n=======\nR\n") {
		t.Fatalf("text: %s", stdout)
	}

	// One resolved, the other not: the sync still stops, changing nothing.
	writeFiles(t, local, map[string]string{"a.txt": "1\nLR\n3\n", "new.txt": "x\nlr\n"})
	if code := sync("--resolved", a.Remote+"=a.txt", "--json"); code != 1 || strings.Contains(stderr.String(), `"a.txt"`) || !strings.Contains(stderr.String(), "new.txt") {
		t.Fatalf("one resolved %d: %s", code, stderr)
	}
	// The sandbox changed a.txt since: its resolution no longer counts.
	writeFiles(t, remote, map[string]string{"app/a.txt": "1\nR2\n3\n"})
	both := []string{"--resolved", a.Remote + "=a.txt", "--resolved", added.Remote + "=new.txt"}
	if code := sync(append(both, "--json")...); code != 1 || !strings.Contains(stderr.String(), `"a.txt"`) || textOf(t, remote, "app/a.txt") != "1\nR2\n3\n" {
		t.Fatalf("a stale resolution %d: %s", code, stderr)
	}
	if got = show(); len(got.Conflicts) != 2 {
		t.Fatalf("%+v", got)
	}
	if code := sync("--resolved", got.Conflicts[0].Remote+"=a.txt", "--resolved", added.Remote+"=new.txt"); code != 0 {
		t.Fatalf("resolved: %s", stderr)
	}
	if textOf(t, remote, "app/a.txt") != "1\nLR\n3\n" || textOf(t, remote, "app/new.txt") != "x\nlr\n" || textOf(t, remote, "app/b.txt") != "mine" {
		t.Fatal("the resolved files did not reach the sandbox")
	}
	if code := sync(); code != 0 || !strings.Contains(stdout.String(), "Already in sync") {
		t.Fatalf("after: %s%s", stdout, stderr)
	}
	for _, args := range [][]string{{"--resolved", "a.txt"}, {"--resolved", "f:zz=a.txt"}, {"--resolved", a.Remote + "=../a"},
		{"--show-conflicts", "--on-conflict", "local"}, {"--show-conflicts", "--watch"}, {"--resolved", a.Remote + "=a.txt", "--direction", "pull"}} {
		if code := sync(args...); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
}
