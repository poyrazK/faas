package agentscripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/agentscripts"
)

// TestHelper runs the tests of gregale_run.py.
func TestHelper(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not installed")
	}
	if out, err := exec.CommandContext(t.Context(), python, "-B", "gregale_run_test.py").CombinedOutput(); err != nil {
		t.Fatalf("gregale_run_test.py: %v\n%s", err, out)
	}
}

// TestStopIsReadBack runs a script with the command and files a run gets, and
// reads why it stopped from what it printed.
func TestStopIsReadBack(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	root := t.TempDir()
	for _, f := range agentscripts.Files("from gregale_run import *\nsh('look', 'true')\nstop('the page changed')\n") {
		if err := agentrunproto.ValidRelativePath(f.Path); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(root, f.Path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, f.Content, 0o444); err != nil {
			t.Fatal(err)
		}
	}
	args := agentscripts.Command()
	for i := range args {
		args[i] = strings.Replace(args[i], "/input/", root+"/", 1)
	}
	cmd := exec.CommandContext(t.Context(), args[0], args[1:]...)
	cmd.Env = append(os.Environ(), "GREGALE_SCRIPT_INPUT_DIR="+root, "GREGALE_SCRIPT_OUTPUT_DIR="+filepath.Join(root, "out"))
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("a stopped script succeeded:\n%s", out)
	}
	stop, ok := agentscripts.ParseStop(string(out))
	if !ok || stop.Message() != "the script stopped at step look: the page changed" {
		t.Fatalf("stop = %+v, %v from:\n%s", stop, ok, out)
	}
}

func TestParseStop(t *testing.T) {
	const mark = "gregale-script-stopped: "
	for name, c := range map[string]struct {
		log  string
		want string
		ok   bool
	}{
		"no line":         {log: "killed\n"},
		"empty":           {},
		"late stdout":     {log: mark + `{"step":"a","reason":"b"}` + "\nmore\n", want: "the script stopped at step a: b", ok: true},
		"within a line":   {log: "x " + mark + `{"step":"a","reason":"b"}`},
		"not JSON":        {log: mark + "{"},
		"only a line":     {log: mark + `{"step":"a","reason":"b"}`, want: "the script stopped at step a: b", ok: true},
		"no step":         {log: "x\n" + mark + `{"reason":"b"}` + "\n", want: "the script stopped: b", ok: true},
		"hidden runes":    {log: mark + `{"step":"a\u0000\u202e","reason":"b\u0007"}`, want: "the script stopped at step a: b", ok: true},
		"long step":       {log: mark + `{"step":"` + strings.Repeat("é", 90) + `"}`, want: "the script stopped at step " + strings.Repeat("é", 80), ok: true},
		"last of several": {log: mark + `{"step":"a"}` + "\n" + mark + `{"step":"b"}`, want: "the script stopped at step b", ok: true},
	} {
		stop, ok := agentscripts.ParseStop(c.log)
		if ok != c.ok || ok && stop.Message() != c.want {
			t.Errorf("%s: ParseStop = %+v, %v; want %q, %v", name, stop, ok, c.want, c.ok)
		}
	}
}
