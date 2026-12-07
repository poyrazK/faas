package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

type previewCheckoutReceipt struct {
	DeploymentID      string                       `json:"deployment_id"`
	CommitSHA         string                       `json:"commit_sha"`
	ReviewURL         string                       `json:"review_url"`
	CheckoutPath      string                       `json:"checkout_path"`
	WorkloadDirectory string                       `json:"workload_directory"`
	CheckCommand      string                       `json:"check_command,omitempty"`
	CheckFixCommand   string                       `json:"check_fix_command,omitempty"`
	SubmitFixCommand  string                       `json:"submit_fix_command,omitempty"`
	TrackFixCommand   string                       `json:"track_fix_command,omitempty"`
	VerifyFixCommand  string                       `json:"verify_fix_command,omitempty"`
	Reproduction      *previewCheckoutReproduction `json:"reproduction,omitempty"`
	BuildReproduction *previewLocalBuildResult     `json:"build_reproduction,omitempty"`
	ResumeCommand     string                       `json:"resume_command,omitempty"`
}

type previewCheckoutReproduction struct {
	devLocalPreviewCheckResult
	Status string `json:"status"`
	Reason string `json:"reason,omitempty"`
}

func cmdPreviewCheckout(args []string) int {
	fs := newFlagSet("preview checkout", flag.ContinueOnError)
	path := fs.String("path", "", "new directory for the checkout")
	source := fs.String("source", "", "local source checkout (default current directory)")
	fetch := fs.Bool("fetch", false, "fetch the recorded commit from GitHub if it is unavailable locally")
	reproduce := fs.Bool("reproduce", false, "replay the recorded HTTP, browser, or build check locally")
	envFile := fs.String("env-file", "", "file of local test values for --reproduce")
	browserCheck := fs.String("browser-check", "", "exact failed required browser check")
	checkFix := fs.Bool("check-fix", false, "run the original browser spec on the edited repair workspace")
	workload := fs.String("workload", "", "parent app to edit in the browser repair workspace")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if *browserCheck != "" {
		if fs.NArg() != 1 || *path == "" || (*reproduce && *checkFix) {
			return printErr("Invalid browser checkout", errors.New("supply a preview root slug and --path. Choose either --reproduce or --check-fix"))
		}
		return cmdBrowserRepairCheckout(browserRepairOptions{preview: fs.Arg(0), checkID: *browserCheck,
			path: *path, source: *source, envFile: *envFile, repairApp: *workload, fetch: *fetch, reproduce: *reproduce, checkFix: *checkFix})
	}
	if *checkFix || *workload != "" {
		return printErr("Invalid preview checkout", errors.New("--check-fix and --workload require --browser-check"))
	}
	if fs.NArg() != 1 || !strings.Contains(fs.Arg(0), "://") || *path == "" {
		return printErr("Invalid preview checkout", errors.New("supply an exact preview release link and a new directory with --path"))
	}
	explicitEnvFile := flagSetWasSet(fs)["env-file"]
	if explicitEnvFile && !*reproduce {
		return printErr("Invalid preview checkout", errors.New("--env-file requires --reproduce"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	checkoutCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	plan, err := resolveDevLocalPreviewDeployment(checkoutCtx, fs.Arg(0), "", "")
	if err != nil {
		return printErr("Could not resolve preview release", err)
	}
	if *reproduce && plan.RecordedCheck == nil && plan.RecordedBuild == nil {
		return printErr("Could not reproduce the preview", errors.New("this deployment has no recorded HTTP check or supported npm build step"))
	}
	if explicitEnvFile && plan.RecordedBuild != nil {
		return printErr("Invalid preview checkout", errors.New("--env-file is available for local HTTP checks"))
	}
	receipt, err := preparePreviewCheckout(checkoutCtx, *source, *path, plan, *fetch)
	if err != nil {
		return printDevLocalPreviewError("Could not prepare preview checkout", err, &plan.PreviewReproductionPlan)
	}
	cancel()
	code := 0
	if *reproduce && plan.RecordedBuild != nil {
		result := replayPreviewBuild(ctx, *plan, receipt.CheckoutPath, receipt.WorkloadDirectory, receipt.CommitSHA, false)
		receipt.BuildReproduction = &result
		preparePreviewRepairCommands(&receipt, "")
		code = result.exitCode()
		if code != 0 {
			receipt.ResumeCommand = receipt.CheckCommand
		}
	} else if *reproduce {
		code = reproducePreviewCheckout(ctx, &receipt, *plan, *envFile, explicitEnvFile)
	}
	if jsonOutput {
		if err := json.NewEncoder(osStdout).Encode(receipt); err != nil {
			return printErr("Could not write checkout receipt", err)
		}
		return code
	}
	_, _ = fmt.Fprintf(osStdout, "Checked out %s in %s\nWorkload: %s\n", receipt.CommitSHA, receipt.CheckoutPath, receipt.WorkloadDirectory)
	if result := receipt.BuildReproduction; result != nil {
		printPreviewLocalBuild(*result)
	}
	if result := receipt.Reproduction; result != nil {
		if result.LocalHTTPStatus != 0 {
			_, _ = fmt.Fprintf(osStdout, "GET %s · recorded HTTP %d · local HTTP %d · %s\n",
				result.Path, result.RecordedHTTPStatus, result.LocalHTTPStatus, result.Status)
		}
		if result.Reason != "" {
			_, _ = fmt.Fprintln(osStdout, result.Reason)
		}
	}
	commands := []string{receipt.CheckCommand, receipt.CheckFixCommand}
	if receipt.ResumeCommand != "" {
		commands = []string{receipt.ResumeCommand}
	} else if receipt.Reproduction != nil || receipt.BuildReproduction != nil {
		commands = []string{receipt.CheckFixCommand}
	}
	for _, command := range commands {
		if command != "" {
			_, _ = fmt.Fprintf(osStdout, "  %s\n", command)
		}
	}
	if receipt.SubmitFixCommand != "" && code == 0 {
		_, _ = fmt.Fprintf(osStdout, "After committing the fix, review its PR submission\n  %s\n", receipt.SubmitFixCommand)
	}
	return code
}

func reproducePreviewCheckout(ctx context.Context, receipt *previewCheckoutReceipt, plan previewrepro.DeploymentPlan, envFile string, explicitEnvFile bool) int {
	checked, envPath, err := checkPreparedPreviewCheckout(ctx, *receipt, plan, envFile, explicitEnvFile)
	result := &previewCheckoutReproduction{devLocalPreviewCheckResult: checked, Status: "matched"}
	receipt.Reproduction = result
	flags := ""
	if envPath == "" && explicitEnvFile && envFile != "" {
		envPath, _ = filepath.Abs(envFile)
	}
	if envPath != "" {
		flags = " --env-file " + safetext.ShellSingleQuote(envPath)
	}
	preparePreviewRepairCommands(receipt, flags)
	if err == nil && checked.Matched {
		return 0
	}
	receipt.ResumeCommand = receipt.CheckCommand
	if err == nil {
		result.Status = "mismatch"
		result.Reason = "The local response differs from the recorded check"
		return 1
	}
	result.Status, result.Reason = "blocked", err.Error()
	if errors.Is(err, context.Canceled) {
		result.Status = "interrupted"
		return 130
	}
	return 1
}

func preparePreviewRepairCommands(receipt *previewCheckoutReceipt, flags string) {
	jsonFlag := ""
	if jsonOutput {
		jsonFlag = " --json"
	}
	receipt.CheckCommand = configuredPreviewRepairCommand(receipt.CheckCommand + flags + jsonFlag)
	if receipt.CheckFixCommand != "" {
		receipt.CheckFixCommand = configuredPreviewRepairCommand(receipt.CheckFixCommand + flags + jsonFlag)
		receipt.SubmitFixCommand = configuredPreviewRepairCommand(previewrepro.FixSubmissionCommand(receipt.ReviewURL, "HEAD") +
			" --path " + safetext.ShellSingleQuote(receipt.CheckoutPath) + jsonFlag)
		receipt.TrackFixCommand = configuredPreviewRepairCommand("gregale preview track-fix " + safetext.ShellSingleQuote(receipt.ReviewURL) +
			" --fix-commit HEAD --path " + safetext.ShellSingleQuote(receipt.CheckoutPath) + jsonFlag)
		receipt.VerifyFixCommand = configuredPreviewRepairCommand("gregale preview verify-fix " + safetext.ShellSingleQuote(receipt.ReviewURL) +
			" --fix-commit \"$FIX_COMMIT\" --wait-for-fix --timeout 2m" + jsonFlag)
	}
}

func configuredPreviewRepairCommand(command string) string {
	if profileOverride == "" {
		return command
	}
	return "gregale --profile " + safetext.ShellSingleQuote(profileOverride) + " " + strings.TrimPrefix(command, "gregale ")
}

func checkPreparedPreviewCheckout(ctx context.Context, receipt previewCheckoutReceipt, plan previewrepro.DeploymentPlan, envFile string, explicitEnvFile bool) (devLocalPreviewCheckResult, string, error) {
	checked := devLocalPreviewCheckEvidence(plan)
	opts, envPath, err := localRepairCheckOptions(ctx, receipt, plan.PreviewReproductionPlan, envFile, explicitEnvFile, true)
	if err != nil {
		return checked, envPath, err
	}
	checked, err = serveDevLocalPreviewCheck(ctx, opts, plan)
	if err == nil && checked.LocalHTTPStatus == 0 {
		err = ctx.Err()
		if err == nil {
			err = errors.New("the local app stopped before the check returned an HTTP response")
		}
	}
	return checked, envPath, err
}

func localRepairCheckOptions(ctx context.Context, receipt previewCheckoutReceipt, plan api.PreviewReproductionPlan, envFile string, explicitEnvFile, requireClean bool, pinnedEnv ...string) (devLocalAppOptions, string, error) {
	project, envPath, fileEnv, err := devLocalInputs(receipt.WorkloadDirectory, envFile, explicitEnvFile)
	if err != nil {
		return devLocalAppOptions{}, "", err
	}
	if requireClean {
		if err := requireCleanDevLocalPreviewCheckout(receipt.CheckoutPath, envPath); err != nil {
			return devLocalAppOptions{}, envPath, err
		}
	}
	fileEnv = append(fileEnv, pinnedEnv...)
	shellEnv := environWithout(os.Environ(), tokenEnvVar, legacyTokenEnvVar)
	if err := checkDevLocalPreviewInputs(plan, receipt.CheckoutPath, project, shellEnv, fileEnv, false); err != nil {
		return devLocalAppOptions{}, envPath, err
	}
	fns, app, err := planDevLocalWorkload(project, "")
	if err != nil {
		return devLocalAppOptions{}, envPath, err
	}
	if app == nil {
		return devLocalAppOptions{}, envPath, errors.New("the check requires a local HTTP app")
	}
	env := devLocalEnv(shellEnv, nil, fileEnv)
	if err := devLocalPreflight(ctx, project, fns, app, env); err != nil {
		return devLocalAppOptions{}, envPath, err
	}
	return devLocalAppOptions{
		root: project, plan: *app, env: env, envConfig: devLocalEnvConfig{path: envPath},
		noReload: true, out: osStderr, errOut: osStderr,
	}, envPath, nil
}

func preparePreviewCheckout(ctx context.Context, source, path string, plan *previewrepro.DeploymentPlan, fetch bool) (previewCheckoutReceipt, error) {
	var receipt previewCheckoutReceipt
	sourceRoot, origin, localURL, err := previewCheckoutLocalSource(ctx, source, plan, fetch)
	if err != nil {
		return receipt, err
	}
	remote := "https://github.com/" + plan.RepoFullName + ".git"
	if origin == "" {
		origin = remote
	}
	path, err = filepath.Abs(path)
	if err != nil {
		return receipt, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil {
		return receipt, fmt.Errorf("resolve checkout parent directory: %w", err)
	}
	path = filepath.Join(parent, filepath.Base(path))
	if err := os.Mkdir(path, 0700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return receipt, fmt.Errorf("checkout path %q already exists. Choose a new directory", path)
		}
		return receipt, err
	}
	created, err := os.Lstat(path)
	if err != nil {
		return receipt, err
	}
	defer func() {
		if current, err := os.Lstat(path); receipt.CheckoutPath == "" && err == nil && os.SameFile(created, current) {
			_ = os.RemoveAll(path)
		}
	}()

	if err := previewCheckoutGit(ctx, path, "init", "--quiet", "--template=", "--object-format=sha1"); err != nil {
		return receipt, err
	}
	if err := fetchPreviewCheckoutCommit(ctx, path, localURL, remote, plan.CommitSHA); err != nil {
		return receipt, err
	}
	for _, args := range [][]string{
		{"remote", "add", "origin", previewCheckoutRemote(origin)},
		{"checkout", "--quiet", "--detach", plan.CommitSHA},
	} {
		if err := previewCheckoutGit(ctx, path, args...); err != nil {
			return receipt, err
		}
	}
	if sourceRoot != "" {
		if err := copyPreviewCheckoutPushURLs(ctx, sourceRoot, path); err != nil {
			return receipt, err
		}
	}
	root, workload, err := matchDevLocalPreviewCheckout(path, plan.PreviewReproductionPlan)
	if err != nil {
		return receipt, err
	}
	receipt = previewCheckoutReceipt{
		DeploymentID: plan.DeploymentID, CommitSHA: plan.CommitSHA, ReviewURL: plan.ReviewURL,
		CheckoutPath: root, WorkloadDirectory: workload,
	}
	pathFlag := " --path " + safetext.ShellSingleQuote(root)
	if plan.CheckCommand != "" {
		receipt.CheckCommand = plan.CheckCommand + pathFlag
	}
	if plan.CheckFixCommand != "" {
		receipt.CheckFixCommand = plan.CheckFixCommand + pathFlag
	}
	return receipt, nil
}

func previewCheckoutLocalSource(ctx context.Context, source string, plan *previewrepro.DeploymentPlan, fetch bool) (root, origin, localURL string, err error) {
	root, err = gitRootFromCwd(source)
	if errors.Is(err, ErrNotInGitRepo) {
		if fetch && source == "" {
			return "", "", "", nil
		}
		err = fmt.Errorf("open a checkout of %s, select it with --source, or use --fetch without --source", plan.RepoFullName)
	}
	if err != nil {
		return "", "", "", err
	}
	origin, err = devLocalPreviewOrigin(root, plan.RepoFullName)
	if err != nil {
		if fetch && source == "" {
			return "", "", "", nil
		}
		return "", "", "", err
	}
	if err := previewCheckoutGit(ctx, root, "cat-file", "-e", plan.CommitSHA+"^{commit}"); err != nil {
		if ctx.Err() != nil {
			return "", "", "", ctx.Err()
		}
		if fetch {
			return root, origin, "", nil
		}
		return "", "", "", fmt.Errorf("fetch commit %s into the source repository or retry with --fetch", plan.CommitSHA)
	}
	return root, origin, (&url.URL{Scheme: "file", Path: filepath.ToSlash(root)}).String(), nil
}

func fetchPreviewCheckoutCommit(ctx context.Context, dir, localURL, remote, commit string) error {
	args := []string{"fetch", "--quiet", "--no-auto-maintenance", "--no-tags", "--no-recurse-submodules", "--depth=1"}
	if localURL != "" {
		return previewCheckoutGit(ctx, dir, append(args, localURL, commit)...)
	}
	// Honor normal GitHub HTTPS credentials and TLS settings. Check that the
	// user's URL rewrites still resolve to the pinned repository before contacting GitHub.
	effective, err := previewCheckoutGitTransportCommand(ctx, dir, true, "ls-remote", "--get-url", remote).Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || strings.TrimSpace(string(effective)) != remote {
		return fmt.Errorf("cannot resolve recorded commit %s at %s using the current Git HTTPS configuration", commit, remote)
	}
	out, err := previewCheckoutGitTransportCommand(ctx, dir, true, append(args, remote, commit)...).CombinedOutput()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("fetch recorded commit %s from %s: %w", commit, remote, ctx.Err())
	}
	// Git and credential helpers may print credentials in their diagnostics.
	output := strings.ToLower(string(out))
	reason := "check your GitHub HTTPS credentials, network connection, and access to the commit"
	switch {
	case strings.Contains(output, "not our ref"), strings.Contains(output, "unadvertised object"),
		strings.Contains(output, "couldn't find remote ref"):
		reason = "GitHub did not provide that commit. Check whether it is still reachable in the repository"
	case strings.Contains(output, "authentication failed"), strings.Contains(output, "could not read username"),
		strings.Contains(output, "repository not found"), strings.Contains(output, "permission denied"):
		reason = "check that your local Git credential helper can access the repository on GitHub"
	}
	return fmt.Errorf("could not fetch recorded commit %s from %s: %s", commit, remote, reason)
}

// Keep the source remote's transport while leaving HTTP credentials in the
// source repository. Credential helpers can authenticate the new checkout.
func previewCheckoutRemote(remote string) string {
	parsed, err := url.Parse(remote)
	if err == nil && (parsed.Scheme == "https" || parsed.Scheme == "http") {
		parsed.User = nil
		return parsed.String()
	}
	return remote
}

func copyPreviewCheckoutPushURLs(ctx context.Context, source, path string) error {
	cmd := previewCheckoutGitCommand(ctx, source, "config", "--local", "--null", "--get-all", "remote.origin.pushurl")
	raw, err := cmd.Output()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read origin push URLs: %w", err)
	}
	for remote := range strings.SplitSeq(strings.TrimSuffix(string(raw), "\x00"), "\x00") {
		cmd := previewCheckoutGitCommand(ctx, path, "config", "--local", "--add", "remote.origin.pushurl", previewCheckoutRemote(remote))
		if err := cmd.Run(); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("set origin push URL: %w", err)
		}
	}
	return nil
}

func previewCheckoutGit(ctx context.Context, dir string, args ...string) error {
	cmd := previewCheckoutGitCommand(ctx, dir, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

func previewCheckoutGitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	return previewCheckoutGitTransportCommand(ctx, dir, false, args...)
}

func previewCheckoutGitTransportCommand(ctx context.Context, dir string, github bool, args ...string) *exec.Cmd {
	return previewGitCommand(ctx, dir, github, []string{"-c", "core.hooksPath=" + os.DevNull}, args...)
}

func previewGitCommand(ctx context.Context, dir string, github bool, options []string, args ...string) *exec.Cmd {
	config := []string{"-c", "protocol.allow=never"}
	if github {
		config = append(config, "-c", "protocol.https.allow=always", "-c", "http.followRedirects=false")
	} else {
		config = append(config, "-c", "protocol.file.allow=always")
	}
	cmd := exec.CommandContext(ctx, "git", append(append(config, options...), args...)...)
	cmd.Dir = dir
	cmd.WaitDelay = gitPipeWaitDelay
	cmd.Env = environWithout(cmd.Environ(), "GIT_DIR", "GIT_COMMON_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE",
		"GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE", "GIT_QUARANTINE_PATH",
		"GIT_SHALLOW_FILE", "GIT_GRAFT_FILE", "GIT_CONFIG", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS", "GIT_ALLOW_PROTOCOL",
		tokenEnvVar, legacyTokenEnvVar)
	if !github {
		cmd.Env = append(environWithout(cmd.Env, "GIT_CONFIG_SYSTEM", "GIT_CONFIG_GLOBAL", "GIT_CONFIG_NOSYSTEM"),
			"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_GRAFT_FILE="+os.DevNull)
	return cmd
}
