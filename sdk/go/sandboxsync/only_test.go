package sandboxsync

import (
	"context"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
)

// TestSyncOnly: a sync of picked paths leaves the other changes for a later
// one, and stops when a reviewed file changed since.
func TestSyncOnly(t *testing.T) {
	ctx := context.Background()
	f, _ := newFake(t)
	srv := httptest.NewServer(f)
	defer srv.Close()
	c, local, o := New(srv.URL, "key-1"), t.TempDir(), Options{StateDir: t.TempDir()}
	sync := func(o Options) Result {
		t.Helper()
		res, err := c.Sync(ctx, sandboxID, local, o)
		if err != nil || !o.DryRun && !res.Applied {
			t.Fatalf("%+v %v", res, err)
		}
		return res
	}
	writeTree(t, local, map[string]string{"src/a": "one", "c": "one", "d": "one"})
	sync(o)
	writeTree(t, f.workspace, map[string]string{"src/a": "theirs", "c": "theirs"})
	writeTree(t, local, map[string]string{"d": "mine"})
	plan := o
	plan.DryRun = true
	version := ""
	for _, op := range sync(plan).Planned {
		if op.Path == "c" {
			version = op.Version
		}
	}
	src := o
	src.Only = []Selected{{Path: "./src/"}}
	res := sync(src)
	if !reflect.DeepEqual(res.LeftOut, []string{"c", "d"}) || res.InSync != 0 || readFile(t, local, "src/a") != "theirs" || readFile(t, local, "c") != "one" || readFile(t, f.workspace, "d") != "one" {
		t.Fatalf("only src: %+v", res)
	}
	writeTree(t, f.workspace, map[string]string{"c": "changed since"})
	reviewed := o
	reviewed.Only = []Selected{{Path: "c", Version: version}}
	if _, err := c.Sync(ctx, sandboxID, local, reviewed); version == "" || err == nil || !strings.Contains(err.Error(), "changed c since") || readFile(t, local, "c") != "one" {
		t.Fatalf("a file changed since the review: %v", err)
	}
	if res = sync(o); len(res.LeftOut) != 0 || readFile(t, local, "c") != "changed since" || readFile(t, f.workspace, "d") != "mine" {
		t.Fatalf("the rest: %+v", res)
	}
}
