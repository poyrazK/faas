package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

const agentDevUsage = "usage: gregale agent dev <name> [--path DIR] [--app SLUG] [--input JSON|@FILE] [--checkout OWNER/REPO@COMMIT | --no-files] [--github OWNER/REPO#NUMBER] [--allow-tool TOOL ...] [--deliver] [--local] [--json]"

type agentDevOptions struct {
	name, dir, app, input, checkout, github string
	noFiles, deliver, local                 bool
	allowTools                              repeatedFlag
}

// cmdAgentDev runs one agent of the local gregale.yaml on Gregale without
// deploying it (ADR-20261223120000 §7) and follows the run until it ends.
func cmdAgentDev(args []string) int {
	o, ok := parseAgentDev(args)
	if !ok {
		PrintUsage(os.Stderr, agentDevUsage, "agents")
		return 1
	}
	if a, ok := localCodeAgent(o); ok {
		if o.local {
			return cmdAgentDevCode(o, a)
		}
		o.noFiles = true // its files are in its image, as in a release
	}
	if o.local {
		return cmdAgentDevLocal(o)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	req, err := agentDevRequest(ctx, o)
	if err != nil {
		return printErr("Could not read the agent", err)
	}
	client, err := authedClientWithDeployTimeout(5 * time.Minute)
	if err != nil {
		return printErr("Not logged in", err)
	}
	runner, err := newAgentDevRunner(client, o.dir, o.name)
	if err != nil {
		return printErr("Could not read the agent's build folder", err)
	}
	defer runner.close()
	run, err := startAgentDevRun(ctx, runner, o, req)
	if err != nil {
		return printErr("Could not start the run", err)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Run %s started; Ctrl-C cancels it", terminalSafe(run.ID))
	}
	if err := followAgentRun(ctx, client, run.ID); err != nil {
		if ctx.Err() != nil {
			return cancelAgentDevRun(ctx, client, run.ID)
		}
		return printErr("Lost the run's timeline; the run goes on: "+run.ID, err)
	}
	return printAgentDevResult(client, run.ID)
}

// localCodeAgent finds the agent when it is written in code. Any error of the
// manifest is left to the path of the other agents.
func localCodeAgent(o agentDevOptions) (gregalemanifest.AgentConfig, bool) {
	m, ok, err := gregalemanifest.Load(o.dir)
	if err != nil || !ok || m.ValidateForPlan(api.PlanScale) != nil {
		return gregalemanifest.AgentConfig{}, false
	}
	for _, a := range m.Agents {
		if a.Name == o.name && a.Code != "" {
			return a, true
		}
	}
	return gregalemanifest.AgentConfig{}, false
}

func parseAgentDev(args []string) (agentDevOptions, bool) {
	var o agentDevOptions
	fs := newFlagSet("agents dev", flag.ContinueOnError)
	fs.StringVar(&o.dir, "path", ".", "directory with gregale.yaml; its files are the run's working files")
	fs.StringVar(&o.app, "app", "", "app whose buckets the agent names")
	fs.StringVar(&o.input, "input", "", "JSON inputs, or @FILE")
	fs.StringVar(&o.checkout, "checkout", "", "start from a GitHub commit instead of local files, as OWNER/REPO@COMMIT")
	fs.StringVar(&o.github, "github", "", "issue or pull request for GitHub deliveries, as OWNER/REPO#NUMBER")
	fs.BoolVar(&o.noFiles, "no-files", false, "start without working files")
	fs.BoolVar(&o.deliver, "deliver", false, "make the agent's deliveries")
	fs.Var(&o.allowTools, "allow-tool", "let the run use this tool in the agent's code, which acts (repeatable)")
	fs.BoolVar(&o.local, "local", false, "run on this machine with your own model key, in a container unless the agent is written in TypeScript")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" || o.noFiles && o.checkout != "" {
		return o, false
	}
	o.name = fs.Arg(0)
	// These need Gregale.
	return o, !o.local || !o.deliver && len(o.allowTools) == 0 && o.app == "" && o.checkout == "" && o.github == ""
}

// agentDevRequest reads the manifest, the agent's prompt and the run's
// inputs, with the offline checks of `gregale agent validate`.
func agentDevRequest(ctx context.Context, o agentDevOptions) (api.CreateAgentDevRunRequest, error) {
	req := api.CreateAgentDevRunRequest{App: o.app, Deliver: o.deliver, AllowTools: o.allowTools}
	_, inCode := localCodeAgent(o)
	if !inCode {
		if _, err := validateAgentSource(ctx, o.dir, api.PlanScale, o.name); err != nil {
			return req, err
		}
	}
	m, ok, err := gregalemanifest.Load(o.dir)
	if err != nil || !ok {
		return req, errors.Join(errors.New("read the manifest"), err)
	}
	i := slices.IndexFunc(m.Agents, func(a gregalemanifest.AgentConfig) bool { return a.Name == o.name })
	if i < 0 {
		return req, fmt.Errorf("gregale.yaml declares no agent named %q", o.name)
	}
	if inCode {
		if _, req.Definition, err = localAgentCode(ctx, o.dir, m.Agents[i], api.PlanScale); err != nil {
			return req, err
		}
	} else {
		prompt, err := os.ReadFile(filepath.Join(o.dir, filepath.FromSlash(m.Agents[i].Prompt)))
		if err != nil {
			return req, err
		}
		req.Prompt = string(prompt)
	}
	// Only this agent leaves the machine, not the rest of the manifest.
	// Flow style, because yaml.v3 writes a block string that starts with a
	// blank line or a space, such as an inline script, as invalid YAML.
	section, err := yaml.Marshal(struct {
		Agents []gregalemanifest.AgentConfig `yaml:"agents,flow"`
	}{m.Agents[i : i+1]})
	if err != nil {
		return req, err
	}
	req.Manifest = string(section)
	if req.Inputs, err = agentDevInputs(o.input); err != nil {
		return req, err
	}
	if req.Checkout, err = agentCheckoutFlag(o.checkout); err != nil {
		return req, err
	}
	req.GitHub, err = agentGitHubFlag(o.github)
	return req, err
}

// agentCheckoutFlag reads --checkout; nil without one.
func agentCheckoutFlag(value string) (*api.AgentCheckout, error) {
	if value == "" {
		return nil, nil
	}
	repository, commit, ok := strings.Cut(value, "@")
	if !ok {
		return nil, errors.New("--checkout must be OWNER/REPO@COMMIT")
	}
	return &api.AgentCheckout{Repository: repository, Commit: commit}, nil
}

// agentGitHubFlag reads --github; nil without one.
func agentGitHubFlag(value string) (*api.AgentGitHubTarget, error) {
	if value == "" {
		return nil, nil
	}
	repository, raw, _ := strings.Cut(value, "#")
	number, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || number < 1 {
		return nil, errors.New("--github must be OWNER/REPO#NUMBER")
	}
	return &api.AgentGitHubTarget{Repository: repository, Number: number}, nil
}

func agentDevInputs(value string) (json.RawMessage, error) {
	if value == "" {
		return nil, nil
	}
	raw := []byte(value)
	if file, ok := strings.CutPrefix(value, "@"); ok {
		var err error
		if raw, err = os.ReadFile(file); err != nil {
			return nil, err
		}
	}
	var object map[string]json.RawMessage
	if len(raw) > api.AgentRunInputsMaxBytes || json.Unmarshal(raw, &object) != nil || object == nil {
		return nil, fmt.Errorf("--input must be a JSON object of at most %d bytes", api.AgentRunInputsMaxBytes)
	}
	return raw, nil
}

// startAgentDevRun packs the working files and starts the run. Files that
// Gregale still has from an earlier run are not uploaded again.
func startAgentDevRun(ctx context.Context, runner *agentDevRunner, o agentDevOptions, req api.CreateAgentDevRunRequest) (api.AgentRun, error) {
	if o.noFiles || req.Checkout != nil {
		return runner.start(ctx, req)
	}
	archive, files, err := packAgentDevSource(o.dir, "workspace")
	if err != nil {
		return api.AgentRun{}, err
	}
	defer func() { _ = os.Remove(archive) }()
	digest, size, err := archiveDigest(archive)
	if err != nil {
		return api.AgentRun{}, err
	}
	req.SourceSHA256 = digest
	run, err := runner.start(ctx, req)
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Problem.Code != api.CodeAgentDevSourceMissing {
		return run, err
	}
	if !jsonOutput {
		PrintProgress(osStdout, "Uploading %d files (%d KiB)", files, (size+1023)/1024)
	}
	f, err := openCustomerFile(archive)
	if err != nil {
		return api.AgentRun{}, err
	}
	defer func() { _ = f.Close() }()
	if _, err := runner.client.UploadAgentDevSource(ctx, o.name, f, size, digest); err != nil {
		return api.AgentRun{}, err
	}
	return runner.start(ctx, req)
}

// packAgentDevSource archives dir under archiveRoot, without the files Git
// ignores; working files have one top-level directory, as a checkout has, and
// a build folder has none. Credentials in the
// .env files that remain are replaced, as in a deploy.
func packAgentDevSource(dir, archiveRoot string) (string, int, error) {
	overrides, findings, err := scanAndRedactEnvFiles(dir, modeWarn)
	if err != nil {
		return "", 0, err
	}
	renderSecretScanWarnings(findings, osStderr)
	ignored, err := gitIgnoredPaths(dir)
	if err != nil {
		return "", 0, err
	}
	f, err := os.CreateTemp("", "gregale-agent-dev-*.tar.gz")
	if err != nil {
		return "", 0, err
	}
	name := f.Name()
	_ = f.Close()
	n, err := packDirToTarGzWithRoot(dir, name, largestSourceTarballMB(), overrides, archiveRoot, nil, true, ignored...)
	if err != nil {
		_ = os.Remove(name)
		return "", 0, err
	}
	return name, n, nil
}

// gitIgnoredPaths lists what Git ignores below dir; none outside a
// repository. -z keeps names as they are on disk.
func gitIgnoredPaths(dir string) ([]string, error) {
	if _, err := runGitCmd(dir, "rev-parse", "--is-inside-work-tree"); err != nil {
		return nil, nil //nolint:nilerr // no repository, or no git
	}
	out, err := runGitCmd(dir, "ls-files", "-z", "--others", "--ignored", "--exclude-standard", "--directory")
	if err != nil {
		return nil, fmt.Errorf("list the files Git ignores: %w", err)
	}
	var paths []string
	for name := range strings.SplitSeq(out, "\x00") {
		if name != "" {
			paths = append(paths, filepath.Join(dir, filepath.FromSlash(name)))
		}
	}
	return paths, nil
}

func archiveDigest(name string) (digest string, size int64, err error) {
	f, err := openCustomerFile(name)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if size, err = io.Copy(h, f); err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), size, nil
}

// followAgentRun prints the run's timeline until the run ends. A stream that
// closes early continues after its last event.
func followAgentRun(ctx context.Context, client *Client, id string) error {
	last, failures := "", 0
	for {
		before := last
		ended, err := readAgentRunEvents(ctx, client, id, &last)
		if ended || ctx.Err() != nil {
			return ctx.Err()
		}
		if last != before || err == nil {
			// The server ends a long stream in order; a run that fans out may
			// have had nothing to say on it.
			failures = 0
		}
		if failures++; failures > 5 {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Duration(failures) * time.Second):
		}
	}
}

// readAgentRunEvents reads one stream and moves last to the newest event's
// ID. ended reports that the run's timeline is complete.
func readAgentRunEvents(ctx context.Context, client *Client, id string, last *string) (ended bool, err error) {
	stream, err := client.StreamAgentRunEvents(ctx, id, *last)
	if err != nil {
		return false, err
	}
	defer func() { _ = stream.Close() }()
	kind := ""
	lines := bufio.NewScanner(stream)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		field, value, _ := strings.Cut(lines.Text(), ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			*last = value
		case "event":
			kind = value
		case "data":
			if kind == "end" {
				return true, nil
			}
			var e api.AgentRunEvent
			if json.Unmarshal([]byte(value), &e) == nil && !jsonOutput {
				printAgentRunEvent(osStdout, id, e)
			}
		}
	}
	return false, lines.Err()
}

// agentRunEventData is the union of the timeline's event metadata.
type agentRunEventData struct {
	State          string `json:"state"`
	OutcomeCode    string `json:"outcome_code"`
	Attempt        int    `json:"attempt"`
	BootMS         int    `json:"boot_ms"`
	Tool           string `json:"tool"`
	Status         string `json:"status"`
	Reason         string `json:"reason"`
	ApprovalID     string `json:"approval_id"`
	Outcome        string `json:"outcome"`
	DurationMS     int64  `json:"duration_ms"`
	Model          string `json:"model"`
	InputTokens    int64  `json:"input_tokens"`
	OutputTokens   int64  `json:"output_tokens"`
	CostMillicents int64  `json:"cost_millicents"`
	Step           int    `json:"step"`
	StepMS         int64  `json:"step_ms"`
	Cached         bool   `json:"cached"`
	Thread         string `json:"thread"`
	Repeats        int    `json:"repeats"`
	Calls          int    `json:"calls"`
	Stopped        bool   `json:"stopped"`
	// FilesNotKept are files of the repository that the setup changed.
	FilesNotKept []string `json:"files_not_kept"`
	ToolCalls    []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"tool_calls"`
	ToolResults []struct {
		ID    string `json:"id"`
		Error bool   `json:"error"`
	} `json:"tool_results"`
}

func printAgentRunEvent(w io.Writer, runID string, e api.AgentRunEvent) {
	var d agentRunEventData
	if json.Unmarshal(e.Data, &d) != nil {
		return
	}
	line := ""
	switch e.Type {
	case api.AgentRunEventState:
		line = strings.TrimSpace(d.State + " " + d.OutcomeCode)
		if d.Attempt > 1 {
			line = strings.TrimSpace(fmt.Sprintf("%s, attempt %d %s", d.State, d.Attempt, d.Reason))
		}
	case api.AgentRunEventBoot:
		line = fmt.Sprintf("booted in %d ms", d.BootMS)
	case api.AgentRunEventSetupStarted:
		line = "preparing: the agent's setup command runs; later runs with the same lockfiles start at once"
	case api.AgentRunEventSetupFinished:
		line = fmt.Sprintf("setup %s after %d s", d.State, d.DurationMS/1000)
		if d.OutcomeCode != "" {
			line += ": " + d.OutcomeCode
		}
		if len(d.FilesNotKept) > 0 {
			line += "; changes to these files are not kept: " + strings.Join(d.FilesNotKept, ", ")
		}
	case api.AgentRunEventToolStarted:
		line = "tool " + d.Tool
	case api.AgentRunEventToolFinished:
		line = fmt.Sprintf("tool %s %s (%d ms)", d.Tool, d.Status, d.DurationMS)
	case api.AgentRunEventToolRefused:
		line = fmt.Sprintf("tool %s refused: %s", d.Tool, d.Reason)
	case api.AgentRunEventApprovalRequested:
		line = fmt.Sprintf("tool %s waits for approval: gregale agent run approve %s %s", d.Tool, runID, d.ApprovalID)
	case api.AgentRunEventApprovalClosed:
		line = fmt.Sprintf("approval for %s: %s", d.Tool, d.Outcome)
	case api.AgentRunEventTainted:
		line = "read untrusted content through " + d.Tool
	case api.AgentRunEventLoopDetected:
		line = fmt.Sprintf("loop: %s called %d times in a row with the same result", d.Tool, d.Repeats)
		if d.Calls > 1 {
			line = fmt.Sprintf("loop: the same %d tool calls, the last one to %s, %d times in a row", d.Calls, d.Tool, d.Repeats)
		}
		if d.Stopped {
			line += "; loop_limit stopped the run"
		}
	case api.AgentRunEventModelCall:
		line = fmt.Sprintf("model %s %s: %d in, %d out, %s", d.Model, d.Outcome, d.InputTokens, d.OutputTokens, financialMoney(d.CostMillicents))
		if d.DurationMS > 0 {
			line += fmt.Sprintf(" (%d ms)", d.DurationMS)
		}
		if d.Cached {
			line += ", from the response cache"
		}
	default:
		line = strings.ReplaceAll(e.Type, "_", " ")
	}
	_, _ = fmt.Fprintf(w, "%s  %s\n", e.At.Local().Format("15:04:05"), terminalSafe(terminalSafeLine(line, 200)))
}

// cancelAgentDevRun stops the run after Ctrl-C, which has ended ctx.
func cancelAgentDevRun(ctx context.Context, client *Client, id string) int {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	err := client.CancelAgentRun(ctx, id)
	var apiErr *APIError
	if err != nil && (!errors.As(err, &apiErr) || apiErr.Problem.Code != api.CodeAgentRunFinished) {
		return printErr("Could not cancel run "+id, err)
	}
	PrintWarn(osStderr, "Run %s cancelled", terminalSafe(id))
	return 130
}

type agentDevReport struct {
	Run     api.AgentRun        `json:"run"`
	Outputs api.AgentRunOutputs `json:"outputs"`
}

func printAgentDevResult(client *Client, id string) int {
	ctx := context.Background()
	run, err := client.GetAgentRun(ctx, id)
	if err != nil {
		return printErr("Could not read the run", err)
	}
	outputs, err := client.GetAgentRunOutputs(ctx, id)
	if err != nil {
		return printErr("Could not read the run's outputs", err)
	}
	code := 0
	if run.State != agentRunSucceeded {
		code = 1
	}
	if jsonOutput {
		if err := writeJSON(agentDevReport{Run: run, Outputs: outputs}); err != nil {
			return jsonOut(err)
		}
		return code
	}
	if outputs.Partial {
		PrintWarn(osStdout, "The run did not succeed; its result and files may be incomplete")
	}
	if len(outputs.Result) > 0 {
		_, _ = fmt.Fprintf(osStdout, "\nresult.json\n%s\n", terminalSafe(string(outputs.Result)))
	}
	for _, f := range outputs.Files {
		_, _ = fmt.Fprintf(osStdout, "file %s (%d bytes)\n", terminalSafe(f.Name), f.Size)
	}
	printAgentRunFanout(osStdout, run.Fanout)
	if run.NoResult {
		PrintWarn(osStdout, "The run succeeded but wrote no result.json and no files")
	}
	if run.Usage != nil {
		_, _ = fmt.Fprintf(osStdout, "model spend %s, %d model call(s), %d tool call(s)\n",
			financialMoney(run.Usage.ModelSpendMillicents), run.Usage.ModelCalls, run.Usage.ToolCalls)
	}
	if n := len(run.OutcomeChecks); n > 0 {
		_, _ = fmt.Fprintf(osStdout, "%d outcome check(s) not run: only runs of a released agent are checked\n", n)
	}
	if code == 0 {
		PrintOK(osStdout, "Run succeeded")
		return 0
	}
	if outputs.LogTail != "" {
		_, _ = fmt.Fprintf(osStdout, "\n%s\n", terminalSafe(outputs.LogTail))
	}
	message := run.State
	if run.Outcome != nil {
		message = strings.TrimSpace(run.State + ": " + run.Outcome.Code + " " + run.Outcome.Message)
	}
	return printErr("Run did not succeed", errors.New(message))
}

const (
	agentRunSucceeded = "succeeded"
	agentRunFailed    = "failed"
	agentRunCancelled = "cancelled"
)
