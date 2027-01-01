package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxtransfer"
)

const transferSourceID = "7d1f0a52-93a7-4f0e-8a5c-2b6e5a4c9d11"

// TestSandboxSessionTransfer: the first session's change arrives in the
// second, and a path both changed stops the command until a side is picked.
func TestSandboxSessionTransfer(t *testing.T) {
	_, target, to, _, _, _ := syncFixture(t, nil, nil)
	source := t.TempDir()
	root, err := os.OpenRoot(source)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	from := &syncSandbox{t: t, root: root}
	writeFiles(t, source, map[string]string{"app/a.txt": "one", "app/b.txt": "one"})
	var direct *sandboxtransfer.Result
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/"+transferSourceID {
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: transferSourceID, Token: "sandbox-sync-token", State: "ready"})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/files:transfer") {
			if direct == nil {
				http.NotFound(w, r) // a gateway from before the route
				return
			}
			_ = json.NewEncoder(w).Encode(direct)
			return
		}
		sb, dir := to, target
		if strings.Contains(r.URL.Path, transferSourceID) {
			r.URL.Path = strings.Replace(r.URL.Path, transferSourceID, commandSandboxID, 1)
			sb, dir = from, source
		}
		if r.Method == http.MethodPut && r.URL.Path == commandSandbox+"/files" {
			name := strings.TrimPrefix(r.URL.Query().Get("path"), "/workspace/")
			body, _ := io.ReadAll(r.Body)
			writeFiles(t, dir, map[string]string{name: string(body)})
			_, _ = w.Write([]byte("{}"))
			return
		}
		sb.handle(w, r)
	})
	transfer := func(extra ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "transfer", transferSourceID, commandSandboxID, "--from-dir", "/workspace/app"}, extra...))
	}
	if code := transfer("--dry-run"); code != 0 || !strings.Contains(stdout.String(), "Would make 2 change(s)") {
		t.Fatalf("dry run: exit %d %s %s", code, stdout, stderr)
	}
	if code := transfer(); code != 0 || !strings.Contains(stdout.String(), "2 written") || textOf(t, target, "app/a.txt") != "one" {
		t.Fatalf("exit %d %s %s", code, stdout, stderr)
	}
	writeFiles(t, source, map[string]string{"app/a.txt": "theirs", "app/b.txt": "two"})
	writeFiles(t, target, map[string]string{"app/a.txt": "ours"})
	if code := transfer(); code != 1 || !strings.Contains(stderr.String(), "conflict a.txt (changed in both)") || textOf(t, target, "app/b.txt") != "one" {
		t.Fatalf("a conflict: exit %d %s %s", code, stdout, stderr)
	}
	if code := transfer("--on-conflict", "to"); code != 0 || textOf(t, target, "app/a.txt") != "ours" || textOf(t, target, "app/b.txt") != "two" {
		t.Fatalf("keeping ours: exit %d %s", code, stderr)
	}
	direct = &sandboxtransfer.Result{From: transferSourceID, To: commandSandboxID, Applied: true, Written: 3, Bytes: 9,
		Changes: []sandboxtransfer.Change{{Op: "put", Path: "z"}}, LeftOut: []string{"y"}, Totals: map[string]int{"left_out": 1200}}
	if code := transfer(); code != 0 || !strings.Contains(stdout.String(), "3 written") || !strings.Contains(stdout.String(), "1200 other changed path(s)") {
		t.Fatalf("the gateway's transfer: exit %d %s %s", code, stdout, stderr)
	}
	direct = nil
	for _, bad := range [][]string{{"--only", "../x"}, {"--to-dir", "/etc"}, {"--on-conflict", "local"}} {
		if code := transfer(bad...); code != 1 {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
}
