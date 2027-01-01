package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

func agentRequest() agentrunproto.Request {
	return agentrunproto.Request{Version: agentrunproto.Version, RunID: "r", Command: []string{"true"}, TimeoutSec: 5,
		MaxLogBytes: 1024, MaxResultBytes: 64, MaxOutputFiles: 2, MaxOutputBytes: 16}
}

func TestValidateAgentManifest(t *testing.T) {
	if err := validateAgentManifest([]byte(`{"kind":"agent","version":1}`)); err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{`{"kind":"agent","version":2}`, `{"kind":"job","version":1}`, `{"kind":"agent","version":1} {}`,
		`{"kind":"agent","version":1,"command":["sh"]}`, `nope`} {
		if validateAgentManifest([]byte(data)) == nil {
			t.Errorf("accepted %s", data)
		}
	}
}

func TestStageAgentInputs(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "input")
	files := []agentrunproto.File{{Path: "prompt.txt", Content: []byte("p")}, {Path: "steps/plan/out.json", Content: []byte("{}")}}
	if err := stageAgentInputs(dir, files); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		data, err := os.ReadFile(filepath.Join(dir, f.Path))
		if err != nil || string(data) != string(f.Content) {
			t.Fatalf("%s: %q %v", f.Path, data, err)
		}
	}
	info, _ := os.Stat(filepath.Join(dir, "prompt.txt"))
	if info.Mode().Perm() != 0o644 {
		t.Fatalf("input mode %v", info.Mode())
	}
	if err := stageAgentInputs(dir, []agentrunproto.File{{Path: "../escape"}}); err == nil {
		t.Fatal("escaping path staged")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dir), "escape")); err == nil {
		t.Fatal("file written outside the input directory")
	}
}

func TestCollectAgentOutputs(t *testing.T) {
	write := func(t *testing.T, dir, name, data string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("result and files", func(t *testing.T) {
		dir := t.TempDir()
		write(t, dir, "result.json", `{"verdict":"ok"}`)
		write(t, dir, "reports/a.md", "aaaa")
		secret := filepath.Join(t.TempDir(), "secret")
		write(t, filepath.Dir(secret), "secret", "do not read")
		if err := os.Symlink(secret, filepath.Join(dir, "link")); err != nil {
			t.Fatal(err)
		}
		out, err := collectAgentOutputs(dir, agentRequest(), nil, false)
		if err != nil || out.failureCode != "" {
			t.Fatalf("%+v %v", out, err)
		}
		if string(out.result) != `{"verdict":"ok"}` || len(out.files) != 1 || out.files[0].Name != "reports/a.md" {
			t.Fatalf("outputs %+v (symlinks are never followed)", out)
		}
	})
	for name, files := range map[string]map[string]string{
		"result not an object": {"result.json": `[1]`},
		"result too big":       {"result.json": `{"x":"` + strings.Repeat("y", 64) + `"}`},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for n, d := range files {
				write(t, dir, n, d)
			}
			out, err := collectAgentOutputs(dir, agentRequest(), nil, false)
			if err != nil || out.failureCode != agentrunproto.FailureInvalidResult || out.result != nil {
				t.Fatalf("%+v %v", out, err)
			}
		})
	}
	for name, files := range map[string]map[string]string{
		"too many files": {"a": "1", "b": "2", "c": "3"},
		"too many bytes": {"a": strings.Repeat("x", 17)},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for n, d := range files {
				write(t, dir, n, d)
			}
			out, err := collectAgentOutputs(dir, agentRequest(), nil, false)
			if err != nil || out.failureCode != agentrunproto.FailureOutputLimit || len(out.files) != 0 {
				t.Fatalf("%+v %v", out, err)
			}
		})
	}
	if out, err := collectAgentOutputs(filepath.Join(t.TempDir(), "missing"), agentRequest(), nil, false); err != nil || out.result != nil {
		t.Fatalf("missing output dir: %+v %v", out, err)
	}
}

func TestAgentRunStatus(t *testing.T) {
	for _, tc := range []struct {
		payload JobExitPayload
		oom     bool
		status  agentrunproto.Status
		failure string
	}{
		{JobExitPayload{ErrorClass: "succeeded"}, false, agentrunproto.StatusSucceeded, ""},
		{JobExitPayload{ErrorClass: "timeout", ExitCode: 124}, true, agentrunproto.StatusTimedOut, ""},
		{JobExitPayload{ErrorClass: "cancelled", ExitCode: 143}, false, agentrunproto.StatusCancelled, ""},
		{JobExitPayload{ErrorClass: "infra", ExitCode: 137, Signal: 9}, true, agentrunproto.StatusOutOfMemory, ""},
		{JobExitPayload{ErrorClass: "oom", ExitCode: 137}, true, agentrunproto.StatusOutOfMemory, ""},
		{JobExitPayload{ErrorClass: "infra", ExitCode: 137, Signal: 9}, false, agentrunproto.StatusFailed, ""},
		{JobExitPayload{ErrorClass: "infra", ExitCode: 127}, false, agentrunproto.StatusFailed, agentrunproto.FailureInfra},
		{JobExitPayload{ErrorClass: "failed", ExitCode: 2}, true, agentrunproto.StatusFailed, ""},
	} {
		status, failure := agentRunStatus(tc.payload, tc.oom)
		if status != tc.status || failure != tc.failure {
			t.Errorf("%+v oom=%v: %s %q, want %s %q", tc.payload, tc.oom, status, failure, tc.status, tc.failure)
		}
	}
}

func TestOOMKillCount(t *testing.T) {
	vmstat := "nr_free_pages 100\noom_kill 3\npgfault 9\n"
	if n := oomKillCount(strings.NewReader(vmstat)); n != 3 {
		t.Fatalf("oom_kill = %d", n)
	}
	if n := oomKillCount(strings.NewReader("nr_free_pages 1\n")); n != 0 {
		t.Fatalf("missing counter = %d", n)
	}
	if runtime.GOOS == "linux" {
		f, err := os.Open("/proc/vmstat") //nolint:forbidigo // the kernel's own counters, not a customer path
		if err == nil {
			defer f.Close()
			_ = oomKillCount(f) // a real kernel's file parses
		}
	}
}

func TestAgentRunEnv(t *testing.T) {
	env := agentRunEnv("/home/node", nil, map[string]string{"OPENAI_BASE_URL": "http://relay", "HOME": "/override"})
	slices.Sort(env)
	joined := strings.Join(env, "\n")
	for _, want := range []string{"HOME=/override", "OPENAI_BASE_URL=http://relay", "USER=app", "TMPDIR=/tmp"} {
		if !strings.Contains(joined, want) {
			t.Errorf("env lacks %s:\n%s", want, joined)
		}
	}
	if _, err := json.Marshal(env); err != nil {
		t.Fatal(err)
	}
}

// agentd builds model base URLs from agentrunproto's copy of the endpoint.
func TestAgentRunRelayEndpointMatchesGuestInit(t *testing.T) {
	if OutboundRelayEndpoint != agentrunproto.OutboundRelayEndpoint {
		t.Fatalf("guest-init serves %s but agentd points harnesses at %s", OutboundRelayEndpoint, agentrunproto.OutboundRelayEndpoint)
	}
	env := strings.Join(agentRunEnv("/home/app", nil, map[string]string{"GREGALE_OUTBOUND_URL": "http://elsewhere"}), "\n")
	if !strings.Contains(env, "GREGALE_OUTBOUND_URL="+OutboundRelayEndpoint) || strings.Contains(env, "elsewhere") {
		t.Fatalf("relay URL not platform-owned: %s", env)
	}
}

func TestAgentContextLower(t *testing.T) {
	if got := agentContextLower("/run/c", false); got != "/run/c/src" {
		t.Fatalf("source only: %q", got)
	}
	// Source comes first, so it wins over a dependency path of the same name.
	if got := agentContextLower("/run/c", true); got != "/run/c/src:/run/c/deps" {
		t.Fatalf("with deps: %q", got)
	}
}

// adr: 20261223120000 §6 — an agent's own image brings its ENV; HOME, the
// run's values and the relay URL stay the platform's.
func TestAgentImageEnv(t *testing.T) {
	image, err := agentImageEnv(fstest.MapFS{"etc/faas/app.json": {Data: []byte(`{"env":{"PATH":"/opt/bin","HOME":"/root","MODE":"image"}}`)}})
	if err != nil {
		t.Fatal(err)
	}
	env := strings.Join(agentRunEnv("/home/app", image, map[string]string{"MODE": "run"}), "\n") + "\n"
	for _, want := range []string{"PATH=/opt/bin\n", "HOME=/home/app\n", "MODE=run\n"} {
		if !strings.Contains(env, want) {
			t.Errorf("env lacks %q:\n%s", want, env)
		}
	}
	if image, err := agentImageEnv(fstest.MapFS{}); err != nil || image != nil {
		t.Errorf("the preset base: %v, %v", image, err)
	}
	if _, err := agentImageEnv(fstest.MapFS{"etc/faas/app.json": {Data: []byte("{")}}); err == nil {
		t.Error("accepted a damaged manifest")
	}
}

// adr: 20261027090010 amendment 2 — a run that did not succeed returns what is
// valid and fits, and never a failure of its own.
func TestCollectPartialAgentOutputs(t *testing.T) {
	dir, req := t.TempDir(), agentRequest()
	for name, body := range map[string]string{"result.json": `{"cut":`, "a.md": "kept", "b.bin": strings.Repeat("x", req.MaxOutputBytes+1), "c.md": "kept"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := collectAgentOutputs(dir, req, nil, true)
	if err != nil || out.failureCode != "" || out.result != nil || len(out.files) != 2 || out.files[0].Name != "a.md" || out.files[1].Name != "c.md" {
		t.Fatalf("%+v, %v", out, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "result.json"), []byte(`{"done":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := collectAgentOutputs(dir, req, nil, true); err != nil || string(out.result) != `{"done":1}` {
		t.Fatalf("%+v, %v", out, err)
	}
}

// adr: 20261224213000 amendment 3 — files an earlier run left in a restored
// workspace are not this run's outputs and do not use up its limits.
func TestCollectAgentOutputsLeavesRestoredFiles(t *testing.T) {
	dir, req := t.TempDir(), agentRequest() // at most 2 files, 16 bytes
	write := func(name, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Unix(1000, 0)
	for _, name := range []string{"a.md", "b.md", "c/d.md", "e.md"} {
		write(name, "0123456789")
		if err := os.Chtimes(filepath.Join(dir, name), old, old); err != nil {
			t.Fatal(err)
		}
	}
	restored, err := restoredOutputs(dir)
	if err != nil || len(restored) != 4 {
		t.Fatalf("%v, %v", restored, err)
	}
	write("b.md", "9876543210") // changed in place, with the same size
	write("new.md", "new")
	for _, partial := range []bool{false, true} {
		out, err := collectAgentOutputs(dir, req, restored, partial)
		if err != nil || out.failureCode != "" || len(out.files) != 2 || out.files[0].Name != "b.md" || out.files[1].Name != "new.md" {
			t.Errorf("partial %v: %+v, %v", partial, out, err)
		}
	}
	if out, err := collectAgentOutputs(dir, req, nil, false); err != nil || out.failureCode != agentrunproto.FailureOutputLimit {
		t.Errorf("a fresh run: %+v, %v", out, err)
	}
}

// adr: 20261223080000 amendment 1 — nobody got the files of a run that did
// not succeed, so the run that continues it returns them, as far as they fit.
func TestAgentOutputsWithKept(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"a.md": "kept", "big.md": "0123456789abcdef", "gone.md": "x", "z.md": "last"} {
		write(name, body)
	}
	restored, err := restoredOutputs(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "gone.md")); err != nil {
		t.Fatal(err)
	}
	write("new.md", "new")
	for _, tc := range []struct {
		env      string
		maxFiles int
		want     []string
		dropped  []string
	}{
		{"", 9, []string{"new.md"}, nil},
		{"1", 9, []string{"new.md", "a.md", "z.md"}, []string{"big.md"}}, // big.md does not fit in 16 bytes beside new.md
		{"1", 2, []string{"new.md", "a.md"}, []string{"big.md", "z.md"}},
	} {
		req := agentRequest() // at most 16 bytes
		req.MaxOutputFiles, req.Env = tc.maxFiles, map[string]string{agentrunproto.ReturnKeptOutputsEnv: tc.env}
		for _, partial := range []bool{false, true} {
			out, err := agentOutputsWithKept(dir, req, restored, partial)
			var got []string
			for _, f := range out.files {
				got = append(got, f.Name)
			}
			if err != nil || out.failureCode != "" || !slices.Equal(got, tc.want) || !slices.Equal(out.dropped, tc.dropped) {
				t.Errorf("env %q, %d files, partial %v: %v, dropped %v, %q, %v; want %v, dropped %v", tc.env, tc.maxFiles, partial, got, out.dropped, out.failureCode, err, tc.want, tc.dropped)
			}
		}
	}
	var log strings.Builder
	if noteDroppedOutputs(&log, nil); log.Len() != 0 {
		t.Errorf("nothing was dropped: %q", log.String())
	}
	noteDroppedOutputs(&log, slices.Repeat([]string{"big.md"}, droppedOutputsNamed+2))
	if got := log.String(); strings.Count(got, `"big.md"`) != droppedOutputsNamed || !strings.HasSuffix(got, " and 2 more\n") {
		t.Errorf("the run's log says %q", got)
	}
}

func TestAgentRunDeadline(t *testing.T) {
	now := time.Unix(1000, 0)
	if got := agentRunDeadline(nil, map[string]string{api.AgentRunTimeoutEnv: "90"}, now); len(got) != 1 || got[0] != "GREGALE_RUN_DEADLINE=1090" {
		t.Errorf("%q", got)
	}
	for _, v := range []string{"", "0", "x"} {
		if got := agentRunDeadline(nil, map[string]string{api.AgentRunTimeoutEnv: v}, now); len(got) != 0 {
			t.Errorf("%q: %q", v, got)
		}
	}
}

// One entry that cannot be read costs a stopped run only that entry.
func TestCollectPartialAgentOutputsSkipsUnreadable(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads every file")
	}
	dir := t.TempDir()
	for name, mode := range map[string]os.FileMode{"a.tmp": 0, "b.md": 0o600} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("kept"), mode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "aa"), 0); err != nil {
		t.Fatal(err)
	}
	if out, err := collectAgentOutputs(dir, agentRequest(), nil, true); err != nil || len(out.files) != 1 || out.files[0].Name != "b.md" {
		t.Fatalf("%+v, %v", out, err)
	}
	if _, err := collectAgentOutputs(dir, agentRequest(), nil, false); err == nil {
		t.Fatal("a successful run lost an output silently")
	}
}
