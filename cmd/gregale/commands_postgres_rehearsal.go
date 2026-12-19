package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
)

func cmdPostgresRehearsal(args []string) int {
	const usage = "usage: gregale postgres rehearsal <plan|verify-probe|run|status|check|preview-switch> [options]"
	if len(args) != 0 {
		switch args[0] {
		case "plan":
			return cmdPostgresRehearsalPlan(args[1:])
		case "verify-probe":
			return cmdPostgresRehearsalVerifyProbe(args[1:])
		case "run":
			return cmdPostgresRehearsalRun(args[1:])
		case "status":
			return cmdPostgresRehearsalStatus(args[1:])
		case "check":
			return cmdPostgresRehearsalCheck(args[1:])
		case "preview-switch":
			return cmdPostgresRehearsalPreviewSwitch(args[1:])
		}
	}
	PrintUsage(os.Stderr, usage, "postgres")
	return 1
}

func cmdPostgresRehearsalPlan(args []string) int {
	const usage = "usage: gregale postgres rehearsal plan DATABASE [--app SLUG] [--env SCOPE] --point-in-time RFC3339|latest [--path PATH (--expect-sha256 SHA256 | --expect-body-file FILE) | --probe-from RUN_ID|last-passing] [--json]"
	if len(args) == 0 {
		PrintUsage(os.Stderr, usage, "postgres")
		return 1
	}
	fs := newFlagSet("postgres rehearsal plan", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	scope := fs.String("scope", "", "binding scope (defaults to the linked environment or default)")
	point := fs.String("point-in-time", "", "exact RFC3339 restore point or latest")
	path := fs.String("path", "", "app-relative GET path for the database-backed check")
	digest := fs.String("expect-sha256", "", "lowercase SHA-256 of the expected response body")
	bodyFile := fs.String("expect-body-file", "", "hash a local file containing the exact expected response body")
	probeFrom := fs.String("probe-from", "", "reuse a completed passing rehearsal's HTTP check by run ID or last-passing")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	database := strings.TrimSpace(fs.Arg(0))
	if fs.NArg() != 1 || database == "" {
		PrintUsage(os.Stderr, usage, "postgres")
		return 1
	}
	expectedDigest := *digest
	if flagSet(fs, "expect-body-file") {
		if flagSet(fs, "expect-sha256") || flagSet(fs, "probe-from") {
			return printErr("Invalid rehearsal inputs", api.ErrValidation("choose one of --expect-body-file, --expect-sha256 or --probe-from"))
		}
		if *bodyFile == "" || *path == "" {
			return printErr("Invalid rehearsal inputs", api.ErrValidation("supply a file path with --expect-body-file and a GET path with --path"))
		}
		var err error
		expectedDigest, err = postgresRehearsalExpectedBodySHA256(*bodyFile)
		if err != nil {
			return printErr("Could not read the expected rehearsal response body", err)
		}
	}
	request, err := postgresdiagnosis.ParseAppRehearsalRequest(*point, *path, expectedDigest, *probeFrom)
	if err != nil {
		return printErr("Invalid rehearsal inputs", err)
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil {
		return printErr("Could not select an app", err)
	}
	if !api.ValidAppSlug(slug) || api.IsPreviewAppSlug(slug) {
		return printErr("Invalid app", api.ErrValidation("--app must name a parent app by slug"))
	}
	environment, err := resolveEnvironmentFlagOrContext(*scope)
	if err != nil {
		return printErr("Could not select an environment", err)
	}
	environment = postgresdiagnosis.Scope(environment)
	if environment != api.DefaultEnvScope && !api.ValidProjectEnvironmentSlug(environment) {
		return printErr("Invalid scope", api.ErrValidation("select the default scope or a named project environment"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	target, err := resolveBoundPostgresTarget(ctx, client, slug, environment, database)
	if err != nil {
		return printErr("Could not select the rehearsal target", err)
	}
	plan, err := postgresdiagnosis.ReadAppRehearsalPlan(ctx, client, target, request)
	if err != nil {
		return printErr("Could not plan the app recovery rehearsal", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(plan))
	}
	renderPostgresRehearsalPlan(osStdout, database, plan)
	return 0
}

func postgresRehearsalExpectedBodySHA256(path string) (string, error) {
	file, err := openCustomerFile(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, api.DeploymentResponseCheckMaxBodyBytes+1))
	if err != nil {
		return "", err
	}
	if len(body) > api.DeploymentResponseCheckMaxBodyBytes {
		return "", api.ErrValidation(fmt.Sprintf("the expected response body must be at most %d bytes", api.DeploymentResponseCheckMaxBodyBytes))
	}
	if !utf8.Valid(body) {
		return "", api.ErrValidation("the expected response body must be valid UTF-8")
	}
	return fmt.Sprintf("%x", sha256.Sum256(body)), nil
}

func renderPostgresRehearsalPlan(w io.Writer, database string, plan postgresdiagnosis.AppRehearsalPlan) {
	_, _ = fmt.Fprintf(w, "App recovery rehearsal for %s (%s), database %s — %s (%s)\n", plan.App, plan.Scope, database, plan.Status, plan.Code)
	_, _ = fmt.Fprintln(w, plan.Detail)
	if setup := plan.ProbeSetup; setup != nil {
		_, _ = fmt.Fprintf(w, "  Supply %s\n", strings.Join(setup.CLIFlags, " and "))
	}
	if !plan.PointInTime.IsZero() {
		_, _ = fmt.Fprintf(w, "  Restore point %s\n", plan.PointInTime.Format(time.RFC3339Nano))
	}
	if plan.ServingDeploymentID != "" {
		_, _ = fmt.Fprintf(w, "  Serving deployment %s\n", plan.ServingDeploymentID)
	}
	if binding := plan.SourceBinding; binding != nil {
		_, _ = fmt.Fprintf(w, "  Binding %s (%s), planned copy access %s\n", binding.EnvironmentKey, binding.Access, plan.PlannedAccess)
	}
	if capacity := plan.BranchCapacity; capacity != nil {
		_, _ = fmt.Fprintf(w, "  Short-lived branches %d of %d in use, %d available\n", capacity.Used, capacity.Limit, capacity.Available)
	}
	if plan.ProbeSourceRunID != "" {
		_, _ = fmt.Fprintf(w, "  Probe from rehearsal %s\n", plan.ProbeSourceRunID)
	}
	if plan.ProbePath != "" {
		_, _ = fmt.Fprintf(w, "  GET %s, expected body SHA-256 %s\n", plan.ProbePath, plan.ExpectedBodySHA256)
	}
	if admission := plan.Admission; admission != nil {
		_, _ = fmt.Fprintf(w, "  Hosted execution %s (%s)\n", admission.Status, admission.Code)
		_, _ = fmt.Fprintf(w, "  %s\n", admission.Detail)
		if capacity := admission.AppCapacity; capacity != nil {
			_, _ = fmt.Fprintf(w, "  Developer environments %d of %d in use, %d available\n", capacity.Used, capacity.Limit, capacity.Available)
		}
	} else {
		_, _ = fmt.Fprintf(w, "  Hosted execution %s\n", plan.ExecutionStatus)
	}
	_, _ = fmt.Fprintf(w, "  Next action %s\n", plan.NextAction)
}

func cmdPostgresRehearsalRun(args []string) int {
	fs := newFlagSet("postgres rehearsal run", flag.ContinueOnError)
	planFile := fs.String("plan", "", "reviewed rehearsal plan JSON file")
	run := fs.String("run-id", "", "client-supplied UUID for safe retries")
	approved := fs.Bool("yes", false, "approve a temporary restore and private app execution")
	wait := fs.Bool("wait", false, "wait for the HTTP verdict and cleanup")
	timeout := fs.Duration("timeout", postgresRehearsalWaitTimeout, "maximum wait after submission with --wait")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *planFile == "" || !*approved {
		return printErr("Confirmation required", api.ErrValidation("use gregale postgres rehearsal run --plan FILE --yes"))
	}
	if *timeout <= 0 || (!*wait && flagSet(fs, "timeout")) {
		return printErr("Invalid rehearsal timeout", api.ErrValidation("use a positive --timeout with --wait"))
	}
	if *run == "" {
		*run = uuid.NewString()
	} else if !api.ValidPostgresAppRehearsalID(*run) {
		return printErr("Invalid run ID", api.ErrValidation("--run-id must be a lowercase UUID"))
	}
	plan, err := readPostgresAppRehearsalPlan(*planFile)
	if err != nil {
		return printErr("Could not read the reviewed plan", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	request := api.StartPostgresAppRehearsalRequest{
		Approved: true, AppID: plan.AppID, DeploymentID: plan.ServingDeploymentID,
		ConfigurationHash: plan.ConfigurationHash, SourceDatabaseID: plan.SourceDatabaseID,
		SourceBindingID: plan.SourceBinding.ID, EnvironmentKey: plan.SourceBinding.EnvironmentKey,
		Scope: plan.Scope, ProjectID: plan.ProjectID, EnvironmentID: plan.EnvironmentID,
		PointInTime: plan.PointInTime, ProbePath: plan.ProbePath, ExpectedSHA256: plan.ExpectedBodySHA256,
	}
	if plan.Admission != nil {
		request.RuntimeConfigFingerprint = plan.Admission.RuntimeConfigFingerprint
	}
	// Keep retries byte-compatible with saved default-scope requests.
	if request.Scope == api.DefaultEnvScope {
		request.Scope = ""
	}
	if !request.Valid() {
		return printErr("Invalid reviewed plan", api.ErrValidation("regenerate the ready rehearsal plan with an HTTP check"))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	result, err := client.StartPostgresAppRehearsal(ctx, plan.App, *run, request)
	if err != nil {
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Status >= 400 &&
			apiErr.Problem.Status < 500 && apiErr.Problem.Status != http.StatusRequestTimeout {
			return printErr("Could not start rehearsal "+*run, err)
		}
		return reportUnconfirmedPostgresRehearsalSubmission(plan.App, *run, err)
	}
	if err := verifyPostgresRehearsalReceipt(result, plan.App, *run, &request); err != nil {
		return reportUnconfirmedPostgresRehearsalSubmission(plan.App, *run, err)
	}
	if !*wait {
		return renderPostgresAppRehearsal(result)
	}
	return finishPostgresRehearsalWait(ctx, *timeout, result, func(ctx context.Context) (api.PostgresAppRehearsal, error) {
		return readPostgresRehearsalReceipt(ctx, client, plan.App, *run, &request)
	})
}

func readPostgresAppRehearsalPlan(path string) (postgresdiagnosis.AppRehearsalPlan, error) {
	const maxBytes = 128 * 1024
	var plan postgresdiagnosis.AppRehearsalPlan
	file, err := openCustomerFile(path)
	if err != nil {
		return plan, err
	}
	defer func() { _ = file.Close() }()
	raw, err := io.ReadAll(io.LimitReader(file, maxBytes+1))
	if err != nil {
		return plan, err
	}
	if len(raw) > maxBytes || json.Unmarshal(raw, &plan) != nil ||
		plan.Status != "ready" || plan.PointInTime.IsZero() || plan.SourceBinding == nil ||
		(plan.ProbeSourceRunID != "" && !api.ValidPostgresAppRehearsalID(plan.ProbeSourceRunID)) ||
		!api.ValidPostgresAppRehearsalEnvironment(plan.Scope, plan.ProjectID, plan.EnvironmentID) ||
		plan.SourceBinding.DatabaseID != plan.SourceDatabaseID || plan.SourceBinding.AppID != plan.AppID ||
		plan.SourceBinding.Scope != plan.Scope || !api.ValidAppSlug(plan.App) || api.IsPreviewAppSlug(plan.App) {
		return plan, api.ErrValidation("a ready rehearsal plan JSON file with pinned environment identities is required")
	}
	return plan, nil
}

const (
	postgresRehearsalWaitTimeout  = 25 * time.Minute
	postgresRehearsalPollInterval = 2 * time.Second
	postgresRehearsalFailedExit   = 2
	postgresRehearsalTimeoutExit  = 3
)

func cmdPostgresRehearsalStatus(args []string) int {
	fs := newFlagSet("postgres rehearsal status", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (defaults to the linked app)")
	wait := fs.Bool("wait", false, "wait for the HTTP verdict and cleanup")
	timeout := fs.Duration("timeout", postgresRehearsalWaitTimeout, "maximum wait with --wait")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || *timeout <= 0 || !*wait && *timeout != postgresRehearsalWaitTimeout {
		return printErr("Invalid rehearsal", api.ErrValidation("use gregale postgres rehearsal status RUN_ID [--app SLUG] [--wait [--timeout DURATION]]"))
	}
	runID := fs.Arg(0)
	if !api.ValidPostgresAppRehearsalID(runID) {
		return printErr("Invalid run ID", api.ErrValidation("use a lowercase UUID for the rehearsal run"))
	}
	slug, err := resolveAppFlagOrContext(*app)
	if err != nil {
		return printErr("Could not select an app", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	poll := func(ctx context.Context) (api.PostgresAppRehearsal, error) {
		return readPostgresRehearsalReceipt(ctx, client, slug, runID, nil)
	}
	if !*wait {
		result, err := poll(context.Background())
		if err != nil {
			return printErr("Could not read rehearsal status", err)
		}
		return renderPostgresAppRehearsal(result)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return finishPostgresRehearsalWait(ctx, *timeout, api.PostgresAppRehearsal{}, poll)
}

func readPostgresRehearsalReceipt(ctx context.Context, client *api.Client, app, run string, reviewed *api.StartPostgresAppRehearsalRequest) (api.PostgresAppRehearsal, error) {
	result, err := client.GetPostgresAppRehearsal(ctx, app, run)
	if err != nil {
		return api.PostgresAppRehearsal{}, err
	}
	if err := verifyPostgresRehearsalReceipt(result, app, run, reviewed); err != nil {
		return api.PostgresAppRehearsal{}, err
	}
	return result, nil
}

func verifyPostgresRehearsalReceipt(result api.PostgresAppRehearsal, app, run string, reviewed *api.StartPostgresAppRehearsalRequest) error {
	if result.ID != run || result.App != app {
		return api.ErrValidation("rehearsal receipt did not match the selected app and run")
	}
	if reviewed != nil && (postgresdiagnosis.Scope(result.Scope) != reviewed.SourceScope() ||
		result.ProjectID != reviewed.ProjectID || result.EnvironmentID != reviewed.EnvironmentID) {
		return api.ErrValidation("rehearsal receipt did not match the reviewed environment")
	}
	return nil
}

func reportUnconfirmedPostgresRehearsalSubmission(app, run string, err error) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(struct {
			ID         string `json:"id"`
			App        string `json:"app"`
			WaitStatus string `json:"wait_status"`
			NextAction string `json:"next_action"`
		}{ID: run, App: app, WaitStatus: "submission_unconfirmed", NextAction: "retry_submission"})); code != 0 {
			return code
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "Submission of rehearsal %s for %s is unconfirmed. Retry with the same plan and --run-id %s.\n", run, app, run)
	}
	return printErr("Could not confirm rehearsal submission", err)
}

func finishPostgresRehearsalWait(ctx context.Context, timeout time.Duration, initial api.PostgresAppRehearsal, poll func(context.Context) (api.PostgresAppRehearsal, error)) int {
	deadline, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := waitForPostgresAppRehearsal(deadline, postgresRehearsalPollInterval, initial, poll)
	switch {
	case errors.Is(err, context.DeadlineExceeded) && deadline.Err() == context.DeadlineExceeded:
		if result.ID == "" {
			_ = printErr("Rehearsal wait timed out", api.NewProblem(http.StatusRequestTimeout, "rehearsal_wait_timeout", "Rehearsal wait timed out",
				"The first status read did not finish before the deadline. Retry status with the same run ID."))
		} else {
			result.NextAction = "resume_status"
			if code := renderPostgresRehearsalWait(result, "timed_out"); code != 0 {
				return code
			}
		}
		return postgresRehearsalTimeoutExit
	case err != nil:
		if initial.ID != "" {
			result.NextAction = "resume_status"
			if code := renderPostgresRehearsalWait(result, "incomplete"); code != 0 {
				return code
			}
		}
		return printErr("Could not wait for rehearsal", err)
	}
	if code := renderPostgresRehearsalWait(result, "complete"); code != 0 {
		return code
	}
	if result.Status != api.APISandboxRunPassed || result.SourceStatus == "changed" {
		return postgresRehearsalFailedExit
	}
	return 0
}

func waitForPostgresAppRehearsal(ctx context.Context, interval time.Duration, last api.PostgresAppRehearsal, poll func(context.Context) (api.PostgresAppRehearsal, error)) (api.PostgresAppRehearsal, error) {
	for first := true; ; first = false {
		awaitingSource := last.Status == api.APISandboxRunPassed && last.SourceStatus == "unavailable"
		if last.Cleanup == "complete" && (api.APISandboxRunReport{Status: last.Status}).Terminal() && !awaitingSource {
			if last.Status == api.APISandboxRunPassed && !last.HTTPCheckPassed() {
				return last, api.ErrValidation("passing rehearsal receipt is missing a successful HTTP body check")
			}
			return last, nil
		}
		if !first {
			if err := sleepContext(ctx, interval); err != nil {
				return last, err
			}
		}
		result, err := readPostgresOperationWithRetry(ctx, interval, poll)
		if err != nil {
			if ctx.Err() != nil {
				return last, ctx.Err()
			}
			return last, err
		}
		last = result
	}
}

func renderPostgresRehearsalWait(result api.PostgresAppRehearsal, waitStatus string) int {
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.PostgresAppRehearsal
			WaitStatus string `json:"wait_status"`
		}{result, waitStatus}))
	}
	if waitStatus == "timed_out" {
		_, _ = fmt.Fprintln(osStdout, "Wait timed out. Check the same run to continue tracking cleanup.")
	}
	return renderPostgresAppRehearsal(result)
}

func renderPostgresAppRehearsal(result api.PostgresAppRehearsal) int {
	if jsonOutput {
		return jsonOut(writeJSON(result))
	}
	_, _ = fmt.Fprintf(osStdout, "App recovery rehearsal %s for %s — %s\n", result.ID, result.App, result.Status)
	if result.EnvironmentID != "" {
		_, _ = fmt.Fprintf(osStdout, "  Source environment %s (%s)\n", result.Scope, result.EnvironmentID)
	}
	if result.SourceCode != "" {
		_, _ = fmt.Fprintf(osStdout, "  Source review %s (%s)\n", result.SourceStatus, result.SourceCode)
	}
	if result.FailureCode != "" {
		_, _ = fmt.Fprintf(osStdout, "  Failure %s", result.FailureCode)
		if result.FailurePhase != "" {
			_, _ = fmt.Fprintf(osStdout, " (%s)", result.FailurePhase)
		}
		_, _ = fmt.Fprintln(osStdout)
	}
	if result.NextAction != "" {
		_, _ = fmt.Fprintf(osStdout, "  Next action %s\n", result.NextAction)
	}
	if result.HTTPStatus != 0 {
		_, _ = fmt.Fprintf(osStdout, "  HTTP status %d\n", result.HTTPStatus)
	}
	if result.BodyMatched != nil {
		_, _ = fmt.Fprintf(osStdout, "  Body hash matched %t\n", *result.BodyMatched)
	}
	_, _ = fmt.Fprintf(osStdout, "  Cleanup %s\n", result.Cleanup)
	if result.Cleanup != "complete" {
		_, _ = fmt.Fprintf(osStdout, "  gregale postgres rehearsal status %s --app %s\n", result.ID, result.App)
	}
	return 0
}
