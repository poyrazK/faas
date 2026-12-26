//go:build metal

// adr: 20261027090010 amendment 1 — each preset harness starts in the run's
// repository, edits it, runs a command there and writes the run's result.
// adr: 20261224190100 — a result its schema refuses gets one repair turn in
// the same conversation, and the repository's changes come back.
package fcvm

import (
	"encoding/json"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalAgentRunRepository(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	r := workspaceRunner{base: base, layer: agentRunLayer(t),
		m: NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)}
	const origin = "http://127.0.0.1:8099"
	// What the model asks the harness's shell for. It reads by a relative
	// name, so it passes only in the repository.
	const work = `grep -q "hello repo" README.md && echo edited >> README.md && cp README.md /work/output/readme.md && echo '{"ok":true}' > /work/output/result.json`
	const script = `python3 /input/model.py 8099 /tmp/requests "$WORK" &
i=0; until node -e 'fetch("` + origin + `").then(()=>process.exit(0),()=>process.exit(1))'; do i=$((i+1)); [ $i -lt 50 ] || exit 90; sleep 0.2; done
"$@" </dev/null; rc=$?; cat /tmp/requests; exit $rc`
	for _, preset := range agentpresets.All() {
		t.Run(preset.Name, func(t *testing.T) {
			env := map[string]string{"OPENAI_API_KEY": "stub", "ANTHROPIC_API_KEY": "stub", "OPENAI_BASE_URL": origin + "/v1",
				"ANTHROPIC_BASE_URL": origin, "WORK": work}
			if preset.Name == "opencode" {
				env["ANTHROPIC_BASE_URL"] += "/v1"
			}
			for k, v := range preset.Env {
				env[k] = v
			}
			command := agentharness.WirePermissions(env, slices.Clone(preset.Run), preset, true)
			command = agentharness.StartInRepository(agentharness.WireModels(env, command, preset, true))
			for i := range command {
				command[i] = strings.ReplaceAll(command[i], agentpresets.PromptPlaceholder, "Check the repository.")
			}
			req := workspaceRequest(180, nil, append([]string{"sh", "-c", script, "sh"}, command...)...)
			req.KeepWorkspace, req.Env = nil, env
			req.Files = append(req.Files, agentrunproto.File{Path: "model.py", Content: agentModelStub})
			input, checkout := metalInputImage(t)
			req.Checkout = &checkout
			got := r.run(t, "agent-repo-"+preset.Name, req, input, nil, nil)
			if got.Status != agentrunproto.StatusSucceeded || !strings.Contains(string(got.Result.Result), `"ok":true`) {
				t.Fatalf("status %s exit %d failure %q result %s\nstdout %s\nstderr %s",
					got.Status, got.ExitCode, got.FailureCode, got.Result.Result, got.Stdout, got.Stderr)
			}
			if i := slices.IndexFunc(got.Files, func(f agentrunproto.OutputFile) bool { return f.Name == "readme.md" }); i < 0 ||
				string(got.Files[i].Content) != "hello repoedited\n" {
				t.Fatalf("output files %+v", got.Files)
			}
		})
	}
}

func TestMetalAgentRunResults(t *testing.T) {
	kernel, base := os.Getenv("FAAS_TEST_KERNEL"), os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE (an agent-base ext4 with this checkout's guest-init)")
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	r := workspaceRunner{base: base, layer: agentRunLayer(t),
		m: NewManager(wire.ExecRunner{}, newMetalVMM(t, 120*time.Second), Paths{Kernel: kernel}, os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil)}
	const origin = "http://127.0.0.1:8099"
	// The model asks for this in each turn. The first result lacks "verdict";
	// the second turn, which starts in the repository again, adds it.
	const work = `if grep -q edited README.md; then echo '{"verdict":"ok"}' > /work/output/result.json; else echo edited >> README.md; rm bin/run; echo new > new.txt; echo '{}' > /work/output/result.json; fi`
	const script = `rm -f /tmp/requests; python3 /input/model.py 8099 /tmp/requests "$WORK" & model=$!
i=0; until node -e 'fetch("` + origin + `").then(()=>process.exit(0),()=>process.exit(1))'; do i=$((i+1)); [ $i -lt 50 ] || exit 90; sleep 0.2; done
"$@" </dev/null; rc=$?; cat /tmp/requests; kill $model; exit $rc`
	for _, preset := range agentpresets.All() {
		t.Run(preset.Name, func(t *testing.T) {
			env := map[string]string{"OPENAI_API_KEY": "stub", "ANTHROPIC_API_KEY": "stub", "OPENAI_BASE_URL": origin + "/v1",
				"ANTHROPIC_BASE_URL": origin, "WORK": work}
			if preset.Name == "opencode" {
				env["ANTHROPIC_BASE_URL"] += "/v1"
			}
			for k, v := range preset.Env {
				env[k] = v
			}
			// As agentd wires a run's command and its repair turn.
			wired := func(argv []string) []string {
				command := agentharness.WirePermissions(env, slices.Clone(argv), preset, true)
				command = agentharness.StartInRepository(agentharness.WireModels(env, command, preset, true))
				return append([]string{"sh", "-c", script, "sh"}, command...)
			}
			command := wired(preset.Run)
			for i := range command {
				command[i] = strings.ReplaceAll(command[i], agentpresets.PromptPlaceholder, "FIRSTWORD")
			}
			req := workspaceRequest(240, nil, command...)
			req.KeepWorkspace, req.Env = nil, env
			req.Files = append(req.Files, agentrunproto.File{Path: "model.py", Content: agentModelStub})
			req.Repair = &agentrunproto.Repair{Command: wired(preset.Continue),
				Schema: []byte(`{"type":"object","required":["verdict"],"properties":{"verdict":{"type":"string"}}}`)}
			req.Changes = &agentrunproto.Changes{MaxFiles: 10, MaxBytes: 4096}
			input, checkout := metalInputImage(t)
			req.Checkout = &checkout
			got := r.run(t, "agent-fix-"+preset.Name, req, input, nil, nil)
			if got.Status != agentrunproto.StatusSucceeded || !strings.Contains(string(got.Result.Result), `"verdict":"ok"`) {
				t.Fatalf("status %s exit %d failure %q %q result %s\nstdout %s\nstderr %s",
					got.Status, got.ExitCode, got.FailureCode, got.FailureMessage, got.Result.Result, got.Stdout, got.Stderr)
			}
			if !strings.Contains(string(got.Stderr), "the result was not accepted") {
				t.Fatalf("no repair turn\nstderr %s", got.Stderr)
			}
			if turns := strings.Split(string(got.Stdout), "REQUEST "); !strings.Contains(turns[len(turns)-1], "FIRSTWORD") {
				t.Fatalf("the repair turn lost the conversation\nstdout %s", got.Stdout)
			}
			i := slices.IndexFunc(got.Files, func(f agentrunproto.OutputFile) bool { return f.Name == api.AgentRepositoryChangesFile })
			if i < 0 {
				t.Fatalf("output files %+v", got.Files)
			}
			var changes agentrunproto.RepositoryChanges
			if err := json.Unmarshal(got.Files[i].Content, &changes); err != nil || changes.Error != "" {
				t.Fatalf("changes %s %v", got.Files[i].Content, err)
			}
			byPath := map[string]agentrunproto.RepositoryChange{}
			for _, c := range changes.Files {
				byPath[c.Path] = c
			}
			if len(byPath) != 3 || string(byPath["README.md"].Content) != "hello repoedited\n" || !byPath["bin/run"].Deleted || string(byPath["new.txt"].Content) != "new\n" {
				t.Fatalf("changes %+v", changes.Files)
			}
		})
	}
}
