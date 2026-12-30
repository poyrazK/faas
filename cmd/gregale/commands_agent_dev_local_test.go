package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

func localAgent(t *testing.T, harness string) *agentLocalRun {
	t.Helper()
	m, err := gregalemanifest.ParseBytes([]byte("agents:\n  - name: triage\n    harness: " + harness + "\n    prompt: p.md\n    models: { openai: main }\n"))
	if err != nil {
		t.Fatal(err)
	}
	return &agentLocalRun{agent: m.Agents[0], dir: "/tmp/run", image: "img"}
}

func lookupIn(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) { v, ok := env[name]; return v, ok }
}

// adr: 20261223120000 §7 — a local run starts the deployed command, reaches
// the provider directly, and never puts a key in an argument list.
func TestAgentLocalRunCommand(t *testing.T) {
	r := localAgent(t, "{ preset: codex }")
	if err := r.wire("Triage it", lookupIn(nil)); err == nil || !strings.Contains(err.Error(), "OPENAI_API_KEY") {
		t.Fatalf("ran without a key: %v", err)
	}
	if err := r.wire("Triage it", lookupIn(map[string]string{"OPENAI_API_KEY": "sk-secret"})); err != nil {
		t.Fatal(err)
	}
	limits := "\n\n" + agentharness.LimitsNote(api.AgentRunTimeoutDefaultSec, 0)
	args := r.args("run-1")
	line := strings.Join(args, " ")
	for _, want := range []string{`model_providers.gregale.base_url="https://api.openai.com/v1"`, "--entrypoint sh img -c ", "--env OPENAI_API_KEY ",
		"--env GREGALE_RUN_TIMEOUT_SEC=" + strconv.Itoa(api.AgentRunTimeoutDefaultSec),
		"--cap-drop ALL", "--memory 1024m", "/tmp/run/work:/work"} {
		if !strings.Contains(line, want) {
			t.Errorf("command lacks %q:\n%s", want, line)
		}
	}
	if strings.Contains(line, "sk-secret") || args[len(args)-1] != "Triage it\n\n"+agentharness.RepositoryNote+limits {
		t.Errorf("command %q", args)
	}

	r = localAgent(t, "{ preset: codex }")
	r.noFiles = true
	if err := r.wire("Triage it", lookupIn(map[string]string{"OPENAI_API_KEY": "sk-secret"})); err != nil {
		t.Fatal(err)
	}
	if args := r.args("run-1"); !strings.Contains(strings.Join(args, " "), "--entrypoint codex img") || args[len(args)-1] != "Triage it"+limits {
		t.Errorf("without files: %q", args)
	}

	r = localAgent(t, "{ build: agents/triage, run: [node, agent.mjs, \"--task={prompt}\"], models: { openai: OPENAI_BASE_URL } }")
	if err := r.wire("Go", lookupIn(map[string]string{"OPENAI_API_KEY": "sk-secret", "OPENAI_BASE_URL": "http://proxy"})); err != nil {
		t.Fatal(err)
	}
	if args := r.args("run-1"); !slices.Equal(args[len(args)-3:], []string{"img", "agent.mjs", "--task=Go"}) || !slices.Contains(r.secrets, "OPENAI_BASE_URL") {
		t.Errorf("command %q, from the environment %q", args, r.secrets)
	}
}

// Codex sandboxes its commands in namespaces, which Docker's default
// confinement refuses. Only a command that uses that sandbox is given them.
func TestAgentLocalRunSandboxProfile(t *testing.T) {
	for harness, want := range map[string]bool{
		"{ preset: codex }":       true,
		"{ preset: claude-code }": false,
		`{ preset: codex, run: [codex, exec, -s, danger-full-access, "{prompt}"] }`: false,
		`{ preset: codex, run: [sh, -c, "codex exec --yolo hi"] }`:                  false,
		"{ build: agents/triage, run: [codex] }":                                    true,
		`{ build: agents/triage, run: [sh, -c, "cd x && /usr/bin/codex exec"] }`:    true,
		`{ preset: claude-code, run: [claude, -p, "Review; codex {prompt}"] }`:      false,
		"{ build: agents/triage, run: [node, agent.mjs, --dir, codex] }":            false,
	} {
		r := localAgent(t, harness)
		if slices.Contains(r.containerArgs("run-1"), "apparmor=unconfined") {
			t.Errorf("%s: names AppArmor to a Docker without it", harness)
		}
		r.appArmor = true
		args := r.containerArgs("run-1")
		for option, want := range map[string]bool{
			"seccomp=/tmp/run/seccomp.json": want,
			"apparmor=unconfined":           want,
		} {
			if got := slices.Contains(args, option); got != want {
				t.Errorf("%s: %s = %v, want %v", harness, option, got, want)
			}
		}
		if err := r.refuseRoot("linux", 0); (err != nil) != want {
			t.Errorf("%s: as root: %v", harness, err)
		}
		if err := errors.Join(r.refuseRoot("linux", 1000), r.refuseRoot("darwin", 0)); err != nil {
			t.Errorf("%s: %v", harness, err)
		}
		if !slices.Contains(args, "no-new-privileges") || !slices.Contains(args, "ALL") {
			t.Errorf("%s: %q", harness, args)
		}
	}
}

func TestStartsCodex(t *testing.T) {
	for _, command := range [][]string{
		{"codex", "exec"}, {"/usr/bin/codex"}, {"npx", "-y", "@openai/codex@1", "exec"}, {"env", "A=1", "codex"},
		{"tini", "--", "codex"}, {"sh", "-c", "cd x && codex exec"}, {"/bin/bash", "-lc", "A=1 codex"},
		{"sh", "-c", "set -e\nif codex exec; then echo; fi"}, {"sh", "-c", "out=$(codex exec)"},
	} {
		if !startsCodex(command) {
			t.Errorf("%q does not start Codex", command)
		}
	}
	for _, command := range [][]string{
		nil, {"node", "agent.mjs", "codex"}, {"node", "a.mjs", "--model", "gpt-5-codex"}, {"claude", "-p", "Fix; codex x"},
		{"sh", "-c"}, {"sh", "run.sh", "codex"}, {"sh", "-c", "cd codex && node a.mjs"}, {"codex-like"}, {"npx", "codex-lint"},
	} {
		if startsCodex(command) {
			t.Errorf("%q starts Codex", command)
		}
	}
}

// The run's profile is Docker's default plus one rule.
func TestAgentLocalSeccomp(t *testing.T) {
	type profile struct {
		DefaultAction string
		Syscalls      []struct {
			Names              []string
			Action             string
			Args               []any
			Includes, Excludes map[string]any
		}
	}
	var base, got profile
	raw, err := agentLocalSeccomp()
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(json.Unmarshal(dockerSeccomp, &base), json.Unmarshal(raw, &got)); err != nil {
		t.Fatal(err)
	}
	last := len(got.Syscalls) - 1
	if got.DefaultAction != "SCMP_ACT_ERRNO" || last < 1 || !reflect.DeepEqual(got.Syscalls[:last], base.Syscalls) {
		t.Fatalf("the profile is not Docker's default plus one rule")
	}
	if !slices.Equal(got.Syscalls[last].Names, agentLocalNamespaceCalls) || got.Syscalls[last].Action != "SCMP_ACT_ALLOW" {
		t.Errorf("added rule %+v", got.Syscalls[last])
	}
}

// Docker's own failure is not blamed on Codex's sandbox.
func TestAgentLocalSandboxError(t *testing.T) {
	for code, want := range map[string]string{
		"125": "docker could not start the container: Error response from daemon: no bridge",
		"1":   "Ubuntu 24.04",
	} {
		err := exec.Command("sh", "-c", "exit "+code).Run() //nolint:noctx // a test's one-shot.
		got := agentLocalSandboxError(err, "docker: Error response from daemon: no bridge\n\nRun 'docker run --help' for more information\n")
		if !strings.Contains(got.Error(), want) || strings.Contains(got.Error(), "\x1b") {
			t.Errorf("exit %s: %v, want %q", code, got, want)
		}
	}
}

// The run gets a copy of the working files, without what Git ignores.
func TestAgentLocalRunFilesAndOutputs(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"a.txt": "a", "p.md": "Hi"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	r := &agentLocalRun{dir: t.TempDir()}
	if err := r.stage(agentDevOptions{dir: dir}, "Hi", []byte(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{"input/prompt.txt": "Hi", "input/event.json": `{"n":1}`, "input/repo/a.txt": "a"} {
		if got, err := os.ReadFile(filepath.Join(r.dir, name)); err != nil || string(got) != want {
			t.Errorf("%s = %q, %v", name, got, err)
		}
	}
	out := filepath.Join(r.dir, "work", "output")
	if err := os.WriteFile(filepath.Join(out, "result.json"), []byte("{\"verdict\":\"ok\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "report.md"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/hosts", filepath.Join(out, "link")); err != nil {
		t.Fatal(err)
	}
	var report agentLocalReport
	if err := r.readOutputs(&report); err != nil || string(report.Result) != `{"verdict":"ok"}` || !slices.Equal(report.Files, []string{"report.md"}) {
		t.Fatalf("report %+v, %v", report, err)
	}
	r.clean(true)
	if _, err := os.Stat(filepath.Join(r.dir, "home")); !os.IsNotExist(err) {
		t.Error("the harness's home was kept")
	}
	if _, err := os.Stat(filepath.Join(out, "report.md")); err != nil {
		t.Error("the output files are gone")
	}
}

func TestAgentDevLocalFlags(t *testing.T) {
	if o, ok := parseAgentDev([]string{"triage", "--local", "--no-files"}); !ok || !o.local {
		t.Fatalf("options %+v, %v", o, ok)
	}
	for _, flags := range [][]string{{"--deliver"}, {"--app", "shop"}, {"--checkout", "a/b@c"}, {"--github", "a/b#1"}} {
		if _, ok := parseAgentDev(append([]string{"triage", "--local"}, flags...)); ok {
			t.Errorf("--local accepted %v", flags)
		}
	}
}

func TestPresetDockerfilePinsTheHarness(t *testing.T) {
	for _, p := range agentpresets.All() {
		if !strings.Contains(presetDockerfile(p), " "+p.Package+"@"+p.Version+"\n") {
			t.Errorf("%s: %s", p.Name, presetDockerfile(p))
		}
	}
}
