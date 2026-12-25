package sandboxsync

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestRunSynced: the edits arrive before the command, its files come back
// after it, a failing command is a result, and a conflict runs nothing.
func TestRunSynced(t *testing.T) {
	ctx := context.Background()
	f, _ := newFake(t)
	local, runs, lost := t.TempDir(), 0, true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch sub := strings.TrimPrefix(r.URL.Path, "/v1/sandboxes/"+sandboxID); {
		case r.Method == http.MethodPost && sub == "/exec":
			var ask struct {
				Cmd     []string `json:"cmd"`
				Workdir string   `json:"workdir"`
				Timeout int      `json:"timeout_ms"`
			}
			if err := json.NewDecoder(r.Body).Decode(&ask); err != nil || strings.Join(ask.Cmd, " ") != "make test" || ask.Workdir != "/workspace" || ask.Timeout != 90_000 {
				t.Errorf("exec %+v %v", ask, err)
			}
			if readFile(t, f.workspace, "a.txt") != "mine" {
				t.Error("the command started before the edit arrived")
			}
			runs++
			writeTree(t, f.workspace, map[string]string{"report.txt": "r"})
			_, _ = w.Write([]byte(`{"handle":"c1"}`))
		case sub == "/exec/c1":
			if lost {
				lost = false
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			page := map[string]any{"running": false, "exit_code": 2, "stdout": []byte("out\n"), "stdout_offset": 4}
			if r.URL.Query().Get("stdout_offset") == "4" {
				delete(page, "stdout")
			}
			_ = json.NewEncoder(w).Encode(page)
		default:
			f.ServeHTTP(w, r)
		}
	}))
	defer srv.Close()
	c := New(srv.URL, "key-1")
	writeTree(t, local, map[string]string{"a.txt": "mine"})
	o := RunOptions{Sync: Options{StateDir: t.TempDir()}, Timeout: 90 * time.Second}
	res, err := c.RunSynced(ctx, sandboxID, local, []string{"make", "test"}, o)
	if err != nil || res.Command == nil || res.Command.ExitCode != 2 || res.Command.Stdout != "out\n" || res.After == nil || !res.After.Applied {
		t.Fatalf("%+v %v", res, err)
	}
	if readFile(t, local, "report.txt") != "r" {
		t.Error("the command's file did not come back")
	}
	writeTree(t, local, map[string]string{"a.txt": "here"})
	writeTree(t, f.workspace, map[string]string{"a.txt": "there"})
	res, err = c.RunSynced(ctx, sandboxID, local, []string{"make", "test"}, o)
	if err != nil || res.Before.Applied || res.Command != nil || res.After != nil || runs != 1 {
		t.Fatalf("a conflict: %+v %v after %d runs", res, err, runs)
	}
}
