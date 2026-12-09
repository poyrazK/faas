package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apisandbox"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/previewrepro"
	"github.com/onebox-faas/faas/pkg/safetext"
)

const productionRepairFilename = "gregale-production-repair.json"
const productionRepairPassFilename = "gregale-production-repair-pass.json"

type productionRepairPass struct {
	Repair     previewrepro.ProductionRepair `json:"repair"`
	Tree       string                        `json:"tested_source_tree"`
	Head       string                        `json:"tested_head"`
	HTTPStatus int                           `json:"local_http_status,omitempty"`
}

type promotionRepairResult struct {
	previewrepro.ProductionRepair
	CheckoutPath      string `json:"checkout_path"`
	WorkloadDirectory string `json:"workload_directory"`
	LocalHTTPStatus   int    `json:"local_http_status,omitempty"`
	TestedSourceTree  string `json:"tested_source_tree,omitempty"`
	Status            string `json:"status"`
	CheckFixCommand   string `json:"check_fix_command"`
	SubmitFixCommand  string `json:"submit_fix_command,omitempty"`
	Reason            string `json:"reason,omitempty"`
}

func cmdPromotionRepair(args []string) int {
	fs := newFlagSet("release repair", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	attempt := fs.String("from-promotion", "", "original production promotion attempt ID")
	incident := fs.String("from-incident", "", "original production regression incident ID")
	comparison := fs.String("from-comparison", "", "isolated replay comparison ID")
	path := fs.String("path", "", "separate repair checkout")
	source := fs.String("source", "", "local source repository (defaults to the current checkout)")
	fetch := fs.Bool("fetch", false, "fetch the pinned commit from GitHub if it is unavailable locally")
	envFile := fs.String("env-file", "", "file of local test values")
	checkFix := fs.Bool("check-fix", false, "run the same HTTP check after editing")
	patch := fs.String("patch", "", "validate a Git diff file in a hosted sandbox")
	run := fs.String("patch-run", "", "resume hosted validation by run ID")
	propose := fs.Bool("propose", false, "propose and verify a repair from the passing release")
	revalidate := fs.Bool("revalidate", false, "revalidate the saved GitHub repair on the current production base")
	fixture := fs.String("fixture", "", "synthetic JSON object file for a hosted validation")
	if err := fs.Parse(args); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	set := flagSetWasSet(fs)
	if set["patch"] || set["patch-run"] || set["propose"] || set["fixture"] || set["revalidate"] {
		selectors := 0
		for _, enabled := range []bool{*patch != "", *run != "", *propose, *revalidate} {
			if enabled {
				selectors++
			}
		}
		if !api.ValidDeploymentAttemptID(*attempt) || set["from-incident"] || set["from-comparison"] ||
			set["path"] || set["source"] || set["fetch"] || set["env-file"] || set["check-fix"] ||
			selectors != 1 || (set["fixture"] && (*run != "" || *revalidate)) ||
			(*run != "" && !api.ValidDeploymentAttemptID(*run)) {
			return printErr("Invalid hosted repair validation", errors.New("pass --from-promotion with one of --propose, --patch FILE, --patch-run ID, or --revalidate"))
		}
		return cmdPromotionPatch(*app, *attempt, *patch, *run, *fixture, *propose, *revalidate)
	}
	_, validIncident := api.RegressionIncidentKey(*incident)
	selectors := 0
	for _, name := range []string{"from-incident", "from-promotion", "from-comparison"} {
		if set[name] {
			selectors++
		}
	}
	if *path == "" || selectors != 1 || (set["from-incident"] && !validIncident) ||
		(set["from-promotion"] && !api.ValidDeploymentAttemptID(*attempt)) ||
		(set["from-comparison"] && !api.ValidProductionReplayComparisonID(*comparison)) {
		return printErr("Invalid production repair", errors.New("pass one --from-incident, --from-promotion or --from-comparison ID and a separate --path"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), testTerminationSignals()...)
	defer stop()
	prep, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var repair previewrepro.ProductionRepair
	var fixtureEnv []string
	if *comparison != "" {
		var fixture json.RawMessage
		repair, fixture, err = resolveReplayComparisonRepair(prep, client, *app, *comparison, true)
		if err == nil {
			fixtureEnv = []string{"GREGALE_API_SANDBOX=1", apisandbox.SeedEnvironmentKey + "=" + string(fixture)}
		}
	} else {
		repair, err = resolveProductionRepair(prep, client, *app, *attempt, *incident)
	}
	if err != nil {
		return printErr("Could not review the production repair", err)
	}
	baseline := productionRepairBaseline(repair)
	checkout, err := openProductionRepairCheckout(prep, *source, *path, repair, &baseline, *fetch, *checkFix)
	if err != nil {
		return printDevLocalPreviewError("Could not prepare production repair", err, &baseline.PreviewReproductionPlan)
	}
	cancel()
	lock, err := lockDeploySession(filepath.Join(checkout.CheckoutPath, ".git", productionRepairFilename))
	if err != nil {
		return printErr("Could not lock the production repair checkout", err)
	}
	defer func() { _ = lock.Close() }()
	passPath := filepath.Join(checkout.CheckoutPath, ".git", productionRepairPassFilename)
	if *checkFix {
		if err := os.Remove(passPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return printErr("Could not reset the local repair verification", err)
		}
	}
	local, envPath, testErr := localRepairCheckOptions(ctx, checkout, baseline.PreviewReproductionPlan, *envFile, set["env-file"], !*checkFix, fixtureEnv...)
	result := promotionRepairResult{ProductionRepair: repair, CheckoutPath: checkout.CheckoutPath,
		WorkloadDirectory: checkout.WorkloadDirectory, Status: "blocked"}
	command := repair.Command(checkout.CheckoutPath)
	if envPath == "" && *envFile != "" {
		envPath, _ = filepath.Abs(*envFile)
	}
	if envPath != "" {
		command += " --env-file " + safetext.ShellSingleQuote(envPath)
	}
	if jsonOutput {
		command += " --json"
	}
	result.CheckFixCommand = configuredPreviewRepairCommand(command + " --check-fix")
	if testErr == nil {
		var head string
		if *checkFix {
			head, testErr = productionRepairHead(ctx, checkout.CheckoutPath, "HEAD")
		}
		if testErr == nil {
			testErr = runProductionRepairCheck(ctx, &result, local, baseline, envPath, *checkFix)
		}
		if result.Status == "passed" {
			current, err := productionRepairHead(ctx, checkout.CheckoutPath, "HEAD")
			if err != nil || current != head {
				testErr = errors.New("the checkout head changed during verification. Run --check-fix again")
			} else {
				testErr = writePrivateDeployState(passPath, productionRepairPass{Repair: repair, Tree: result.TestedSourceTree, Head: head, HTTPStatus: result.LocalHTTPStatus})
			}
		}
	}
	if result.Status == "passed" {
		if testErr != nil {
			result.Status = "blocked"
		} else {
			result.SubmitFixCommand = configuredPreviewRepairCommand(productionSubmitFixCommand(repair, checkout.CheckoutPath))
			if jsonOutput {
				result.SubmitFixCommand += " --json"
			}
		}
	}
	if testErr != nil {
		result.Reason = redactErrorText(testErr.Error())
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Production release %s at %s\nRepair checkout %s\n", repair.DeploymentID, repair.CommitSHA, result.CheckoutPath)
		if repair.IncidentID != "" {
			_, _ = fmt.Fprintf(osStdout, "Incident %s\n", repair.IncidentID)
		}
		if repair.ComparisonID != "" {
			_, _ = fmt.Fprintf(osStdout, "Replay comparison %s\n", repair.ComparisonID)
		}
		_, _ = fmt.Fprintf(osStdout, "GET %s · recorded HTTP %d · local HTTP %d · %s\n", repair.Path, repair.RecordedHTTPStatus, result.LocalHTTPStatus, result.Status)
		if result.TestedSourceTree != "" {
			_, _ = fmt.Fprintf(osStdout, "Tested source tree %s\n", result.TestedSourceTree)
		}
		if result.Reason != "" {
			_, _ = fmt.Fprintln(osStdout, result.Reason)
		}
		if !*checkFix {
			_, _ = fmt.Fprintln(osStdout, result.CheckFixCommand)
		}
		if result.SubmitFixCommand != "" {
			_, _ = fmt.Fprintf(osStdout, "Commit the tested changes, then review the draft pull request\n  %s\n", result.SubmitFixCommand)
		}
	}
	if ctx.Err() != nil {
		return 130
	}
	if result.Status == "matched" || result.Status == "passed" {
		return 0
	}
	return 1
}

func resolveReplayComparisonRepair(ctx context.Context, client *api.Client, app, comparison string, includeFixture bool) (previewrepro.ProductionRepair, json.RawMessage, error) {
	slug, err := previewParentFilter(app)
	if err != nil {
		return previewrepro.ProductionRepair{}, nil, err
	}
	if slug == "" {
		return previewrepro.ProductionRepair{}, nil, errors.New("run from a linked checkout or pass --app SLUG")
	}
	resolved, err := client.GetApp(ctx, slug)
	if err != nil {
		return previewrepro.ProductionRepair{}, nil, err
	}
	return previewrepro.ForReplayComparison(ctx, client, resolved, comparison, includeFixture)
}

func resolveProductionRepair(ctx context.Context, client *api.Client, app, attempt, incident string) (previewrepro.ProductionRepair, error) {
	if incident != "" {
		detail, err := client.GetIncident(ctx, incident)
		if err != nil {
			return previewrepro.ProductionRepair{}, err
		}
		if !api.ValidAppSlug(detail.Incident.App) || (app != "" && app != detail.Incident.App) {
			return previewrepro.ProductionRepair{}, errors.New("the incident does not identify the requested production app")
		}
		resolved, err := client.GetApp(ctx, detail.Incident.App)
		if err != nil {
			return previewrepro.ProductionRepair{}, err
		}
		return previewrepro.ForRegressionIncident(ctx, client, resolved, incident, detail)
	}
	slug, err := previewParentFilter(app)
	if err != nil {
		return previewrepro.ProductionRepair{}, err
	}
	if slug == "" {
		return previewrepro.ProductionRepair{}, errors.New("run from a linked checkout or pass --app SLUG")
	}
	resolved, err := client.GetApp(ctx, slug)
	if err != nil {
		return previewrepro.ProductionRepair{}, err
	}
	failure, err := client.GetPromotionRepairFailure(ctx, slug, resolved.ID, attempt)
	if err != nil {
		return previewrepro.ProductionRepair{}, err
	}
	return previewrepro.ForProductionFailure(ctx, client, resolved, attempt, failure)
}

func productionRepairHead(ctx context.Context, root, ref string) (string, error) {
	out, err := previewCheckoutGitCommand(ctx, root, "rev-parse", "--verify", ref+"^{commit}").Output()
	head := strings.TrimSpace(string(out))
	if err != nil || !api.ValidSourceConfigurationCommit(head) {
		return "", errors.New("could not read the verified repair commit")
	}
	return head, nil
}

func productionRepairBaseline(repair previewrepro.ProductionRepair) previewrepro.DeploymentPlan {
	return previewrepro.DeploymentPlan{
		PreviewReproductionPlan: api.PreviewReproductionPlan{ParentApp: repair.App, RepoFullName: repair.Repository,
			CommitSHA: repair.CommitSHA, SourceRoot: repair.SourceRoot, DeploymentID: repair.DeploymentID},
		RecordedCheck: &apihostingreceipt.NativePreviewCheck{Path: repair.Path, HTTPStatus: repair.RecordedHTTPStatus},
	}
}

func openProductionRepairCheckout(ctx context.Context, source, path string, repair previewrepro.ProductionRepair, plan *previewrepro.DeploymentPlan, fetch, checkFix bool) (previewCheckoutReceipt, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return previewCheckoutReceipt{}, err
	}
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) && !checkFix {
		receipt, err := preparePreviewCheckout(ctx, source, path, plan, fetch)
		if err != nil {
			return receipt, err
		}
		return receipt, writePrivateDeployState(filepath.Join(receipt.CheckoutPath, ".git", productionRepairFilename), repair)
	}
	gitInfo, gitErr := os.Lstat(filepath.Join(path, ".git"))
	if err != nil || !info.IsDir() || gitErr != nil || !gitInfo.IsDir() {
		return previewCheckoutReceipt{}, errors.New("use the separate checkout prepared by release repair")
	}
	marker := filepath.Join(path, ".git", productionRepairFilename)
	identity, err := os.Lstat(marker)
	if err != nil || !identity.Mode().IsRegular() || identity.Size() > 16<<10 {
		return previewCheckoutReceipt{}, errors.New("this checkout has no production repair receipt")
	}
	raw, err := os.ReadFile(marker)
	if err != nil {
		return previewCheckoutReceipt{}, err
	}
	var stored previewrepro.ProductionRepair
	if err := json.Unmarshal(raw, &stored); err != nil || stored != repair {
		return previewCheckoutReceipt{}, errors.New("the checkout belongs to a different production repair")
	}
	root, workload, head, err := devLocalPreviewCheckout(path, plan.PreviewReproductionPlan)
	if err != nil {
		return previewCheckoutReceipt{}, err
	}
	if head != repair.CommitSHA && (!checkFix || !previewFixAncestor(ctx, root, repair.CommitSHA, head)) {
		return previewCheckoutReceipt{}, errors.New("the checkout must start at the failed commit or contain a fix based on it")
	}
	return previewCheckoutReceipt{CheckoutPath: root, WorkloadDirectory: workload, CommitSHA: repair.CommitSHA}, nil
}

func runProductionRepairCheck(ctx context.Context, result *promotionRepairResult, local devLocalAppOptions, baseline previewrepro.DeploymentPlan, envPath string, checkFix bool) error {
	before, err := localRepairSourceTree(ctx, result.CheckoutPath, envPath)
	if err != nil {
		return err
	}
	checked, err := serveDevLocalPreviewCheck(ctx, local, baseline)
	if err != nil {
		return err
	}
	if checked.LocalHTTPStatus == 0 {
		return errors.New("the local app stopped before the check returned an HTTP response")
	}
	result.LocalHTTPStatus = checked.LocalHTTPStatus
	after, err := localRepairSourceTree(ctx, result.CheckoutPath, envPath)
	if err != nil {
		return err
	}
	if before != after {
		return errors.New("the source tree changed during the HTTP check; run it again")
	}
	result.TestedSourceTree = before
	switch {
	case checkFix && checked.LocalHTTPStatus >= 200 && checked.LocalHTTPStatus < 300:
		result.Status = "passed"
	case checkFix:
		result.Status = "failed"
	case checked.Matched:
		result.Status = "matched"
	default:
		result.Status = "mismatch"
	}
	return nil
}
