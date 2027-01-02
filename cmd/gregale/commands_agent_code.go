package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcode"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// Agents written in TypeScript (ADR-20261226200000) on this machine: the
// bundle, the settings and a run, with the caller's Node.

// agentCodeBundleWait bounds the bundler, which npx downloads the first time.
const agentCodeBundleWait = 2 * time.Minute

// agentCodePackage splits the agent's file into the folder of the nearest
// package.json, at or above it and inside dir, and the file's path in there.
func agentCodePackage(dir, file string) (folder, rest string, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", "", err
	}
	defer func() { _ = root.Close() }()
	if info, err := root.Stat(file); err != nil || !info.Mode().IsRegular() {
		return "", "", fmt.Errorf("code %s is not a file in the project", file)
	}
	for folder = path.Dir(file); ; folder = path.Dir(folder) {
		if info, err := root.Stat(path.Join(folder, "package.json")); err == nil && info.Mode().IsRegular() {
			rest = file
			if folder != "." {
				rest = strings.TrimPrefix(file, folder+"/")
			}
			return folder, rest, nil
		}
		if folder == "." {
			return "", "", fmt.Errorf("code %s: there is no package.json in its folder or above it", file)
		}
	}
}

// bundleAgentCode writes the agent and the program around it to one file.
func bundleAgentCode(ctx context.Context, dir, file, out string) error {
	folder, rest, err := agentCodePackage(dir, file)
	if err != nil {
		return err
	}
	limited, cancel := context.WithTimeout(ctx, agentCodeBundleWait)
	defer cancel()
	cmd := exec.CommandContext(limited, "npx", append([]string{"--yes", agentcode.BundlerPackage}, agentcode.BundleArgs(out)...)...)
	cmd.Dir = filepath.Join(dir, filepath.FromSlash(folder))
	cmd.Stdin = strings.NewReader(agentcode.Entry(rest))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	switch {
	case errors.Is(err, exec.ErrNotFound):
		return errors.New("an agent in code needs Node 22 or later with npm; install it and try again")
	case ctx.Err() != nil:
		return ctx.Err()
	case limited.Err() != nil:
		return fmt.Errorf("%s was not bundled within %s", file, agentCodeBundleWait)
	case err != nil:
		return fmt.Errorf("%s cannot be built (are its packages installed?):\n%s", file, terminalSafe(strings.TrimSpace(stderr.String())))
	}
	return nil
}

// agentCodeEnv is the environment the settings are read in: as in Gregale's
// builder, without the caller's keys.
func agentCodeEnv() []string {
	var env []string
	for _, name := range []string{"PATH", "HOME", "TMPDIR", "SystemRoot"} {
		if value, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+value)
		}
	}
	return env
}

// readAgentCode builds a code agent and returns it with the settings of its
// file, checked as a deploy checks them. The bundle stays in out. It also
// returns the settings as the build wrote them.
func readAgentCode(ctx context.Context, dir string, a gregalemanifest.AgentConfig, plan api.Plan, out string) (gregalemanifest.AgentConfig, []byte, error) {
	if err := bundleAgentCode(ctx, dir, a.Code, out); err != nil {
		return a, nil, fmt.Errorf("agents.%s: %w", a.Name, err)
	}
	limited, cancel := context.WithTimeout(ctx, time.Duration(api.AgentDefinitionReadSec)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(limited, "node", out, "definition")
	cmd.Dir, cmd.Env = filepath.Dir(out), agentCodeEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	raw, err := cmd.Output()
	switch {
	case ctx.Err() != nil:
		return a, nil, ctx.Err()
	case limited.Err() != nil:
		return a, nil, fmt.Errorf("agents.%s: %s took more than %d seconds to import; connect and load data inside a tool, not at the top of the file", a.Name, a.Code, api.AgentDefinitionReadSec)
	case err != nil:
		return a, nil, fmt.Errorf("agents.%s: %s cannot be imported: %s", a.Name, a.Code, terminalSafe(strings.TrimSpace(stderr.String())))
	}
	resolved, _, err := gregalemanifest.ParseAgentDefinition(a.Name, a.Code, raw, plan)
	return resolved, raw, err
}

// localAgentCode is readAgentCode in a folder that is removed again.
func localAgentCode(ctx context.Context, dir string, a gregalemanifest.AgentConfig, plan api.Plan) (gregalemanifest.AgentConfig, []byte, error) {
	tmp, err := os.MkdirTemp("", "gregale-agent-code-*")
	if err != nil {
		return a, nil, err
	}
	defer func() { _ = os.RemoveAll(tmp) }()
	return readAgentCode(ctx, dir, a, plan, filepath.Join(tmp, "agent.mjs"))
}

// cmdAgentDevCode runs a code agent once, as a process of this machine.
func cmdAgentDevCode(o agentDevOptions, a gregalemanifest.AgentConfig) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	run := &agentLocalRun{}
	report, err := func() (agentLocalReport, error) {
		inputs, err := agentDevInputs(o.input)
		if err != nil {
			return agentLocalReport{}, err
		}
		if run.dir, err = os.MkdirTemp("", "gregale-agent-local-*"); err != nil {
			return agentLocalReport{}, err
		}
		bundle := filepath.Join(run.dir, "agent.mjs")
		if run.agent, _, err = readAgentCode(ctx, o.dir, a, api.PlanScale, bundle); err != nil {
			return agentLocalReport{}, err
		}
		run.warnDifferences()
		PrintWarn(osStderr, "The agent runs on this machine with your permissions; Gregale's network rules and approvals do not apply")
		return run.startCode(ctx, bundle, inputs)
	}()
	defer func() { run.clean(err == nil && len(report.Files) > 0) }()
	if ctx.Err() != nil {
		PrintWarn(osStderr, "Run cancelled")
		return 130
	}
	if err != nil {
		return printErr("Could not run the agent", err)
	}
	return report.print()
}

// startCode runs the bundle on the run's files. It has the caller's
// environment, which holds the model key and what the tools need.
func (r *agentLocalRun) startCode(ctx context.Context, bundle string, inputs []byte) (agentLocalReport, error) {
	if len(inputs) == 0 {
		inputs = []byte(`{}`)
	}
	input, work := filepath.Join(r.dir, "input"), filepath.Join(r.dir, "work")
	if err := errors.Join(os.MkdirAll(input, 0o755), os.MkdirAll(work, 0o755),
		os.WriteFile(filepath.Join(input, "event.json"), inputs, 0o600)); err != nil {
		return agentLocalReport{}, err
	}
	timeout, err := r.timeoutSeconds()
	if err != nil {
		return agentLocalReport{}, err
	}
	limited, cancel := context.WithTimeout(ctx, time.Duration(timeout)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(limited, "node", bundle, "run")
	cmd.Dir = work
	cmd.Env = append(os.Environ(), agentcode.InputDirEnv+"="+input, agentcode.WorkDirEnv+"="+work)
	cmd.Stdout, cmd.Stderr = osStderr, osStderr
	cmd.WaitDelay = 5 * time.Second
	if !jsonOutput {
		PrintProgress(osStdout, "Running %s; Ctrl-C cancels it", terminalSafe(r.agent.Name))
	}
	err = cmd.Run()
	report := agentLocalReport{TimedOut: errors.Is(limited.Err(), context.DeadlineExceeded)}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) && !report.TimedOut {
		return report, err
	}
	report.ExitCode = cmd.ProcessState.ExitCode()
	if err := r.readOutputs(&report); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return report, err
	}
	return report, nil
}
