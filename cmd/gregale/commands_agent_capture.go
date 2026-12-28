// adr: 20261223120000
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

const agentCaptureUsage = "usage: gregale agent capture <name> --run RUN_ID --case NAME --expect POINTER=VALUE ... [--path DIR] [--json]"

type agentCaptureOptions struct {
	agent, run, name, dir string
	expect                []string
}

type agentSavedTest struct {
	Agent    string `json:"agent"`
	Case     string `json:"case"`
	RunID    string `json:"run_id"`
	Checkout string `json:"checkout,omitempty"`
	// PullRequest is the pull request the run was about.
	PullRequest int64    `json:"pull_request,omitempty"`
	Files       []string `json:"files"`
	Warnings    []string `json:"warnings,omitempty"`
}

// cmdAgentCapture turns a past run into a test case of the local
// gregale.yaml (ADR-20261223120000 §10). It changes local files only.
func cmdAgentCapture(args []string) int {
	var o agentCaptureOptions
	var expect repeatedFlag
	fs := newFlagSet("agents capture", flag.ContinueOnError)
	fs.StringVar(&o.run, "run", "", "the run to save")
	fs.StringVar(&o.name, "case", "", "name of the test case")
	fs.StringVar(&o.dir, "path", ".", "directory with gregale.yaml")
	fs.Var(&expect, "expect", "what result.json must hold, as POINTER=VALUE (repeatable)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" || o.run == "" || o.name == "" || len(expect) == 0 {
		PrintUsage(os.Stderr, agentCaptureUsage, "agents")
		return 1
	}
	o.agent, o.expect = fs.Arg(0), expect
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	saved, err := saveAgentTest(context.Background(), client, o)
	if err != nil {
		return printErr("Could not save the test case", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(saved))
	}
	for _, file := range saved.Files {
		PrintOK(osStdout, "Wrote %s", terminalSafe(file))
	}
	for _, warning := range saved.Warnings {
		PrintWarn(osStderr, "%s", terminalSafe(warning))
	}
	PrintWarn(osStderr, "The inputs are real data from run %s; read %s before you commit it", terminalSafe(saved.RunID), terminalSafe(saved.Files[0]))
	_, _ = fmt.Fprintf(osStdout, "Run it with `gregale agent test %s --case %s`.\n", terminalSafe(saved.Agent), terminalSafe(saved.Case))
	return 0
}

func saveAgentTest(ctx context.Context, client *Client, o agentCaptureOptions) (agentSavedTest, error) {
	saved := agentSavedTest{Agent: o.agent, Case: o.name, RunID: o.run}
	test := gregalemanifest.AgentTestConfig{Name: o.name, Inputs: path.Join("agents", "tests", o.agent+"-"+o.name+".json")}
	for _, value := range o.expect {
		check, err := agentTestExpectation(value)
		if err != nil {
			return saved, err
		}
		test.Expect = append(test.Expect, check)
	}
	inputs, checkout, pullRequest, err := testableRun(ctx, client, o)
	if err != nil {
		return saved, err
	}
	test.Checkout, saved.Checkout = checkout, checkout
	test.PullRequest, saved.PullRequest = pullRequest, pullRequest
	if pullRequest > 0 {
		repository, _, _ := strings.Cut(checkout, "@")
		warning, err := checkCapturedPullRequest(ctx, repository, pullRequest)
		if err != nil {
			return saved, err
		}
		if warning != "" {
			saved.Warnings = append(saved.Warnings, warning)
		}
	}
	edit, exists, err := manifestFileEdit(o.dir, "gregale agent capture edits gregale.yaml or gregale.yml; this project uses gregale.toml, which cannot declare agents")
	if err != nil {
		return saved, err
	}
	if !exists {
		return saved, errors.New("the directory has no gregale.yaml")
	}
	// The manifest is checked in full before any file is written.
	if edit.after, err = addAgentTest(edit.before, o.agent, test); err != nil {
		return saved, err
	}
	file := test.Inputs.(string)
	if err := writeAgentTestInputs(o.dir, file, inputs); err != nil {
		return saved, err
	}
	if err := applyStartFileEdit(o.dir, edit); err != nil {
		return saved, fmt.Errorf("save gregale.yaml: %w", err)
	}
	saved.Files = []string{file, filepath.Base(edit.path)}
	return saved, nil
}

// checkCapturedPullRequest refuses an issue: a run names both by number, and
// a test case can only be about a pull request. The run does not say which it
// was, so GitHub is asked; the case is saved with a warning when it cannot say.
func checkCapturedPullRequest(ctx context.Context, repository string, number int64) (warning string, err error) {
	ctx, cancel := context.WithTimeout(ctx, agentExportGitHubTimeout)
	defer cancel()
	ok, err := githubUserReader(githubUserToken(ctx)).IsPullRequest(ctx, repository, number)
	switch {
	case err != nil:
		return fmt.Sprintf("GitHub did not say whether %s#%d is a pull request (%v). If it is an issue, remove the case: its run would get no diff", repository, number, err), nil
	case !ok:
		return "", fmt.Errorf("the run is about %s#%d, which is an issue; a test case can only be about a pull request. Compare the run with gregale agent replay", repository, number)
	}
	return "", nil
}

// testableRun reads what a test case can say about a run, and refuses a run
// that started from more than that.
func testableRun(ctx context.Context, client *Client, o agentCaptureOptions) (inputs []byte, checkout string, pullRequest int64, err error) {
	run, err := client.GetAgentRun(ctx, o.run)
	if err != nil {
		return nil, "", 0, err
	}
	switch {
	case run.Agent != o.agent:
		return nil, "", 0, fmt.Errorf("run %s is of agent %q", o.run, run.Agent)
	case run.ContinuedFrom != "":
		return nil, "", 0, errors.New("the run continued another one, which a test case cannot")
	case run.Context != "":
		return nil, "", 0, errors.New("the run started from an agent context, which a test case cannot")
	case run.GitHub != nil && (run.Checkout == nil || !strings.EqualFold(run.Checkout.Repository, run.GitHub.Repository)):
		return nil, "", 0, errors.New("the run is about a pull request or issue but had no checkout of its repository, which a test case needs; compare it with gregale agent replay")
	case run.Trigger == api.AgentRunTriggerDev && run.Checkout == nil:
		return nil, "", 0, errors.New("the run is a dev run and may have used local working files, which a test case cannot")
	}
	started, err := client.GetAgentRunInputs(ctx, o.run)
	if err != nil {
		return nil, "", 0, err
	}
	if started.Prompt != nil && *started.Prompt != "" {
		return nil, "", 0, errors.New("the run had its own prompt, which a test case cannot; put it in the agent's prompt file or an input")
	}
	if c := run.Checkout; c != nil {
		checkout = c.Repository + "@" + c.Commit
	}
	if run.GitHub != nil {
		pullRequest = run.GitHub.Number
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, started.Inputs, "", "  "); err != nil {
		return nil, "", 0, fmt.Errorf("read the run's inputs: %w", err)
	}
	pretty.WriteByte('\n')
	if pretty.Len() > api.AgentRunInputsMaxBytes {
		// Indenting must not push inputs over the limit they were under.
		return append(bytes.TrimSpace(started.Inputs), '\n'), checkout, pullRequest, nil
	}
	return pretty.Bytes(), checkout, pullRequest, nil
}

// agentTestExpectation reads POINTER=VALUE. A value that is JSON is that
// value, and anything else is text.
func agentTestExpectation(raw string) (gregalemanifest.AgentTestExpectConfig, error) {
	pointer, value, ok := strings.Cut(raw, "=")
	if !ok || !strings.HasPrefix(pointer, "/") {
		return gregalemanifest.AgentTestExpectConfig{}, fmt.Errorf("--expect %q must be POINTER=VALUE, such as /verdict=needs_work", raw)
	}
	check := gregalemanifest.AgentTestExpectConfig{Pointer: pointer, Equals: value}
	var parsed any
	// YAML keeps a number as it is written; JSON would make it a float.
	if json.Valid([]byte(value)) && yaml.Unmarshal([]byte(value), &parsed) == nil {
		if parsed == nil {
			return check, fmt.Errorf("--expect %q: a check for null is not supported", raw)
		}
		check.Equals = parsed
	}
	return check, nil
}

// addAgentTest adds the case to the agent's tests and keeps the rest of the
// file.
func addAgentTest(before []byte, agent string, test gregalemanifest.AgentTestConfig) ([]byte, error) {
	var document yaml.Node
	if err := yaml.Unmarshal(before, &document); err != nil {
		return nil, fmt.Errorf("read gregale.yaml: %w", err)
	}
	var entry *yaml.Node
	if len(document.Content) > 0 && document.Content[0].Kind == yaml.MappingNode {
		if list := devSetupMappingValue(document.Content[0], "agents"); list != nil && list.Kind == yaml.SequenceNode {
			if i := slices.IndexFunc(list.Content, func(n *yaml.Node) bool {
				name := devSetupMappingValue(n, "name")
				return name != nil && name.Value == agent
			}); i >= 0 {
				entry = list.Content[i]
			}
		}
	}
	if entry == nil {
		return nil, fmt.Errorf("gregale.yaml declares no agent named %q", agent)
	}
	tests := devSetupMappingValue(entry, "tests")
	if tests == nil {
		tests = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		entry.Content = append(entry.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "tests"}, tests)
	}
	if tests.Kind != yaml.SequenceNode {
		return nil, fmt.Errorf("the tests of agent %q must be a list", agent)
	}
	var value yaml.Node
	if err := value.Encode(test); err != nil {
		return nil, err
	}
	tests.Content = append(tests.Content, &value)
	return encodeCheckedManifest(&document, before)
}

func writeAgentTestInputs(dir, file string, inputs []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if err := root.MkdirAll(filepath.Dir(filepath.FromSlash(file)), 0o755); err != nil {
		return err
	}
	f, err := root.OpenFile(filepath.FromSlash(file), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%s exists; use another --case name", file)
	}
	if err != nil {
		return err
	}
	_, err = f.Write(inputs)
	return errors.Join(err, f.Close())
}
