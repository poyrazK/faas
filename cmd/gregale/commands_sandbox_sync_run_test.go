package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// syncRunFixture is syncFixture whose sandbox runs one program: ran changes
// the workspace as the program would, when it starts.
func syncRunFixture(t *testing.T, exitCode int, ran func(remote string)) (local, remote string, sync func(...string) int, commands *[][]string, out func() string) {
	t.Helper()
	local, remote, sb, _, _, _ := syncFixture(t, map[string]string{"a.txt": "one\ntwo\nthree\n", "gone.txt": "g"}, nil)
	commands = &[][]string{}
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/exec":
			var req struct {
				Cmd       []string `json:"cmd"`
				Workdir   string   `json:"workdir"`
				TimeoutMS int64    `json:"timeout_ms"`
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Workdir != "/workspace/app" || req.TimeoutMS != 60_000 {
				t.Errorf("exec %+v, %v", req, err)
			}
			*commands = append(*commands, req.Cmd)
			ran(remote)
			_ = json.NewEncoder(w).Encode(sandboxproto.Command{Handle: commandHandle, Argv: req.Cmd, Running: true})
		case r.Method == http.MethodGet && r.URL.Path == commandSandbox+"/exec/"+commandHandle:
			page := sandboxproto.ExecOutput{WaitedFor: sandboxproto.ExecWaitOutput, StdoutOffset: 60_000, StderrOffset: 5}
			page.Handle, page.Running = commandHandle, true
			if r.URL.Query().Get("stdout_offset") == "0" {
				page.Stdout, page.Stderr = []byte(strings.Repeat("x", 59_995)+"last\n"), []byte("warn\n")
			} else {
				page.Running, page.ExitCode = false, &exitCode
			}
			_ = json.NewEncoder(w).Encode(page)
		default:
			sb.handle(w, r)
		}
	})
	sync = func(extra ...string) int {
		stdout.Reset()
		stderr.Reset()
		args := []string{"sandbox", "session", "sync", commandSandboxID, local, "--to", "/workspace/app", "--timeout", "1m"}
		if *main.JsonOutput {
			args = append([]string{"--json"}, args...)
		}
		return main.Run(append(append(args, extra...), "--", "npm", "test", "--watch=false"))
	}
	return local, remote, sync, commands, func() string { return stdout.String() + stderr.String() }
}

// TestSandboxSessionSyncRun: one call sends the edits, runs the program and
// brings back what it changed, with the program's exit code.
func TestSandboxSessionSyncRun(t *testing.T) {
	local, _, sync, commands, out := syncRunFixture(t, 3, func(remote string) {
		if textOf(t, remote, "app/a.txt") != "one\ntwo\nthree\n" {
			t.Error("the program started before the edits arrived")
		}
		writeFiles(t, remote, map[string]string{"app/report.txt": "r"})
		if err := os.Remove(filepath.Join(remote, "app/gone.txt")); err != nil {
			t.Error(err)
		}
	})
	if code := sync(); code != 3 || !strings.Contains(out(), "last\n") || !strings.Contains(out(), "warn\n") || !strings.Contains(out(), "1 written, 1 deleted from the sandbox") {
		t.Fatalf("exit %d: %.300s", code, out())
	}
	if !slices.Equal((*commands)[0], []string{"npm", "test", "--watch=false"}) || textOf(t, local, "report.txt") != "r" {
		t.Fatalf("commands %v", *commands)
	}
	if _, err := os.Stat(filepath.Join(local, "gone.txt")); !os.IsNotExist(err) {
		t.Fatalf("the program's delete did not come back: %v", err)
	}
	for _, bad := range []string{"--dry-run", "--watch", "--show-conflicts", "--direction=push"} {
		if code := sync(bad); code != 1 {
			t.Errorf("%s: exit %d", bad, code)
		}
	}
	if len(*commands) != 1 {
		t.Fatalf("a refused call ran the program: %v", *commands)
	}
}

func TestSandboxSessionSyncRunJSON(t *testing.T) {
	main.WithResetJSONOutput(t, true)
	var local string
	local, _, sync, commands, out := syncRunFixture(t, 0, func(remote string) {
		// Both sides change a.txt's second line while the program runs.
		writeFiles(t, remote, map[string]string{"app/a.txt": "one\nTHERE\nthree\n"})
		if len(local) > 0 {
			writeFiles(t, local, map[string]string{"a.txt": "one\nHERE\nthree\n"})
		}
	})
	type answer struct {
		Command struct {
			ExitCode        *int   `json:"exit_code"`
			Stdout          string `json:"stdout"`
			OutputTruncated bool   `json:"output_truncated"`
		} `json:"command"`
		Changed []struct{ Path string } `json:"changed"`
		After   struct {
			Applied   bool                    `json:"applied"`
			Conflicts []struct{ Path string } `json:"conflicts"`
		} `json:"after"`
	}
	var got answer
	if code := sync(); code != 1 {
		t.Fatalf("exit %d", code)
	}
	if err := json.Unmarshal([]byte(out()), &got); err != nil {
		t.Fatalf("%v: %.300s", err, out())
	}
	if got.Command.ExitCode == nil || *got.Command.ExitCode != 0 || !got.Command.OutputTruncated || len(got.Command.Stdout) != 48<<10 || !strings.HasSuffix(got.Command.Stdout, "last\n") {
		t.Fatalf("command %+v", got.Command.ExitCode)
	}
	if got.After.Applied || len(got.After.Conflicts) != 1 || got.After.Conflicts[0].Path != "a.txt" || len(got.Changed) != 0 {
		t.Fatalf("after %+v, changed %v", got.After, got.Changed)
	}
	// The conflict still stands: the next call runs nothing.
	if code := sync(); code != 1 || len(*commands) != 1 {
		t.Fatalf("exit %d after %d runs", code, len(*commands))
	}
}
