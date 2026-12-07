package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const browserRepairFilename = "browser-check.json"

type browserRepairOptions struct {
	preview, checkID, path, source, envFile, repairApp string
	fetch, reproduce, checkFix                         bool
}

type browserRepairWorkspace struct {
	Preview   string                        `json:"preview"`
	Check     api.PreviewBrowserCheck       `json:"browser_check"`
	RepairApp string                        `json:"repair_app"`
	Workloads []api.PreviewReproductionPlan `json:"workloads"`
}

type browserRepairReceipt struct {
	browserRepairWorkspace
	CheckoutPath    string             `json:"checkout_path"`
	RepairDirectory string             `json:"repair_directory"`
	CheckFixCommand string             `json:"check_fix_command"`
	LocalPass       *browserRepairPass `json:"local_browser_pass,omitempty"`
	SubmitCommand   string             `json:"submit_fix_command,omitempty"`
	ResumeCommand   string             `json:"resume_command,omitempty"`
	Status          string             `json:"status"`
	FirstFailure    string             `json:"first_failure,omitempty"`
	Reason          string             `json:"reason,omitempty"`
}

func cmdBrowserRepairCheckout(opts browserRepairOptions) int {
	id, err := uuid.Parse(opts.checkID)
	if err != nil || !api.ValidDeploymentResponseCheckID(opts.checkID) || !api.ValidPreviewAppSlug(opts.preview) {
		return printErr("Invalid browser checkout", errors.New("supply a PR preview root slug and exact failed browser check ID"))
	}
	opts.checkID = id.String()
	opts.path, err = filepath.Abs(opts.path)
	if err != nil {
		return printErr("Could not resolve repair workspace", err)
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(opts.path))
	if err != nil {
		return printErr("Could not resolve repair workspace", err)
	}
	opts.path = filepath.Join(parent, filepath.Base(opts.path))
	if opts.envFile != "" {
		opts.envFile, err = filepath.Abs(opts.envFile)
		if err != nil {
			return printErr("Could not resolve local test values", err)
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	prep, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	workspace, err := openBrowserRepairWorkspace(prep, opts)
	if err != nil {
		return printErr("Could not prepare browser repair", err)
	}
	cancel()
	command := "gregale preview checkout " + workspace.Preview + " --browser-check " + workspace.Check.ID +
		" --path " + safetext.ShellSingleQuote(opts.path)
	if opts.envFile != "" {
		command += " --env-file " + safetext.ShellSingleQuote(opts.envFile)
	}
	command = configuredPreviewRepairCommand(command)
	if jsonOutput {
		command += " --json"
	}
	receipt := browserRepairReceipt{browserRepairWorkspace: workspace, CheckoutPath: opts.path,
		CheckFixCommand: command + " --check-fix", Status: "prepared"}
	for _, workload := range workspace.Workloads {
		if workload.ParentApp == workspace.RepairApp {
			receipt.RepairDirectory = filepath.Join(browserRepairWorkloadDir(opts.path, workload.ParentApp), filepath.FromSlash(workload.SourceRoot))
		}
	}
	exit := 0
	if opts.reproduce || opts.checkFix {
		receipt.Status, receipt.FirstFailure, err = replayRepairBrowserCheck(ctx, opts.path, workspace, opts.envFile, opts.checkFix)
		if receipt.Status == "passed" {
			pass, passErr := readBrowserRepairPass(opts.path, workspace)
			if passErr != nil {
				receipt.Status, err = "blocked", passErr
			} else {
				receipt.LocalPass = &pass
				if workspace.repairWorkload().CommitSHA == workspace.Check.CommitSHA {
					receipt.SubmitCommand = configuredPreviewRepairCommand(browserFixSubmissionCommand(workspace.Preview, workspace.Check.ID, "HEAD") +
						" --path " + safetext.ShellSingleQuote(opts.path))
					if jsonOutput {
						receipt.SubmitCommand += " --json"
					}
				}
			}
		}
		if receipt.Status != "matched" && receipt.Status != "passed" {
			exit = 1
			receipt.ResumeCommand = command + " --reproduce"
			if opts.checkFix {
				receipt.ResumeCommand = receipt.CheckFixCommand
			}
			if err != nil {
				receipt.Reason = err.Error()
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				exit, receipt.Status = 130, "interrupted"
			}
		}
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Browser check %s · %s\nRepair workload in %s\n", workspace.Check.ID, receipt.Status, receipt.RepairDirectory)
		if receipt.FirstFailure != "" {
			_, _ = fmt.Fprintf(osStdout, "First failure %s\n", receipt.FirstFailure)
		}
		if receipt.Reason != "" {
			_, _ = fmt.Fprintln(osStdout, receipt.Reason)
		}
		if receipt.ResumeCommand != "" {
			_, _ = fmt.Fprintln(osStdout, receipt.ResumeCommand)
		} else {
			_, _ = fmt.Fprintln(osStdout, receipt.CheckFixCommand)
		}
		if receipt.SubmitCommand != "" {
			_, _ = fmt.Fprintf(osStdout, "After committing the fix, review its PR submission\n  %s\n", receipt.SubmitCommand)
		}
	}
	return exit
}

func openBrowserRepairWorkspace(ctx context.Context, opts browserRepairOptions) (browserRepairWorkspace, error) {
	var workspace browserRepairWorkspace
	info, err := os.Lstat(opts.path)
	if err == nil {
		if !info.IsDir() {
			return workspace, errors.New("the repair workspace must be a directory")
		}
		raw, err := os.ReadFile(filepath.Join(opts.path, browserRepairFilename))
		if err != nil {
			return workspace, fmt.Errorf("read the prepared browser repair workspace: %w", err)
		}
		if err := json.Unmarshal(raw, &workspace); err != nil {
			return workspace, err
		}
		return workspace, workspace.validate(opts)
	}
	if !errors.Is(err, os.ErrNotExist) {
		return workspace, err
	}
	if opts.checkFix {
		return workspace, errors.New("prepare the browser repair workspace with --reproduce before checking edits")
	}
	client, err := authedClient()
	if err != nil {
		return workspace, err
	}
	workspace, err = resolveBrowserRepairWorkspace(ctx, client, opts)
	if err != nil {
		return workspace, err
	}
	return workspace, prepareBrowserRepairWorkspace(ctx, opts, workspace)
}

func resolveBrowserRepairWorkspace(ctx context.Context, client *api.Client, opts browserRepairOptions) (browserRepairWorkspace, error) {
	out := browserRepairWorkspace{Preview: opts.preview, RepairApp: opts.repairApp}
	check, err := client.GetPreviewBrowserCheck(ctx, opts.preview, opts.checkID)
	if err != nil {
		return out, err
	}
	if check.ID != opts.checkID || !previewrepro.BrowserRepair(opts.preview, check) {
		return out, errors.New("choose a failed browser run that recorded the spec digest and observed every selected workload")
	}
	root, err := client.GetPreview(ctx, opts.preview)
	if err != nil {
		return out, err
	}
	if root.App.Slug != opts.preview {
		return out, errors.New("the response did not match the root preview")
	}
	if out.RepairApp == "" {
		out.RepairApp = root.App.PreviewOfSlug
		if check.FailedRequest != nil {
			out.RepairApp = check.FailedRequest.WorkloadApp
		}
	}
	check.FailedRequest = nil
	out.Check = check
	for _, workload := range check.Workloads {
		slug, err := api.PRPreviewSlug(workload.ParentApp, root.App.PreviewPRNumber)
		if err != nil || slug != workload.Preview {
			return out, errors.New("the browser run contains an invalid workload selection")
		}
		member := root
		if slug != opts.preview {
			member, err = client.GetPreview(ctx, slug)
			if err != nil {
				return out, err
			}
		}
		deployment, err := client.GetDeployment(ctx, workload.DeploymentID)
		if err != nil {
			return out, err
		}
		if member.App.Slug != slug || member.App.PreviewOfSlug != workload.ParentApp ||
			deployment.ID != workload.DeploymentID || deployment.CommitSHA != workload.CommitSHA {
			return out, errors.New("the response did not match the recorded workload release")
		}
		plan, err := previewrepro.ForDeployment(member.App, check.Repository, deployment)
		if err != nil {
			return out, err
		}
		out.Workloads = append(out.Workloads, plan.PreviewReproductionPlan)
	}
	return out, out.validate(opts)
}

func (w browserRepairWorkspace) validate(opts browserRepairOptions) error {
	if w.Preview != opts.preview || w.Check.ID != opts.checkID || !previewrepro.BrowserRepair(w.Preview, w.Check) ||
		len(w.Workloads) != len(w.Check.Workloads) || (opts.repairApp != "" && opts.repairApp != w.RepairApp) {
		return errors.New("the repair workspace does not match the selected browser run or workload")
	}
	hasRepair := false
	for i, plan := range w.Workloads {
		selected := w.Check.Workloads[i]
		if plan.ParentApp != selected.ParentApp || plan.PreviewSlug != selected.Preview ||
			plan.DeploymentID != selected.DeploymentID || plan.CommitSHA != selected.CommitSHA ||
			!strings.EqualFold(plan.RepoFullName, w.Check.Repository) || !api.ValidPreviewReproductionRoot(plan.SourceRoot) {
			return errors.New("the repair workspace contains a different workload release")
		}
		hasRepair = hasRepair || plan.ParentApp == w.RepairApp
	}
	if !hasRepair {
		return errors.New("choose --workload from the selected browser workloads")
	}
	return nil
}

func (w browserRepairWorkspace) specCheckout() api.PreviewReproductionPlan {
	return api.PreviewReproductionPlan{RepoFullName: w.Check.Repository, CommitSHA: w.Check.CommitSHA, SourceRoot: "."}
}

func browserRepairWorkloadDir(path, app string) string {
	return filepath.Join(path, "workloads", app)
}

func prepareBrowserRepairWorkspace(ctx context.Context, opts browserRepairOptions, w browserRepairWorkspace) (result error) {
	if err := os.Mkdir(opts.path, 0700); err != nil {
		return err
	}
	created, err := os.Lstat(opts.path)
	if err != nil {
		return err
	}
	defer func() {
		if current, err := os.Lstat(opts.path); result != nil && err == nil && os.SameFile(created, current) {
			_ = os.RemoveAll(opts.path)
		}
	}()
	if err := os.Mkdir(filepath.Join(opts.path, "workloads"), 0700); err != nil {
		return err
	}
	for _, plan := range slices.Concat([]api.PreviewReproductionPlan{w.specCheckout()}, w.Workloads) {
		path := filepath.Join(opts.path, "spec")
		if plan.ParentApp != "" {
			path = browserRepairWorkloadDir(opts.path, plan.ParentApp)
		}
		if _, err := preparePreviewCheckout(ctx, opts.source, path, &previewrepro.DeploymentPlan{PreviewReproductionPlan: plan}, opts.fetch); err != nil {
			return err
		}
	}
	raw, err := json.MarshalIndent(w, "", "  ")
	if err != nil {
		return err
	}
	return writeConfigAtomic(filepath.Join(opts.path, browserRepairFilename), raw)
}
