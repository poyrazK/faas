package executor

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionproto"
)

// fakeWarmImports replaces the profile check and imports, so the hand-over is
// tested with any Python 3. The seeds stand for state every
// restored guest shares.
const fakeWarmImports = `
import random, tempfile
random.seed(1)
tempfile._name_sequence = tempfile._RandomNameSequence()
tempfile._name_sequence._rng_pid, tempfile._name_sequence._rng = os.getpid(), random.Random(1)
print("printed by an import")
print("warned by an import", file=sys.stderr)
os.write(1, b"written by an import")
`

func warmTestExecutor(t *testing.T, imports string) *Executor {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is not installed")
	}
	_, runBody, ok := strings.Cut(pythonWrapper, "outbound = None\n")
	if !ok {
		t.Fatal("the wrapper no longer starts its outbound section as expected")
	}
	head, _, _ := strings.Cut(pythonWrapper, "if profile == \"python-data-v1\":\n")
	e := NewWithProfile(api.ExecutionProfilePythonDataV1)
	e.build = func(ctx context.Context, path string, args ...string) *exec.Cmd {
		args = append([]string(nil), args...)
		for i, arg := range args {
			switch arg {
			case warmPythonPrelude + pythonWrapper + warmPythonExit:
				args[i] = warmPythonQuiet + imports + warmPythonReceive + head + "outbound = None\n" + runBody + warmPythonExit
			case pythonWrapper:
				args[i] = head + "outbound = None\n" + runBody
			}
		}
		return exec.CommandContext(ctx, path, args...)
	}
	return e
}

// adr: 171 — a Run handed to the waiting interpreter behaves like one that
// started its own, and shares no generator state with another guest restored
// from the same template (invariant 5).
func TestWarmInterpreterRunsOneRunWithFreshRandomness(t *testing.T) {
	seen := map[string]bool{}
	for range 2 {
		e := warmTestExecutor(t, fakeWarmImports)
		settled := e.Warm()
		if settled == nil {
			t.Fatal("the data profile started no interpreter")
		}
		<-settled
		if !e.warm.ready {
			t.Fatal("the interpreter did not become ready")
		}
		pid := e.warm.cmd.Process.Pid
		req := dataProfileRequest()
		req.TimeoutMS = 20_000
		req.OutputFiles = []string{"out.txt"}
		req.Input = json.RawMessage(`{"n":41}`)
		req.Source = `import os, random, sys, tempfile
def main(input, context):
    with open(os.path.join(context["output_dir"], "out.txt"), "w") as f: f.write("artifact")
    return {"pid": os.getpid(), "n": input["n"] + 1, "random": random.random(), "name": next(tempfile._get_candidate_names()),
            "stdin": sys.stdin.read(), "cwd_has_source": os.path.exists("source.py"), "id": context["execution_id"], "argv0": sys.argv[0]}
`
		result, err := e.Handle(t.Context(), req, nil, nil)
		if err != nil || result.Status != api.ExecutionStatusSucceeded {
			t.Fatalf("result = %+v, %v", result, err)
		}
		var got struct {
			PID          int     `json:"pid"`
			N            int     `json:"n"`
			Random       float64 `json:"random"`
			Name         string  `json:"name"`
			Stdin        string  `json:"stdin"`
			CWDHasSource bool    `json:"cwd_has_source"`
			ID           string  `json:"id"`
			Argv0        string  `json:"argv0"`
		}
		if err := json.Unmarshal(result.Result, &got); err != nil {
			t.Fatal(err)
		}
		if got.PID != pid || got.N != 42 || got.Stdin != "" || !got.CWDHasSource || got.ID != req.ExecutionID || got.Argv0 != "-c" {
			t.Fatalf("run saw %+v, want the warm interpreter %d in its own directory", got, pid)
		}
		if len(result.Artifacts) != 1 || string(result.Artifacts[0].Content) != "artifact" {
			t.Fatalf("artifacts = %+v", result.Artifacts)
		}
		for _, value := range []string{string(mustJSON(t, got.Random)), got.Name} {
			if seen[value] {
				t.Fatalf("two guests drew the same value %s", value)
			}
			seen[value] = true
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	body, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// Leaving without the interpreter's teardown still finishes what the program
// started: its threads, its exit handlers and its files.
func TestWarmInterpreterFinishesTheProgramBeforeItExits(t *testing.T) {
	e := warmTestExecutor(t, fakeWarmImports)
	<-e.Warm()
	req := dataProfileRequest()
	req.TimeoutMS = 20_000
	req.OutputFiles = []string{"exit.txt", "thread.txt"}
	req.Source = `import atexit, os, threading, time
def main(input, context):
    def write(name):
        with open(os.path.join(context["output_dir"], name), "w") as f: f.write("done")
    def late():
        time.sleep(0.3)
        write("thread.txt")
    atexit.register(write, "exit.txt")
    threading.Thread(target=late).start()
    return 1
`
	result, err := e.Handle(t.Context(), req, nil, nil)
	if err != nil || result.Status != api.ExecutionStatusSucceeded || len(result.Artifacts) != 2 {
		t.Fatalf("result = %+v, %v", result, err)
	}
	for _, artifact := range result.Artifacts {
		if string(artifact.Content) != "done" {
			t.Fatalf("artifact %s = %q", artifact.Name, artifact.Content)
		}
	}
}

// What a program leaves open, or does to its standard streams, ends no worse in
// a warm interpreter than in one of the Run's own. An ordinary interpreter may
// close a file in a cycle before its buffer, so that case runs only warm.
func TestWarmInterpreterExitMatchesAnOrdinaryOne(t *testing.T) {
	const path = `os.path.join(context["output_dir"], "out")`
	for name, tc := range map[string]struct{ source, artifact, stdout string }{
		"file held by the module": {source: `import os
def main(input, context):
    global f
    f = open(` + path + `, "w")
    f.write("data")
`, artifact: "data"},
		"file in a cycle": {source: `import os
class Holder: pass
def main(input, context):
    h = Holder()
    h.me, h.f = h, open(` + path + `, "wb")
    h.f.write(b"data")
`, artifact: "data"},
		"file held by the returned value's class": {source: `import os
def main(input, context):
    class Result(dict): f = open(` + path + `, "w")
    Result.f.write("data")
    return Result()
`, artifact: "data"},
		"file held by an imported module": {source: `import json, os
def main(input, context):
    json.kept = open(` + path + `, "w")
    json.kept.write("data")
`, artifact: "data"},
		"finalizer that uses its module": {source: `import os
def put(path):
    fd = os.open(path, os.O_WRONLY | os.O_CREAT)
    os.write(fd, b"data")
class Late:
    def __del__(self): put(target)
def main(input, context):
    global late, target
    late, target = Late(), ` + path + `
`, artifact: "data"},
		"daemon thread stuck on a pipe": {source: `import os, threading, time
def main(input, context):
    _, w = os.pipe()
    pipe = open(w, "wb")
    threading.Thread(target=lambda: pipe.write(b"x" * 1000000), daemon=True).start()
    time.sleep(0.3)
    with open(` + path + `, "w") as f: f.write("data")
`, artifact: "data"},
		"stdout wrapped without closed": {source: `import sys
class Tee:
    def __init__(self, to): self.to = to
    def write(self, s): return self.to.write(s)
    def flush(self): self.to.flush()
def main(input, context):
    sys.stdout = Tee(sys.stdout)
    print("shown")
`, stdout: "shown\n"},
		"stdout redirected after a print": {source: `import io, sys
def main(input, context):
    print("shown")
    sys.stdout = io.StringIO()
    print("hidden")
`, stdout: "shown\n"},
		"stdout detached": {source: `import sys
def main(input, context):
    out = sys.stdout.detach()
    sys.stdout = None
    out.write(b"shown")
`, stdout: "shown"},
		"stdout written by C": {source: `import ctypes
def main(input, context): ctypes.CDLL(None).printf(b"shown")
`, stdout: "shown"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, warm := range []bool{false, true} {
				if !warm && name == "file in a cycle" {
					continue
				}
				e := warmTestExecutor(t, fakeWarmImports)
				if warm && !<-e.Warm() {
					t.Fatal("the interpreter did not become ready")
				}
				req := dataProfileRequest()
				req.TimeoutMS = 10_000
				req.Source = tc.source
				if tc.artifact != "" {
					req.OutputFiles = []string{"out"}
				}
				server, conn := net.Pipe()
				served := make(chan error, 1)
				go func() { served <- executionproto.Serve(t.Context(), server, e.Handle) }()
				client, err := executionproto.NewClient(conn)
				if err != nil {
					t.Fatal(err)
				}
				result, err := client.Execute(t.Context(), req)
				if err == nil {
					err = <-served
				}
				_ = conn.Close()
				if err != nil || result.Status != api.ExecutionStatusSucceeded {
					t.Fatalf("warm = %t: result = %+v, %v", warm, result, err)
				}
				if string(result.Stdout) != tc.stdout {
					t.Fatalf("warm = %t: stdout = %q, want %q", warm, string(result.Stdout), tc.stdout)
				}
				if tc.artifact != "" && (len(result.Artifacts) != 1 || string(result.Artifacts[0].Content) != tc.artifact) {
					t.Fatalf("warm = %t: artifacts = %+v, want %q", warm, result.Artifacts, tc.artifact)
				}
			}
		})
	}
}

// Archives left open get what only closing them writes.
func TestWarmInterpreterCompletesOpenArchives(t *testing.T) {
	e := warmTestExecutor(t, fakeWarmImports)
	if !<-e.Warm() {
		t.Fatal("the interpreter did not become ready")
	}
	req := dataProfileRequest()
	req.TimeoutMS = 10_000
	req.OutputFiles = []string{"a.zip", "b.gz"}
	req.Source = `import gzip, os, zipfile
def main(input, context):
    global z, g
    z = zipfile.ZipFile(os.path.join(context["output_dir"], "a.zip"), "w")
    z.writestr("name", "data")
    g = gzip.open(os.path.join(context["output_dir"], "b.gz"), "wt")
    g.write("data")
`
	result, err := e.Handle(t.Context(), req, nil, nil)
	if err != nil || result.Status != api.ExecutionStatusSucceeded || len(result.Artifacts) != 2 {
		t.Fatalf("result = %+v, %v", result, err)
	}
	for _, artifact := range result.Artifacts {
		content := bytes.NewReader(artifact.Content)
		if artifact.Name == "a.zip" {
			if z, err := zip.NewReader(content, content.Size()); err != nil || len(z.File) != 1 {
				t.Fatalf("a.zip: %v", err)
			}
			continue
		}
		g, err := gzip.NewReader(content)
		if err != nil {
			t.Fatal(err)
		}
		if body, err := io.ReadAll(g); err != nil || string(body) != "data" {
			t.Fatalf("b.gz = %q, %v", body, err)
		}
	}
}

// A program that raises still fails after a warm start.
func TestWarmInterpreterReportsAFailedProgram(t *testing.T) {
	e := warmTestExecutor(t, fakeWarmImports)
	<-e.Warm()
	req := dataProfileRequest()
	req.TimeoutMS = 20_000
	req.Source = "import sys\ndef main(input, context): sys.exit(3)"
	result, err := e.Handle(t.Context(), req, nil, nil)
	if err != nil || result.Status != api.ExecutionStatusFailed || result.FailureCode != "guest_error" {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

// A Run that finds the imports failed starts its own interpreter.
func TestFailedWarmInterpreterFallsBack(t *testing.T) {
	e := warmTestExecutor(t, "raise SystemExit(3)\n")
	if <-e.Warm() {
		t.Fatal("a failed import was reported as done")
	}
	req := dataProfileRequest()
	req.TimeoutMS = 20_000
	req.Source = "def main(input, context): return 'ran'"
	result, err := e.Handle(t.Context(), req, nil, nil)
	if err != nil || string(result.Result) != `"ran"` {
		t.Fatalf("result = %+v, %v", result, err)
	}
}

// A Run waiting for the imports still ends at its own deadline.
func TestWarmInterpreterHonorsTheRunDeadline(t *testing.T) {
	for name, tc := range map[string]struct{ imports, source string }{
		"while importing": {"import time\ntime.sleep(60)\n", "def main(input, context): return 1"},
		"while running":   {fakeWarmImports, "import time\ndef main(input, context): time.sleep(60)"},
	} {
		t.Run(name, func(t *testing.T) {
			e := warmTestExecutor(t, tc.imports)
			e.Warm()
			req := dataProfileRequest()
			req.TimeoutMS = 1500
			req.Source = tc.source
			started := time.Now()
			if _, err := e.Handle(t.Context(), req, nil, nil); err == nil || !strings.Contains(err.Error(), "deadline") {
				t.Fatalf("err = %v, want the deadline", err)
			}
			if elapsed := time.Since(started); elapsed > 15*time.Second {
				t.Fatalf("the run outlived its deadline by %s", elapsed)
			}
		})
	}
}

func TestOnlyTheDataProfileWarms(t *testing.T) {
	if New().Warm() != nil {
		t.Fatal("a standard guest started an interpreter before its run")
	}
}

// The import's CPU time is not the Run's.
func TestWarmImportIsNotChargedToTheRun(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("process CPU accounting reads /proc")
	}
	e := warmTestExecutor(t, "import time\nwhile time.process_time() < 1.5: pass\n"+fakeWarmImports)
	<-e.Warm()
	req := dataProfileRequest()
	req.TimeoutMS = 20_000
	req.Source = "def main(input, context): return 1"
	result, err := e.Handle(t.Context(), req, nil, nil)
	if err != nil || result.Status != api.ExecutionStatusSucceeded {
		t.Fatalf("result = %+v, %v", result, err)
	}
	if result.Usage.CPUTimeMS <= 0 || result.Usage.CPUTimeMS > 1000 {
		t.Fatalf("cpu_time_ms = %d, want the run's own share of an interpreter that used 1.5 s first", result.Usage.CPUTimeMS)
	}
}

// The real profile: NumPy's global generator is redrawn too, and a Run no
// longer spends its deadline on the import.
func TestWarmPythonDataProfile(t *testing.T) {
	interpreter := os.Getenv("FAAS_TEST_PYTHON_DATA")
	if interpreter == "" {
		t.Skip("set FAAS_TEST_PYTHON_DATA to a Python 3.13 environment with the pinned profile packages")
	}
	t.Setenv("PATH", filepath.Dir(interpreter)+string(os.PathListSeparator)+os.Getenv("PATH"))
	e := NewWithProfile(api.ExecutionProfilePythonDataV1)
	const ready = "os.write(3, b\"1\")\n"
	e.build = func(ctx context.Context, path string, args ...string) *exec.Cmd {
		args = append([]string(nil), args...)
		for i := range args {
			args[i] = strings.Replace(args[i], ready, "numpy.random.seed(1)\n"+ready, 1)
		}
		return exec.CommandContext(ctx, path, args...)
	}
	<-e.Warm()
	if !e.warm.ready {
		t.Fatal("the profile did not import")
	}
	req := dataProfileRequest()
	req.TimeoutMS = 20_000
	req.Source = "import numpy as np, pandas as pd\ndef main(input, context):\n    return {'draw': int(np.random.randint(2**31)), 'sum': int(pd.Series([1, 2]).sum())}\n"
	result, err := e.Handle(t.Context(), req, nil, nil)
	if err != nil || result.Status != api.ExecutionStatusSucceeded {
		t.Fatalf("result = %+v, %v", result, err)
	}
	t.Logf("wall_ms=%d", result.Usage.WallTimeMS)
	// 1791095845 is numpy.random.seed(1)'s first draw.
	if strings.Contains(string(result.Result), "1791095845") || !strings.Contains(string(result.Result), `"sum":3`) {
		t.Fatalf("result = %s, want a fresh draw", result.Result)
	}
}
