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
	"regexp"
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
	// noFiles is a run without a copy of the working files.
	noFiles bool
	// env is set in the container; secrets are the variables it takes from
	// this process, by name, so their values never enter an argument list.
	env     map[string]string
	secrets []string
	// appArmor is whether Docker confines containers with AppArmor. Docker may
	// run in a virtual machine, so this system does not tell.
	appArmor bool
}

// cmdAgentDevLocal runs one agent of the local gregale.yaml in a container
// on this machine. It needs no login and never talks to Gregale.
func cmdAgentDevLocal(o agentDevOptions) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	failed := func(title string, err error) int {
		if ctx.Err() != nil {
			PrintWarn(osStderr, "Run cancelled")
			return 130
		}
		return printErr(title, err)
	}
	appArmor, err := dockerAppArmor(ctx)
	if err != nil {
		return failed("Docker is not available", err)
	}
	run, err := newAgentLocalRun(o)
	if err != nil {
		return printErr("Could not prepare the run", err)
	}
	run.appArmor = appArmor
	keep := false
	defer func() { run.clean(keep) }()
	run.warnDifferences()
	if err := run.buildImage(ctx, o.dir); err != nil {
		return failed("Could not build the agent's image", err)
	}
	if err := run.checkSandbox(ctx); err != nil {
		return failed("Could not start Codex's sandbox", err)
	}
	report, err := run.start(ctx)
	if err != nil || ctx.Err() != nil {
		return failed("Could not run the agent", err)
	}
	keep = len(report.Files) > 0
	return report.print()
}

// agentLocalDockerWait bounds the first call to Docker: a stuck Docker accepts
// connections and never answers.
const agentLocalDockerWait = 20 * time.Second

// dockerAppArmor checks that Docker answers, and reports whether it confines
// containers with AppArmor.
func dockerAppArmor(ctx context.Context) (bool, error) {
	limited, cancel := context.WithTimeout(ctx, agentLocalDockerWait)
	defer cancel()
	out, err := exec.CommandContext(limited, "docker", "info", "--format", "{{json .SecurityOptions}}").Output()
	if err == nil {
		return bytes.Contains(out, []byte("name=apparmor")), nil
	}
	if limited.Err() != nil && ctx.Err() == nil {
		return false, fmt.Errorf("Docker did not answer within %s; restart it, or run without --local", agentLocalDockerWait) //nolint:staticcheck // a product name.
	}
	return false, errors.New("--local runs the agent in a container; install and start Docker, or run without --local")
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
	run := &agentLocalRun{agent: m.Agents[0], noFiles: o.noFiles}
	if err := run.refuseRoot(runtime.GOOS, os.Getuid()); err != nil {
		return nil, err
	}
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
	presetCommand := isPreset && slices.Equal(command, preset.Run)
	command = agentharness.WirePermissions(r.env, command, preset, presetCommand)
	command = agentharness.WireModels(wiring, command, preset, presetCommand)
	var notes []string
	if presetCommand && !r.noFiles {
		command = agentharness.StartInRepository(command)
		notes = append(notes, agentharness.RepositoryNote)
	}
	// The spend cap is Gregale's; a local run spends from your own key.
	timeout, err := r.timeoutSeconds()
	if err != nil {
		return err
	}
	agentharness.LimitsEnv(r.env, timeout, 0)
	if presetCommand {
		notes = append(notes, agentharness.LimitsNote(timeout, 0))
	}
	prompt = agentharness.PromptArgument(prompt, notes...)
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
	profile, err := agentLocalSeccomp()
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(r.dir, agentLocalSeccompFile), profile, 0o600); err != nil {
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
		if r.agent.Harness.Preset != "" {
			return errors.New("--local cannot run a preset in an image of your own yet; run `gregale agent dev` without --local")
		}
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

// dockerSeccomp is Docker's default profile, unchanged:
// https://github.com/moby/profiles/blob/9ee3204f0d0cfa19ca2c6a7b0fcf5a2b353954ae/seccomp/default.json (Apache-2.0).
//
//go:embed agent_local_seccomp.json
var dockerSeccomp []byte

const agentLocalSeccompFile = "seccomp.json"

// agentLocalNamespaceCalls are what bubblewrap, Codex's sandbox, makes and
// Docker's default profile refuses.
var agentLocalNamespaceCalls = []string{"clone", "mount", "mount_setattr", "pivot_root", "umount2", "unshare"}

// agentLocalSeccomp is Docker's default profile plus agentLocalNamespaceCalls.
func agentLocalSeccomp() ([]byte, error) {
	var profile map[string]any
	if err := json.Unmarshal(dockerSeccomp, &profile); err != nil {
		return nil, fmt.Errorf("read Docker's seccomp profile: %w", err)
	}
	rules, _ := profile["syscalls"].([]any)
	profile["syscalls"] = append(rules, map[string]any{"names": agentLocalNamespaceCalls, "action": "SCMP_ACT_ALLOW"})
	return json.Marshal(profile)
}

// codexProgram is codex as the program a command line starts, by path or
// package too, after words that only start another program.
const codexProgram = `\s*(?:(?:env|exec|npx|tini|dumb-init|if|then|do|else|!|\{|-\S+|\w+=\S*)\s+)*(?:\S*/)?codex(?:@\S+)?(?:\s|$)`

var (
	codexCommand = regexp.MustCompile(`^` + codexProgram)
	codexScript  = regexp.MustCompile("(?:^|[;&|(\\n`])" + codexProgram)
	shellCommand = regexp.MustCompile(`^(?:\S*/)?(?:sh|ash|bash|dash|zsh)$`)
	shellInline  = regexp.MustCompile(`^-\w*c$`)
	// codexUnsandboxed is how a command turns Codex's sandbox off.
	codexUnsandboxed = regexp.MustCompile(`danger-full-access|--dangerously-bypass-approvals-and-sandbox|--yolo\b`)
)

// startsCodex reports whether a command starts Codex itself or in the script
// of its sh -c. The word in a prompt, a folder or a flag does not count.
func startsCodex(command []string) bool {
	if len(command) == 0 {
		return false
	}
	if shellCommand.MatchString(command[0]) {
		i := slices.IndexFunc(command, shellInline.MatchString)
		return i > 0 && i+1 < len(command) && codexScript.MatchString(command[i+1])
	}
	return codexCommand.MatchString(strings.Join(command, " "))
}

// usesCodexSandbox reports whether the agent's command starts Codex with its
// sandbox on. Only then is the container's confinement relaxed.
func (r *agentLocalRun) usesCodexSandbox() bool {
	h := r.agent.Harness
	command := h.Run
	if r.agent.BuildDir() == "" {
		preset, _ := agentpresets.Lookup(h.Preset)
		if preset.Name != "codex" {
			return false
		}
		if len(command) == 0 {
			command = preset.Run
		}
	}
	return startsCodex(command) && !slices.ContainsFunc(command, codexUnsandboxed.MatchString)
}

// refuseRoot keeps the machine's root out of the relaxed container, where it
// could make namespaces and mounts without AppArmor in its way.
func (r *agentLocalRun) refuseRoot(goos string, uid int) error {
	if goos == "linux" && uid == 0 && r.usesCodexSandbox() {
		return errors.New("Codex's sandbox needs a container that is not safe for root; run this command as an ordinary user, or without --local") //nolint:staticcheck // a product name.
	}
	return nil
}

// agentLocalSandboxWait bounds the sandbox check, which takes about a second.
const agentLocalSandboxWait = time.Minute

// checkSandbox tries Codex's own sandbox in the container before the run.
// Where the machine refuses it, Codex starts but each of its commands fails.
// An image of the agent's own may keep Codex elsewhere, so it is not checked.
func (r *agentLocalRun) checkSandbox(ctx context.Context) error {
	if r.agent.BuildDir() != "" || !r.usesCodexSandbox() {
		return nil
	}
	limited, cancel := context.WithTimeout(ctx, agentLocalSandboxWait)
	defer cancel()
	name := agentLocalContainerName()
	var out bytes.Buffer
	cmd := dockerRun(limited, name, append(r.containerArgs(name), "--entrypoint", "codex", r.image, "sandbox", "--", "true"))
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	switch {
	case ctx.Err() != nil:
		return ctx.Err()
	case limited.Err() != nil:
		return fmt.Errorf("its check did not finish within %s; restart Docker, or run without --local", agentLocalSandboxWait)
	case err != nil:
		return agentLocalSandboxError(err, out.String())
	}
	return nil
}

func agentLocalContainerName() string {
	return "gregale-agent-" + strings.ToLower(rand.Text()[:12])
}

// dockerRun is a docker run whose container ends with ctx: killing only the
// client would leave the container running. A stuck Docker cannot hold it up.
func dockerRun(ctx context.Context, name string, args []string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Cancel = func() error {
		limited, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentLocalDockerWait)
		defer cancel()
		return exec.CommandContext(limited, "docker", "kill", name).Run()
	}
	cmd.WaitDelay = 15 * time.Second
	return cmd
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
	args := r.containerArgs(name)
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
func (r *agentLocalRun) containerArgs(name string) []string {
	ram := r.agent.RAMMB
	if preset, ok := agentpresets.Lookup(r.agent.Harness.Preset); ram == 0 && ok {
		ram = preset.DefaultRAMMB
	}
	if ram == 0 {
		ram = api.AgentImageDefaultRAMMB
	}
	args := []string{"run", "--rm", "--init", "--name", name, "--workdir", "/work",
		"--memory", strconv.Itoa(ram) + "m", "--cap-drop", "ALL", "--security-opt", "no-new-privileges",
		"--volume", filepath.Join(r.dir, "input") + ":/input", "--volume", filepath.Join(r.dir, "work") + ":/work",
		"--volume", filepath.Join(r.dir, "home") + ":/home/gregale"}
	// A run on Gregale has uid 1000. Docker Desktop maps file owners itself;
	// on Linux the caller's uid is the one that can write the mounted files.
	user := "1000:1000"
	if runtime.GOOS == "linux" {
		user = fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	}
	if r.usesCodexSandbox() {
		args = append(args, "--security-opt", "seccomp="+filepath.Join(r.dir, agentLocalSeccompFile))
		if r.appArmor {
			// Docker's own AppArmor profile refuses every mount. Its hidden
			// /proc paths stay: Codex's bubblewrap does without a new /proc.
			args = append(args, "--security-opt", "apparmor=unconfined")
		}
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

func (r *agentLocalRun) timeoutSeconds() (int, error) {
	timeout, err := r.agent.TimeoutSeconds()
	if err == nil && timeout == 0 {
		timeout = api.AgentRunTimeoutDefaultSec
	}
	return timeout, err
}

func (r *agentLocalRun) start(ctx context.Context) (agentLocalReport, error) {
	timeout, err := r.timeoutSeconds()
	if err != nil {
		return agentLocalReport{}, err
	}
	limited, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	if deadline, ok := limited.Deadline(); ok {
		r.env[api.AgentRunDeadlineEnv] = strconv.FormatInt(deadline.Unix(), 10)
	}
	name := agentLocalContainerName()
	cmd := dockerRun(limited, name, r.args(name))
	// The harness's output is the run's log; standard output stays free for
	// --json.
	cmd.Stdout, cmd.Stderr = osStderr, osStderr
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
