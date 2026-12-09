package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type previewLocalBuildResult struct {
	DeploymentID     string   `json:"deployment_id"`
	CommitSHA        string   `json:"commit_sha"`
	LocalCommitSHA   string   `json:"local_commit_sha"`
	RecordedStep     string   `json:"recorded_step"`
	RecordedExitCode int      `json:"recorded_exit_code"`
	LocalStep        string   `json:"local_step,omitempty"`
	LocalExitCode    *int     `json:"local_exit_code,omitempty"`
	LogLines         []string `json:"log_lines,omitempty"`
	Status           string   `json:"status"`
	Reason           string   `json:"reason,omitempty"`
}

func cmdPreviewCheckBuild(args []string) int {
	fs := newFlagSet("preview check-build", flag.ContinueOnError)
	path := fs.String("path", ".", "repair checkout")
	fix := fs.Bool("fix", false, "build the repaired working tree")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || !strings.Contains(fs.Arg(0), "://") {
		return printErr("Invalid preview build check", errors.New("supply an exact preview release link"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	plan, err := resolveDevLocalPreviewDeployment(ctx, fs.Arg(0), "", "")
	if err != nil {
		return printErr("Could not resolve preview release", err)
	}
	if plan.RecordedBuild == nil {
		return printErr("Could not replay preview build", errors.New("this release has no recorded npm build step eligible for local replay"))
	}
	root, project, head, err := devLocalPreviewCheckout(*path, plan.PreviewReproductionPlan)
	if err != nil {
		return printDevLocalPreviewError("Could not open repair checkout", err, &plan.PreviewReproductionPlan)
	}
	result := replayPreviewBuild(ctx, *plan, root, project, head, *fix)
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		printPreviewLocalBuild(result)
	}
	return result.exitCode()
}

func (r previewLocalBuildResult) exitCode() int {
	switch r.Status {
	case "matched", "passed":
		return 0
	case "interrupted":
		return 130
	}
	return 1
}

func printPreviewLocalBuild(r previewLocalBuildResult) {
	_, _ = fmt.Fprintf(osStdout, "Recorded build step %s exited %d\n", r.RecordedStep, r.RecordedExitCode)
	if r.LocalExitCode != nil {
		_, _ = fmt.Fprintf(osStdout, "Local build step %s exited %d · %s\n", r.LocalStep, *r.LocalExitCode, r.Status)
	}
	for _, line := range r.LogLines {
		_, _ = fmt.Fprintln(osStdout, line)
	}
	if r.Reason != "" {
		_, _ = fmt.Fprintln(osStdout, r.Reason)
	}
}

func replayPreviewBuild(ctx context.Context, plan previewrepro.DeploymentPlan, root, project, head string, fix bool) previewLocalBuildResult {
	result := previewLocalBuildResult{DeploymentID: plan.DeploymentID, CommitSHA: plan.CommitSHA, LocalCommitSHA: head,
		RecordedStep: plan.RecordedBuild.Step, RecordedExitCode: plan.RecordedBuild.ExitCode, Status: "blocked"}
	err := runPreviewBuild(ctx, &result, plan, root, project, head, fix)
	if err != nil {
		result.Reason = err.Error()
		if errors.Is(ctx.Err(), context.Canceled) {
			result.Status = "interrupted"
		}
	}
	return result
}

var previewRecordedNode = regexp.MustCompile(`^v?([0-9]+)(?:\.[0-9]+){0,2}$`)

func runPreviewBuild(ctx context.Context, result *previewLocalBuildResult, plan previewrepro.DeploymentPlan, root, project, head string, fix bool) error {
	if !fix {
		if head != plan.CommitSHA {
			return fmt.Errorf("checkout has head %s. Start from the recorded commit %s", head, plan.CommitSHA)
		}
		if err := requireCleanDevLocalPreviewCheckout(root, ""); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	scratch, err := os.MkdirTemp("", "gregale-preview-build-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	archive := filepath.Join(scratch, "source.tar.gz")
	if _, err := packDirToTarGzFlat(root, archive, 100, nil); err != nil {
		return err
	}
	source := filepath.Join(scratch, "source")
	if _, err := extractDeployArchive(archive, source); err != nil {
		return err
	}
	rel, err := filepath.Rel(root, project)
	if err != nil || !filepath.IsLocal(rel) {
		return errors.New("the build workload must be inside the repair checkout")
	}
	dir := filepath.Join(source, rel)
	raw, err := os.ReadFile(filepath.Join(dir, "package.json"))
	var manifest struct {
		Scripts map[string]string `json:"scripts"`
	}
	if err != nil || json.Unmarshal(raw, &manifest) != nil || manifest.Scripts["build"] == "" ||
		!fileExists(filepath.Join(dir, "package-lock.json")) {
		return errors.New("build replay requires a package-lock.json and a build script in the recorded npm workload")
	}
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + scratch, "NPM_CONFIG_CACHE=" + filepath.Join(scratch, "npm-cache"),
		"NPM_CONFIG_UPDATE_NOTIFIER=false", "CI=1"}
	node, err := devLocalToolOnPath("node", env)
	if err != nil {
		return err
	}
	npm, err := devLocalToolOnPath("npm", env)
	if err != nil {
		return err
	}
	version := exec.CommandContext(ctx, node, "--version")
	version.Env, version.Dir = env, dir
	current, err := version.Output()
	if err != nil {
		return fmt.Errorf("read local Node version: %w", err)
	}
	if required := previewRecordedNode.FindStringSubmatch(plan.NodeVersion); required != nil {
		installed := previewRecordedNode.FindStringSubmatch(strings.TrimSpace(string(current)))
		if installed == nil || installed[1] != required[1] {
			return fmt.Errorf("recorded Node version is %s and local Node is %s. Select Node %s and retry",
				plan.NodeVersion, strings.TrimSpace(string(current)), required[1])
		}
	}
	for _, args := range [][]string{{"ci"}, {"run", "build"}} {
		result.LocalStep = "npm " + strings.Join(args, " ")
		cmd := exec.CommandContext(ctx, npm, append([]string{"--no-audit", "--no-fund"}, args...)...)
		cmd.Dir, cmd.Env, cmd.WaitDelay = dir, env, time.Second
		if err := configureLocalAppProcess(cmd); err != nil {
			return err
		}
		cmd.Cancel = func() error { return signalLocalAppProcess(cmd, true) }
		log := &cappedBuffer{limit: 32 << 10}
		cmd.Stdout, cmd.Stderr = log, log
		err := cmd.Run()
		if cmd.Process != nil {
			_ = signalLocalAppProcess(cmd, true)
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		exit := 0
		if err != nil {
			var exited *exec.ExitError
			if !errors.As(err, &exited) || exited.ExitCode() < 0 {
				return fmt.Errorf("%s: %w", result.LocalStep, err)
			}
			exit = exited.ExitCode()
		}
		result.LocalExitCode = &exit
		lines := strings.Split(strings.TrimSpace(log.String()), "\n")
		result.LogLines = nil
		for _, line := range lines[max(0, len(lines)-12):] {
			if line = safetext.Clean(line); line != "" {
				result.LogLines = append(result.LogLines, line)
			}
		}
		if exit != 0 {
			if fix {
				result.Status = "failed"
			} else if result.LocalStep == result.RecordedStep && exit == result.RecordedExitCode {
				result.Status = "matched"
			} else {
				result.Status, result.Reason = "mismatch", "The local build failed at a different step or exit code"
			}
			return nil
		}
	}
	if fix {
		result.Status = "passed"
	} else {
		result.Status, result.Reason = "mismatch", "The recorded step failed and the local build completed"
	}
	return nil
}
