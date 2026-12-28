// adr: 20261223120000
package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/githubpr"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

const agentExportUsage = "usage: gregale agent export <name> [--case NAME] [--path DIR] [--output DIR] [--json]"

// agentHarborFiles are the parts of a Harbor task that are the same for every
// test case.
//
//go:embed agent_harbor/Dockerfile agent_harbor/check.py agent_harbor/test.sh
var agentHarborFiles embed.FS

const (
	agentHarborBuildSec  = 1200
	agentHarborVerifySec = 120
	agentHarborRepoFile  = "repo.tar.gz"
)

type agentExportOptions struct{ agent, only, dir, output string }

type agentExportReport struct {
	Agent string              `json:"agent"`
	Tasks []agentExportedTask `json:"tasks"`
	// Warnings are what a task leaves out, or shows its agent.
	Warnings []string `json:"warnings,omitempty"`
}

type agentExportedTask struct {
	Case     string `json:"case"`
	Path     string `json:"path"`
	Checkout string `json:"checkout,omitempty"`
	// PullRequest is the pull request the task is about.
	PullRequest int64 `json:"pull_request,omitempty"`
}

// agentHarborCase is what a task's check.py reads.
type agentHarborCase struct {
	Schema   json.RawMessage       `json:"schema,omitempty"`
	Expect   []api.AgentTestExpect `json:"expect"`
	MaxBytes int                   `json:"max_bytes"`
}

// cmdAgentExport writes an agent's test cases as Harbor tasks
// (ADR-20261223120000 §12). It needs no login.
func cmdAgentExport(args []string) int {
	var o agentExportOptions
	fs := newFlagSet("agents export", flag.ContinueOnError)
	fs.StringVar(&o.only, "case", "", "export only this case")
	fs.StringVar(&o.dir, "path", ".", "directory with gregale.yaml")
	fs.StringVar(&o.output, "output", "harbor-tasks", "directory for the tasks")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" || o.output == "" {
		PrintUsage(os.Stderr, agentExportUsage, "agents")
		return 1
	}
	o.agent = fs.Arg(0)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	report, err := exportAgentTests(ctx, o)
	if err != nil {
		return printErr("Could not export the test cases", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	for _, task := range report.Tasks {
		PrintOK(osStdout, "Wrote %s", terminalSafe(task.Path))
	}
	for _, warning := range report.Warnings {
		PrintWarn(osStderr, "%s", terminalSafe(warning))
	}
	_, _ = fmt.Fprintf(osStdout, "Run them with `harbor run -p %s -a <agent> -m <model>`.\n", terminalSafe(o.output))
	return 0
}

// exportAgentTests writes every task, or none.
func exportAgentTests(ctx context.Context, o agentExportOptions) (agentExportReport, error) {
	report := agentExportReport{Agent: o.agent, Tasks: []agentExportedTask{}}
	if _, inCode := localCodeAgent(agentDevOptions{name: o.agent, dir: o.dir}); inCode {
		return report, errors.New("the agent is written in code, which a Harbor agent would replace; only agents with a preset harness can be exported")
	}
	req, err := agentDevRequest(ctx, agentDevOptions{name: o.agent, dir: o.dir, noFiles: true})
	if err != nil {
		return report, err
	}
	cases, err := localAgentTests(ctx, o.dir, o.agent, o.only)
	if err != nil {
		return report, err
	}
	m, err := gregalemanifest.ParseBytes([]byte(req.Manifest))
	if err != nil {
		return report, err
	}
	agent := &m.Agents[0]
	if agent.BuildDir() != "" {
		return report, errors.New("the agent has an image of its own, which a Harbor agent would replace; only agents with a preset harness can be exported")
	}
	if err := os.MkdirAll(o.output, 0o755); err != nil {
		return report, err
	}
	staging, err := os.MkdirTemp(o.output, ".export-*")
	if err != nil {
		return report, err
	}
	defer func() { _ = os.RemoveAll(staging) }()
	if tools := agentUsableTools(agent); len(tools) > 0 {
		report.Warnings = append(report.Warnings, "Gregale's tools are not available in a Harbor task: "+strings.Join(tools, ", "))
	}
	for _, c := range cases {
		task := agentExportedTask{Case: c.Name, Path: filepath.Join(o.output, o.agent+"-"+c.Name)}
		if _, err := os.Lstat(task.Path); !errors.Is(err, os.ErrNotExist) {
			return report, errors.Join(fmt.Errorf("%s exists; remove it or use another --output", task.Path), err)
		}
		warnings, err := writeHarborTask(ctx, filepath.Join(staging, c.Name), o.dir, agent, req.Prompt, c)
		if err != nil {
			return report, fmt.Errorf("case %s: %w", c.Name, err)
		}
		if c.Checkout != nil {
			task.Checkout, task.PullRequest = c.Checkout.Repository+"@"+c.Checkout.Commit, c.PullRequest
		}
		report.Tasks, report.Warnings = append(report.Tasks, task), append(report.Warnings, warnings...)
	}
	for _, task := range report.Tasks {
		if err := os.Rename(filepath.Join(staging, task.Case), task.Path); err != nil {
			return report, err
		}
	}
	return report, nil
}

// agentUsableTools names what the agent may use on Gregale and a task lacks.
func agentUsableTools(agent *gregalemanifest.AgentConfig) []string {
	var out []string
	for tool, mode := range agent.Tools {
		if mode != api.AgentCapabilityDeny {
			out = append(out, tool)
		}
	}
	for _, c := range agent.Connections {
		out = append(out, "connection "+c.Name)
	}
	slices.Sort(out)
	return out
}

// writeHarborTask writes one task: the run's files under /input as Gregale
// lays them out, its prompt as the instruction, and the case's checks.
func writeHarborTask(ctx context.Context, task, source string, agent *gregalemanifest.AgentConfig, template string, c api.AgentTest) ([]string, error) {
	schema, err := agent.ResultSchemaJSON()
	if err != nil {
		return nil, err
	}
	if len(c.Expect) == 0 && len(schema) == 0 {
		return nil, errors.New("it has no expect and the agent no result_schema, so every answer would pass")
	}
	inputs := []byte(c.Inputs)
	if len(inputs) == 0 {
		inputs = []byte(`{}`)
	}
	prompt := agentharness.RenderPrompt(template, nil, inputs)
	files := map[string][]byte{
		"environment/input/prompt.txt": []byte(prompt),
		"environment/input/event.json": inputs,
	}
	var notes, warnings []string
	workdir, dockerfile := "/work", ""
	if c.Checkout != nil {
		notes = append(notes, agentharness.RepositoryNote)
		workdir, dockerfile = "/input/repo", "ADD "+agentHarborRepoFile+" /input/repo/\n"
		archive := filepath.Join(task, "environment", agentHarborRepoFile)
		if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
			return nil, err
		}
		if err := archiveAgentCheckout(ctx, source, archive, *c.Checkout); err != nil {
			return nil, err
		}
		if c.PullRequest > 0 {
			notes = append(notes, agentharness.PullRequestNote)
			if err := addHarborPullRequest(ctx, files, c); err != nil {
				return nil, err
			}
		}
		warnings = append(warnings, fmt.Sprintf("%s holds the code of %s; share the task only with people who may read it", c.Name, c.Checkout.Repository))
		file, err := archivedAgentCase(archive, c.Name)
		if err != nil {
			return nil, err
		}
		if file != "" {
			warnings = append(warnings, fmt.Sprintf("the repository in %s has this test case in %s, where the agent can read what is expected", c.Name, file))
		}
	}
	if len(schema) > 0 {
		notes = append(notes, agentharness.ResultSchemaNote)
		files["environment/input/"+api.AgentResultSchemaFile] = schema
	}
	files["instruction.md"] = []byte(agentharness.PromptArgument(prompt, notes...) + "\n")
	if files["task.toml"], err = harborTaskConfig(agent, c); err != nil {
		return nil, err
	}
	if files["tests/case.json"], err = json.MarshalIndent(agentHarborCase{Schema: schema, Expect: append([]api.AgentTestExpect{}, c.Expect...),
		MaxBytes: slices.Max(api.AgentResultMaxBytes[:])}, "", "  "); err != nil {
		return nil, err
	}
	for name, to := range map[string]string{"Dockerfile": "environment/Dockerfile", "check.py": "tests/check.py", "test.sh": "tests/test.sh"} {
		if files[to], err = agentHarborFiles.ReadFile("agent_harbor/" + name); err != nil {
			return nil, err
		}
	}
	files["environment/Dockerfile"] = append(files["environment/Dockerfile"],
		dockerfile+"RUN mkdir -p /work/output\nWORKDIR "+workdir+"\n"...)
	return warnings, writeHarborFiles(task, files)
}

func writeHarborFiles(task string, files map[string][]byte) error {
	for name, content := range files {
		file := filepath.Join(task, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if path.Ext(name) == ".sh" {
			mode = 0o755
		}
		if err := os.WriteFile(file, content, mode); err != nil {
			return err
		}
	}
	return nil
}

// harborTaskConfig gives the task the time and memory a run on Gregale has.
func harborTaskConfig(agent *gregalemanifest.AgentConfig, c api.AgentTest) ([]byte, error) {
	timeout, err := agent.TimeoutSeconds()
	if err != nil {
		return nil, err
	}
	if timeout == 0 {
		timeout = api.AgentRunTimeoutDefaultSec
	}
	ram := agent.RAMMB
	if preset, ok := agentpresets.Lookup(agent.Harness.Preset); ram == 0 && ok {
		ram = preset.DefaultRAMMB
	}
	description := agent.Description
	if description == "" {
		description = "Test case " + c.Name + " of the agent " + agent.Name
	}
	metadata := map[string]any{"source": "gregale agent export", "agent": agent.Name, "case": c.Name, "advisory": c.Advisory}
	if c.Checkout != nil {
		metadata["checkout"] = c.Checkout.Repository + "@" + c.Checkout.Commit
	}
	if c.PullRequest > 0 {
		metadata["pull_request"] = c.PullRequest
	}
	environment := map[string]any{"build_timeout_sec": float64(agentHarborBuildSec)}
	if ram > 0 {
		environment["memory_mb"] = ram
	}
	var out bytes.Buffer
	err = toml.NewEncoder(&out).Encode(map[string]any{
		"schema_version": "1.1",
		"task":           map[string]any{"name": agent.Name + "/" + c.Name, "description": description},
		"metadata":       metadata,
		"agent":          map[string]any{"timeout_sec": float64(timeout)},
		"verifier":       map[string]any{"timeout_sec": float64(agentHarborVerifySec)},
		"environment":    environment,
	})
	return out.Bytes(), err
}

// archiveAgentCheckout writes the commit's files as GitHub's archive has them.
// The commit comes from the source's own repository when that has it, and
// otherwise from GitHub with the caller's Git credentials.
func archiveAgentCheckout(ctx context.Context, source, archive string, c api.AgentCheckout) error {
	archive, err := filepath.Abs(archive)
	if err != nil {
		return err
	}
	if runGit(ctx, source, "cat-file", "-e", c.Commit+"^{commit}") != nil {
		if source, err = os.MkdirTemp("", "gregale-checkout-*"); err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(source) }()
		if err := runGit(ctx, source, "init", "--quiet"); err != nil {
			return err
		}
		if err := runGit(ctx, source, "fetch", "--quiet", "--depth", "1", "https://github.com/"+c.Repository+".git", c.Commit); err != nil {
			return fmt.Errorf("read %s from GitHub: %w", c.Repository, err)
		}
	}
	if source, err = gitTopLevel(ctx, source); err != nil {
		return err
	}
	return runGit(ctx, source, "archive", "--format=tar.gz", "--output="+archive, c.Commit)
}

// githubAPIBase is GitHub's API; tests replace it.
var githubAPIBase = "https://api.github.com"

const agentExportGitHubTimeout = 30 * time.Second

// addHarborPullRequest gives the task the files a run about a pull request
// gets. The run goes on without them when GitHub fails; a task that lacked
// them for good would ask for a review of nothing.
func addHarborPullRequest(ctx context.Context, files map[string][]byte, c api.AgentTest) error {
	ctx, cancel := context.WithTimeout(ctx, agentExportGitHubTimeout)
	defer cancel()
	token := githubUserToken(ctx)
	client := githubUserReader(token)
	pr, err := client.Read(ctx, githubpr.Query{Repository: c.Checkout.Repository, Number: c.PullRequest, HeadSHA: c.Checkout.Commit, Exact: true,
		MaxDiffBytes: api.AgentPullRequestDiffMaxBytes})
	if errors.Is(err, githubpr.ErrNotFound) && token == "" {
		err = fmt.Errorf("%w; for a private repository, set GH_TOKEN or sign in with gh auth login", err)
	}
	if err != nil {
		return fmt.Errorf("read pull request %s#%d: %w", c.Checkout.Repository, c.PullRequest, err)
	}
	if files["environment/input/"+agentharness.PullRequestFile], err = pr.InputFile(c.Checkout.Repository, c.PullRequest, c.Checkout.Commit); err != nil {
		return err
	}
	if !pr.TooLarge {
		files["environment/input/"+agentharness.PullRequestDiffFile] = pr.Diff
	}
	return nil
}

// githubUserReader reads pull requests with the caller's token, if any.
func githubUserReader(token string) githubpr.Client {
	return githubpr.Client{HTTP: http.DefaultClient, API: githubAPIBase, Header: func(r *http.Request) {
		r.Header.Set("Accept", "application/vnd.github+json")
		r.Header.Set("User-Agent", "gregale-cli")
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
	}}
}

// githubUserToken is the caller's own GitHub token, or "" for public access.
func githubUserToken(ctx context.Context) string {
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if token := os.Getenv(name); token != "" {
			return token
		}
	}
	out, err := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// gitTopLevel is the root of the repository: git archive below it would
// leave out the rest.
func gitTopLevel(ctx context.Context, dir string) (string, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return "", fmt.Errorf("find the repository of %s: %w", dir, err)
	}
	return strings.TrimRight(string(out), "\r\n"), nil
}

func runGit(ctx context.Context, dir string, args ...string) error {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// archivedAgentCase returns the gregale.yaml in the archive that declares the
// case, whose expected values the task's agent could read; "" when none does.
func archivedAgentCase(archive, name string) (string, error) {
	f, err := os.Open(archive) //nolint:forbidigo // the archive this command just wrote.
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	unzipped, err := gzip.NewReader(f)
	if err != nil {
		return "", err
	}
	for r := tar.NewReader(unzipped); ; {
		h, err := r.Next()
		if errors.Is(err, io.EOF) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		if base := path.Base(h.Name); h.Typeflag != tar.TypeReg || base != "gregale.yaml" && base != "gregale.yml" {
			continue
		}
		content, err := io.ReadAll(io.LimitReader(r, 1<<20))
		if err != nil {
			return "", err
		}
		if bytes.Contains(content, []byte("name: "+name)) && bytes.Contains(content, []byte("expect:")) {
			return h.Name, nil
		}
	}
}
