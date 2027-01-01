package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// TestSandboxSessionCompare: with no forks named the running ones are found,
// each answers with its changes, and a program that fails is an answer.
func TestSandboxSessionCompare(t *testing.T) {
	_, target, to, _, _, _ := syncFixture(t, nil, nil)
	fork := t.TempDir()
	root, err := os.OpenRoot(fork)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	from := &syncSandbox{t: t, root: root}
	writeFiles(t, fork, map[string]string{"app/a.txt": "one", "app/b.txt": "one"})
	writeFiles(t, target, map[string]string{"app/a.txt": "one"})
	exit := 3
	interrupt := false
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		sb := api.Sandbox{ID: transferSourceID, Token: "sandbox-sync-token", State: "ready", ForkedFrom: commandSandboxID}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes" {
			list := api.SandboxList{}
			if r.URL.Query().Get("state") == "ready" {
				list.Items = []api.Sandbox{sb}
			}
			_ = json.NewEncoder(w).Encode(list)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/"+transferSourceID {
			_ = json.NewEncoder(w).Encode(sb)
			return
		}
		if !strings.Contains(r.URL.Path, transferSourceID) {
			to.handle(w, r)
			return
		}
		r.URL.Path = strings.Replace(r.URL.Path, transferSourceID, commandSandboxID, 1)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/exec":
			var req struct {
				Cmd     []string `json:"cmd"`
				Workdir string   `json:"workdir"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Workdir != "/workspace/app" || strings.Join(req.Cmd, " ") != "npm test" {
				t.Errorf("exec %+v, %v", req, err)
			}
			_ = json.NewEncoder(w).Encode(sandboxproto.Command{Handle: commandHandle, Argv: req.Cmd, Running: true})
		case interrupt && r.Method == http.MethodGet && r.URL.Path == commandSandbox+"/exec/"+commandHandle:
			// As Ctrl-C while the program runs.
			if err := syscall.Kill(os.Getpid(), syscall.SIGINT); err != nil {
				t.Error(err)
			}
			select {
			case <-r.Context().Done():
			case <-time.After(5 * time.Second):
			}
			interrupt = false
		case r.Method == http.MethodDelete && r.URL.Path == commandSandbox+"/exec/"+commandHandle:
			_, _ = w.Write([]byte("{}"))
		case r.Method == http.MethodGet && r.URL.Path == commandSandbox+"/exec/"+commandHandle:
			page := sandboxproto.ExecOutput{WaitedFor: sandboxproto.ExecWaitOutput, StdoutOffset: 9}
			page.Handle, page.ExitCode = commandHandle, &exit
			if r.URL.Query().Get("stdout_offset") == "0" {
				page.Stdout = []byte("1 failed\n")
			}
			_ = json.NewEncoder(w).Encode(page)
		default:
			from.handle(w, r)
		}
	})
	compare := func(args ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "compare"}, args...))
	}
	if code := compare(commandSandboxID, "--dir", "/workspace/app"); code != 0 || !strings.Contains(stdout.String(), transferSourceID+": 1 change(s)") ||
		!strings.Contains(stdout.String(), "b.txt") {
		t.Fatalf("exit %d %s %s", code, stdout, stderr)
	}
	if code := compare(commandSandboxID, transferSourceID, "--dir", "/workspace/app", "--", "npm", "test"); code != 0 ||
		!strings.Contains(stdout.String(), "the program exited 3") || !strings.Contains(stdout.String(), "| 1 failed") {
		t.Fatalf("with a program: exit %d %s %s", code, stdout, stderr)
	}
	interrupt = true
	if code := compare(commandSandboxID, transferSourceID, "--dir", "/workspace/app", "--", "npm", "test"); code != 130 {
		t.Fatalf("interrupted: exit %d %s %s", code, stdout, stderr)
	}
	for _, bad := range [][]string{nil, {commandSandboxID, commandSandboxID}, {commandSandboxID, "--dir", "/etc"}, {commandSandboxID, "--timeout", "1m"}, {commandSandboxID, "--"}} {
		if code := compare(bad...); code != 1 {
			t.Errorf("%v: exit %d", bad, code)
		}
	}
}
