package main

import (
	"bytes"
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// agentLocalProviders is how a local run reaches a model provider: directly,
// with the key in the caller's environment. base is the default of the
// provider's base-URL variable for harnesses that must be told one.
var agentLocalProviders = map[string]struct{ key, base string }{
	api.AgentModelOpenAI:    {key: "OPENAI_API_KEY", base: "https://api.openai.com/v1"},
	api.AgentModelAnthropic: {key: "ANTHROPIC_API_KEY"},
}

// agentLocalRun is one run in a container on this machine (ADR-20261223120000
// §7). dir holds what the container sees: input, work and home.
type agentLocalRun struct {
	agent   gregalemanifest.AgentConfig
	image   string
	dir     string
	command []string
	// env is set in the container; secrets are the variables it takes from
	// this process, by name, so their values never enter an argument list.
	env     map[string]string
	secrets []string
}

// cmdAgentDevLocal runs one agent of the local gregale.yaml in a container
// on this machine. It needs no login and never talks to Gregale.
func cmdAgentDevLocal(o agentDevOptions) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := dockerAnswers(ctx); err != nil {
		return printErr("Docker is not available", err)
	}
	run, err := newAgentLocalRun(o)
	if err != nil {
		return printErr("Could not prepare the run", err)
	}
	keep := false
	defer func() { run.clean(keep) }()
	run.warnDifferences()
	if err := run.buildImage(ctx, o.dir); err != nil {
		return printErr("Could not build the agent's image", err)
	}
	if err := run.checkSandbox(ctx); err != nil {
		return printErr("Could not start Codex's sandbox", err)
	}
	report, err := run.start(ctx)
	if ctx.Err() != nil {
		PrintWarn(osStderr, "Run cancelled")
		return 130
	}
	if err != nil {
		return printErr("Could not run the agent", err)
	}
	keep = len(report.Files) > 0
	return report.print()
}

// agentLocalDockerWait bounds the first call to Docker: a stuck Docker accepts
// connections and never answers.
const agentLocalDockerWait = 20 * time.Second

func dockerAnswers(ctx context.Context) error {
	limited, cancel := context.WithTimeout(ctx, agentLocalDockerWait)
	defer cancel()
	err := exec.CommandContext(limited, "docker", "info", "--format", "{{.ServerVersion}}").Run()
	if err == nil {
		return nil
	}
	if limited.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("Docker did not answer within %s; restart it, or run without --local", agentLocalDockerWait) //nolint:staticcheck // a product name.
	}
	return errors.New("--local runs the agent in a container; install and start Docker, or run without --local")
}

func newAgentLocalRun(o agentDevOptions) (*agentLocalRun, error) {
	req, err := agentDevRequest(o)
	if err != nil {
		return nil, err
	}
	m, err := gregalemanifest.ParseBytes([]byte(req.Manifest))
	if err != nil {
		return nil, err
	}
	run := &agentLocalRun{agent: m.Agents[0]}
	inputs := []byte(req.Inputs)
	if len(inputs) == 0 {
		inputs = []byte(`{}`)
	}
	prompt := agentharness.RenderPrompt(req.Prompt, nil, inputs)
	if err := run.wire(prompt, os.LookupEnv); err != nil {
		return nil, err
	}
	if run.dir, err = os.MkdirTemp("", "gregale-agent-local-*"); err != nil {
		return nil, err
	}
	if err := run.stage(o, prompt, inputs); err != nil {
		run.clean(false)
		return nil, err
	}
	return run, nil
}

// wire sets the command and environment. The command is the deployed one;
// only the model provider is reached directly instead of through Gregale.
func (r *agentLocalRun) wire(prompt string, lookup func(string) (string, bool)) error {
	h := r.agent.Harness
	preset, isPreset := agentpresets.Lookup(h.Preset)
	command, models := h.Run, h.Models
	r.env = map[string]string{"HOME": "/home/gregale", "USER": "app", "LANG": "C.UTF-8"}
	if isPreset {
		maps.Copy(r.env, preset.Env)
		if len(models) == 0 {
			models = preset.Models
		}
		if len(command) == 0 {
			command = preset.Run
		}
	}
	wiring := map[string]string{}
	for _, provider := range slices.Sorted(maps.Keys(r.agent.Models)) {
		p, known := agentLocalProviders[provider]
		if !known {
			return fmt.Errorf("models.%s: a local run cannot reach this provider", provider)
		}
		if value, ok := lookup(p.key); !ok || value == "" {
			return fmt.Errorf("set %s: a local run calls the model provider with your own key", p.key)
		}
		r.secrets = append(r.secrets, p.key)
		variable := models[provider]
		if variable == "" {
			continue
		}
		if value, ok := lookup(variable); ok && value != "" {
			wiring[variable] = value
			r.secrets = append(r.secrets, variable)
		} else if p.base != "" {
			r.env[variable], wiring[variable] = p.base, p.base
		}
	}
	command = agentharness.WireModels(wiring, command, preset, isPreset && slices.Equal(command, preset.Run))
	r.command = make([]string, len(command))
	for i, arg := range command {
		r.command[i] = strings.ReplaceAll(arg, agentpresets.PromptPlaceholder, prompt)
	}
	return nil
}

// stage writes the run's files the way a run on Gregale finds them: the
// prompt, the inputs and a copy of the working files under /input, and an
// empty /work. The agent never sees the original files.
func (r *agentLocalRun) stage(o agentDevOptions, prompt string, inputs []byte) error {
	for _, dir := range []string{"input", "work/output", "home"} {
		if err := os.MkdirAll(filepath.Join(r.dir, filepath.FromSlash(dir)), 0o755); err != nil {
			return err
		}
	}
	for name, content := range map[string][]byte{"prompt.txt": []byte(prompt), "event.json": inputs} {
		if err := os.WriteFile(filepath.Join(r.dir, "input", name), content, 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(r.dir, agentLocalSeccompFile), agentLocalSeccomp, 0o600); err != nil {
		return err
	}
	if o.noFiles {
		return nil
	}
	archive, _, err := packAgentDevSource(o.dir, "workspace")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(archive) }()
	f, err := os.Open(archive) //nolint:forbidigo // the archive this command just wrote.
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return agentrunproto.ExtractCheckout(f, filepath.Join(r.dir, "input", agentrunproto.CheckoutDir), agentrunproto.Checkout{
		MaxExtractedBytes: slices.Max(api.AgentCheckoutExtractedMaxBytes[:]), MaxEntries: api.AgentCheckoutEntriesMax})
}

// warnDifferences names what the agent declares and a local run leaves out.
func (r *agentLocalRun) warnDifferences() {
	var tools []string
	for tool, mode := range r.agent.Tools {
		if mode != api.AgentCapabilityDeny {
			tools = append(tools, tool)
		}
	}
	if len(tools) > 0 {
		slices.Sort(tools)
		PrintWarn(osStderr, "Gregale's tools are not available in a local run: %s", terminalSafe(strings.Join(tools, ", ")))
	}
	if r.agent.BudgetUSD != "" {
		PrintWarn(osStderr, "budget_usd is not enforced in a local run; the model provider bills your own key")
	}
}

// presetDockerfile installs a preset's harness at the version Gregale runs.
func presetDockerfile(p agentpresets.Preset) string {
	return "FROM node:22-alpine\n" +
		"RUN apk add --no-cache bash git python3 ripgrep\n" +
		"RUN npm install --global --no-fund --no-audit " + p.Package + "@" + p.Version + "\n"
}

// buildImage builds the agent's folder, or a small image with the preset's
// harness. Docker's cache keeps a second run fast.
func (r *agentLocalRun) buildImage(ctx context.Context, dir string) error {
	var cmd *exec.Cmd
	if build := r.agent.BuildDir(); build != "" {
		r.image = "gregale-agent-local:" + r.agent.Name
		// The same files a deploy sends, not the folder as it is on disk.
		archive, _, err := packAgentDevSource(filepath.Join(dir, filepath.FromSlash(build)), "")
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(archive) }()
		f, err := os.Open(archive) //nolint:forbidigo // the archive this command just wrote.
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		cmd = exec.CommandContext(ctx, "docker", "build", "--tag", r.image, "-")
		cmd.Stdin = f
	} else {
		preset, _ := agentpresets.Lookup(r.agent.Harness.Preset)
		r.image = "gregale-agent-preset:" + preset.Name + "-" + preset.Version
		if exec.CommandContext(ctx, "docker", "image", "inspect", r.image).Run() == nil {
			return nil
		}
		cmd = exec.CommandContext(ctx, "docker", "build", "--tag", r.image, "-")
		cmd.Stdin = strings.NewReader(presetDockerfile(preset))
	}
	if !jsonOutput {
		PrintProgress(osStdout, "Building the agent's image")
	}
	cmd.Stdout, cmd.Stderr = osStderr, osStderr
	return cmd.Run()
}

// agentLocalSeccomp lets a container's processes make namespaces and mounts,
// which Docker's default profile refuses and Codex's sandbox (bubblewrap)
// needs. It refuses the other calls the default profile keeps from a
// container without capabilities.
//
//go:embed agent_local_seccomp.json
var agentLocalSeccomp []byte

const agentLocalSeccompFile = "seccomp.json"

// needsNamespaces reports whether the agent may sandbox its own commands:
// Codex does, and an image of the agent's own may run Codex.
func (r *agentLocalRun) needsNamespaces() bool {
	return r.agent.Harness.Preset == "codex" || r.agent.BuildDir() != ""
}

// checkSandbox tries Codex's own sandbox in the container before the run.
// Where the machine refuses it, Codex starts but each of its commands fails.
func (r *agentLocalRun) checkSandbox(ctx context.Context) error {
	if r.agent.Harness.Preset != "codex" {
		return nil
	}
	args := append(r.containerArgs(), "--entrypoint", "codex", r.image, "sandbox", "--", "true")
	out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput()
	if err == nil || ctx.Err() != nil {
		return ctx.Err()
	}
	return agentLocalSandboxError(err, string(out))
}

// agentLocalDockerFailed is docker run's exit code when Docker itself could
// not run the container, as opposed to the command in it.
const agentLocalDockerFailed = 125

func agentLocalSandboxError(err error, output string) error {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == agentLocalDockerFailed {
		return fmt.Errorf("docker could not start the container: %s", terminalSafe(strings.TrimPrefix(lines[0], "docker: ")))
	}
	return fmt.Errorf("its sandbox did not start: %s\nLinux distributions that restrict user namespaces with AppArmor, such as Ubuntu 24.04, refuse it; run without --local",
		terminalSafe(lines[len(lines)-1]))
}

// args is the docker run command line. The container has no extra
// privileges and sees only the run's own copies.
func (r *agentLocalRun) args(name string) []string {
	args := append(r.containerArgs(), "--name", name)
	for _, key := range slices.Sorted(maps.Keys(r.env)) {
		args = append(args, "--env", key+"="+r.env[key])
	}
	for _, key := range r.secrets {
		args = append(args, "--env", key)
	}
	// The command replaces an image's ENTRYPOINT too, as on Gregale.
	args = append(args, "--entrypoint", r.command[0], r.image)
	return append(args, r.command[1:]...)
}

// containerArgs is how the run's containers are confined.
func (r *agentLocalRun) containerArgs() []string {
	ram := r.agent.RAMMB
	if preset, ok := agentpresets.Lookup(r.agent.Harness.Preset); ram == 0 && ok {
		ram = preset.DefaultRAMMB
	}
	if ram == 0 {
		ram = api.AgentImageDefaultRAMMB
	}
	args := []string{"run", "--rm", "--init", "--workdir", "/work",
		"--memory", strconv.Itoa(ram) + "m", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--volume", filepath.Join(r.dir, "input") + ":/input", "--volume", filepath.Join(r.dir, "work") + ":/work",
		"--volume", filepath.Join(r.dir, "home") + ":/home/gregale"}
	// A run on Gregale has uid 1000. Docker Desktop maps file owners itself;
	// on Linux the caller's uid is the one that can write the mounted files.
	user := "1000:1000"
	if runtime.GOOS == "linux" {
		user = fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	}
	if r.needsNamespaces() {
		args = append(args, "--security-opt", "seccomp="+filepath.Join(r.dir, agentLocalSeccompFile))
	}
	return append(args, "--user", user)
}

type agentLocalReport struct {
	ExitCode int             `json:"exit_code"`
	TimedOut bool            `json:"timed_out,omitempty"`
	Result   json.RawMessage `json:"result,omitempty"`
	// OutputDir holds Files, the run's other output files.
	OutputDir string   `json:"output_dir,omitempty"`
	Files     []string `json:"files,omitempty"`
}

func (r *agentLocalRun) start(ctx context.Context) (agentLocalReport, error) {
	timeout, err := r.agent.TimeoutSeconds()
	if err != nil {
		return agentLocalReport{}, err
	}
	if timeout == 0 {
		timeout = api.AgentRunTimeoutDefaultSec
	}
	limited, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	name := "gregale-agent-" + strings.ToLower(rand.Text()[:12])
	cmd := exec.CommandContext(limited, "docker", r.args(name)...)
	// The harness's output is the run's log; standard output stays free for
	// --json.
	cmd.Stdout, cmd.Stderr = osStderr, osStderr
	// Killing the client would leave the container running.
	cmd.Cancel = func() error { return exec.Command("docker", "kill", name).Run() } //nolint:noctx // the run's context has ended.
	cmd.WaitDelay = 15 * time.Second
	if !jsonOutput {
		PrintProgress(osStdout, "Running %s in a container; Ctrl-C cancels it", terminalSafe(r.agent.Name))
	}
	err = cmd.Run()
	report := agentLocalReport{TimedOut: errors.Is(limited.Err(), context.DeadlineExceeded)}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) && !report.TimedOut {
		return report, err
	}
	report.ExitCode = cmd.ProcessState.ExitCode()
	return report, r.readOutputs(&report)
}

// readOutputs reads /work/output as a run on Gregale does: result.json is
// the result, other regular files are outputs, and links are not followed.
func (r *agentLocalRun) readOutputs(report *agentLocalReport) error {
	dir := filepath.Join(r.dir, "work", "output")
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	return fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		if name != "result.json" {
			report.Files, report.OutputDir = append(report.Files, name), dir
			return nil
		}
		f, err := root.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		limit := slices.Max(api.AgentResultMaxBytes[:])
		raw, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
		if err != nil {
			return err
		}
		if len(raw) > limit || !json.Valid(raw) {
			PrintWarn(osStderr, "result.json is not JSON of at most %d bytes; Gregale would not accept it", limit)
			return nil
		}
		report.Result = bytes.TrimSpace(raw)
		return nil
	})
}

func (r agentLocalReport) print() int {
	code := 0
	if r.ExitCode != 0 || r.TimedOut {
		code = 1
	}
	if jsonOutput {
		if err := writeJSON(r); err != nil {
			return jsonOut(err)
		}
		return code
	}
	if len(r.Result) > 0 {
		_, _ = fmt.Fprintf(osStdout, "\nresult.json\n%s\n", terminalSafe(string(r.Result)))
	}
	for _, name := range r.Files {
		_, _ = fmt.Fprintf(osStdout, "file %s\n", terminalSafe(filepath.Join(r.OutputDir, filepath.FromSlash(name))))
	}
	switch {
	case r.TimedOut:
		return printErr("Run did not succeed", errors.New("the agent reached its timeout"))
	case code != 0:
		return printErr("Run did not succeed", fmt.Errorf("the agent exited with status %d", r.ExitCode))
	}
	PrintOK(osStdout, "Run succeeded")
	return 0
}

// clean removes the run's files. keep leaves the output files, which the
// report named; the harness's home may hold credentials and always goes.
func (r *agentLocalRun) clean(keep bool) {
	if r.dir == "" {
		return
	}
	if !keep {
		_ = os.RemoveAll(r.dir)
		return
	}
	_ = os.RemoveAll(filepath.Join(r.dir, "home"))
	_ = os.RemoveAll(filepath.Join(r.dir, "input"))
	_ = os.Remove(filepath.Join(r.dir, agentLocalSeccompFile))
}
