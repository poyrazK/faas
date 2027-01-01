package sandboxsync

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const forkID = "1b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10"

// TestSyncFork: a fork's first sync compares with its source's last one, and
// never brings back a file older than a sync made since the fork was taken.
func TestSyncFork(t *testing.T) {
	const checkpoint = "/v1/sandbox-checkpoints/cp-1"
	for name, view := range map[string]map[string]any{
		"fork":       {"forked_from": sandboxID},
		"checkpoint": {"checkpoint_id": "cp-1"},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			source, c := newFake(t)
			local, opts := t.TempDir(), Options{StateDir: t.TempDir()}
			writeTree(t, local, map[string]string{"a.txt": "one\ntwo\nthree\n", "b.txt": "b", "c.txt": "c", "gone.txt": "g"})
			if res, err := c.Sync(ctx, sandboxID, local, opts); err != nil || !res.Applied || res.InheritedFrom != "" {
				t.Fatalf("source: %+v %v", res, err)
			}
			taken := time.Now().Add(time.Millisecond)
			view["state"], view["token"], view["created_at"] = "ready", "tok", taken
			start := func() *fakeSandbox {
				fork, _ := newFake(t)
				if err := os.CopyFS(fork.workspace, os.DirFS(source.workspace)); err != nil {
					t.Fatal(err)
				}
				return fork
			}
			fork, stale, failed := start(), start(), start()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				id, sub, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/v1/sandboxes/"), "/")
				switch {
				case r.URL.Path == checkpoint:
					_ = json.NewEncoder(w).Encode(map[string]any{"source_sandbox_id": sandboxID, "created_at": taken})
				case sub == "" && id != sandboxID:
					_ = json.NewEncoder(w).Encode(view)
				default:
					r.URL.Path = strings.Replace(r.URL.Path, id, sandboxID, 1)
					map[string]*fakeSandbox{sandboxID: source, forkID: fork, "stale": stale, "failed": failed}[id].ServeHTTP(w, r)
				}
			}))
			defer srv.Close()
			c = New(srv.URL, "key-1")

			// After a push that got no answer, the source's contents still
			// merge the edits of both sides.
			failed.loseAnswer = true
			writeTree(t, local, map[string]string{"c.txt": "mine"})
			if res, err := c.Sync(ctx, "failed", local, opts); err == nil {
				t.Fatalf("a push without an answer: %+v", res)
			}
			writeTree(t, local, map[string]string{"a.txt": "ONE\ntwo\nthree\n"})
			writeTree(t, failed.workspace, map[string]string{"a.txt": "one\ntwo\nTHREE\n"})
			if res, err := c.Sync(ctx, "failed", local, opts); err != nil || !res.Applied || readFile(t, failed.workspace, "a.txt") != "ONE\ntwo\nTHREE\n" {
				t.Fatalf("after a push without an answer: %+v %v", res, err)
			}

			writeTree(t, local, map[string]string{"a.txt": "ONE\ntwo\nthree\n", "c.txt": "mine"})
			writeTree(t, fork.workspace, map[string]string{"a.txt": "one\ntwo\nTHREE\n", "b.txt": "fork"})
			if err := os.Remove(fork.workspace + "/gone.txt"); err != nil {
				t.Fatal(err)
			}
			res, err := c.Sync(ctx, forkID, local, opts)
			if err != nil || !res.Applied || res.InheritedFrom != sandboxID {
				t.Fatalf("fork: %+v %v", res, err)
			}
			for _, dir := range []string{local, fork.workspace} {
				if readFile(t, dir, "a.txt") != "ONE\ntwo\nTHREE\n" || readFile(t, dir, "b.txt") != "fork" || readFile(t, dir, "c.txt") != "mine" || exists(dir, "gone.txt") {
					t.Errorf("%s does not hold both sides' edits", dir)
				}
			}

			time.Sleep(5 * time.Millisecond)
			if res, err := c.Sync(ctx, sandboxID, local, Options{StateDir: opts.StateDir, OnConflict: OnConflictLocal}); err != nil || !res.Applied {
				t.Fatalf("source again: %+v %v", res, err)
			}
			res, err = c.Sync(ctx, "stale", local, opts)
			if err != nil || res.Applied || len(res.Conflicts) != 3 || readFile(t, local, "b.txt") != "fork" {
				t.Fatalf("a fork older than the last sync: %+v %v", res, err)
			}
		})
	}
}
