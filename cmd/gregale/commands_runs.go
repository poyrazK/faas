package main

// Customer-facing disposable Runs commands (ADR-171).
//
// `gregale run` submits source to a fresh Firecracker VM. It accepts either a
// single source file or a bounded directory bundle. The VM has loopback-only
// networking, an internal ephemeral scratch filesystem, and is destroyed
// after the terminal result; no persistent workspace is implied.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executioncontract"
)

const (
	executionPollIntervalDefault = 250 * time.Millisecond
	executionWaitTimeoutDefault  = 6 * time.Minute
)

type executionArtifactInputFlags []api.ExecutionArtifactInput

func (f *executionArtifactInputFlags) String() string { return "" }

func (f *executionArtifactInputFlags) Set(value string) error {
	if len(*f) >= api.ExecutionArtifactInputMaxFiles {
		return fmt.Errorf("at most %d artifact inputs are allowed", api.ExecutionArtifactInputMaxFiles)
	}
	colon, equal := strings.IndexByte(value, ':'), strings.LastIndexByte(value, '=')
	if colon <= 0 || equal <= colon+1 || equal == len(value)-1 {
		return fmt.Errorf("expected RUN_ID:ARTIFACT_NAME=DESTINATION_PATH")
	}
	*f = append(*f, api.ExecutionArtifactInput{
		ExecutionID: value[:colon],
		Name:        value[colon+1 : equal],
		Path:        value[equal+1:],
	})
	return nil
}

func cmdRun(args []string) int {
	if len(args) > 0 && runRecordVerbs[args[0]] {
		return printErr("Unknown run command", fmt.Errorf("%q is a `gregale runs` command: use `gregale runs %s`, or `gregale run --image %s` for an image with that name", args[0], args[0], args[0]))
	}
	if len(args) > 0 && args[0] == "deliveries" {
		return cmdRunDeliveries(args[1:])
	}
	if len(args) > 0 && args[0] == "controls" {
		return cmdRunControls(args[1:])
	}
	if len(args) > 0 && args[0] == "history" {
		return cmdRunHistory(args[1:])
	}
	if len(args) > 0 && args[0] == "tasks" {
		return cmdRunTasks(args[1:])
	}
	if len(args) > 0 && args[0] == "environments" {
		return cmdRunEnvironments(args[1:])
	}
	fs := newFlagSet("run", flag.ContinueOnError)
	customerRef := fs.String("customer-ref", "", "customer policy; bindings determine narrow caller attribution")
	runtimeName := fs.String("runtime", string(api.ExecutionRuntimeNode22), "isolated runtime (node22|node24|python312|python313)")
	environmentID := fs.String("environment", "", "immutable ready dependency environment ID")
	profile := fs.String("profile", string(api.ExecutionProfileStandard), "dependency profile (standard|python-data-v1; data requires python313)")
	workflowID := fs.String("workflow-id", "", "caller-generated workflow grouping id")
	stepLabel := fs.String("step-label", "", "short label for this step within --workflow-id")
	idempotencyKey := fs.String("idempotency-key", "", "stable key for retrying the same source Run submission")
	source := fs.String("source", "", "source code (use --file for a local file)")
	file := fs.String("file", "", "read source from a local regular file; on Node a .ts file runs as TypeScript")
	dir := fs.String("dir", "", "read a bounded ephemeral source bundle from a local directory")
	var inputFileIDs executionInputFileIDFlags
	fs.Var(&inputFileIDs, "input-file-id", "retained file at RELATIVE_PATH=FILE_UUID below context.input_dir (repeatable)")
	var inputFiles executionInputFileFlags
	fs.Var(&inputFiles, "input-file", "data file at RELATIVE_PATH=LOCAL_FILE below context.input_dir (repeatable)")
	artifactStorage := fs.String("artifact-storage", "", "output artifact storage (inline|stored)")
	maxArtifactBytes := fs.Int64("max-artifact-bytes", 0, "stored output file byte budget")
	var allowHosts executionOutputFileFlags
	fs.Var(&allowHosts, "allow-host", "public domain the code may reach on ports 80 and 443; without one it has no network (repeatable)")
	var outputFiles executionOutputFileFlags
	fs.Var(&outputFiles, "output-file", "file below context.output_dir to export (repeatable)")
	var artifactInputs executionArtifactInputFlags
	fs.Var(&artifactInputs, "artifact-input", "stage RUN_ID:ARTIFACT_NAME at DESTINATION_PATH from a successful run (repeatable; requires --dir)")
	outputDir := fs.String("output-dir", "", "save exported artifacts locally; implies --wait")
	entrypoint := fs.String("entrypoint", "", "normalized bundle path to execute (required with --dir)")
	input := fs.String("input", "", "JSON input (inline | @file | - for stdin)")
	inputSchemaPath := fs.String("input-schema", "", "local JSON Schema for input validation")
	resultSchemaPath := fs.String("result-schema", "", "local JSON Schema for the returned result")
	executionClass := fs.String("execution-class", "", "execution class: standard or extended (up to five minutes)")
	timeoutMS := fs.Int("timeout-ms", 0, "maximum execution time in milliseconds")
	memoryMB := fs.Int("memory-mb", 0, "memory limit in MB")
	cpuMillicores := fs.Int("cpu-millicores", 0, "CPU limit in millicores")
	diskMB := fs.Int("ephemeral-disk-mb", 0, "ephemeral scratch size in MB")
	maxOutputBytes := fs.Int("max-output-bytes", 0, "combined stdout/stderr/result/artifacts cap")
	wait := fs.Bool("wait", false, "wait for the terminal result")
	watch := fs.Bool("watch", false, "stream live output while waiting for the terminal result")
	pollInterval := fs.Duration("poll-interval", executionPollIntervalDefault, "status polling interval when --wait is set")
	waitTimeout := fs.Duration("wait-timeout", executionWaitTimeoutDefault, "maximum client wait duration")
	flags, positional := splitArgsForFlags(args, "wait", "watch")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	key := strings.TrimSpace(*idempotencyKey)
	if err := validateDeployIdempotencyKey(key); err != nil {
		return printErr("Invalid --idempotency-key", err)
	}
	for _, character := range key {
		if character > '~' {
			return printErr("Invalid --idempotency-key", errors.New("must contain printable ASCII characters only"))
		}
	}
	if err := api.ValidateExecutionOutputFiles(outputFiles); err != nil {
		return printErr("Invalid output files", err)
	}
	if *outputDir != "" {
		*wait = true
	}
	legacyMode := *source != "" || *file != ""
	bundleMode := *dir != ""
	if len(positional) != 0 || (legacyMode && bundleMode) || (!legacyMode && !bundleMode) || (*source != "" && *file != "") || (bundleMode && *entrypoint == "") || (!bundleMode && *entrypoint != "") || (!bundleMode && len(artifactInputs) != 0) {
		PrintUsage(osStderr, "usage: gregale run --runtime R (--source CODE | --file PATH | --dir PATH --entrypoint FILE) [--workflow-id ID --step-label LABEL] [--artifact-input RUN_ID:NAME=PATH]... [--input J|@file|-] [--wait|--watch]", "run")
		return 1
	}
	if err := api.ValidateExecutionWorkflowMetadata(*workflowID, *stepLabel); err != nil {
		return printErr("Invalid workflow metadata", err)
	}
	if *pollInterval <= 0 || *waitTimeout <= 0 {
		PrintUsage(osStderr, "usage: gregale run ... [--poll-interval D] [--wait-timeout D]", "run")
		return 1
	}

	var sourceBytes []byte
	var files []api.ExecutionFile
	var err error
	if bundleMode {
		files, err = executionBundle(*dir, *entrypoint)
		if err != nil {
			return printErr("Could not read source bundle", err)
		}
	} else {
		sourceBytes, err = executionSource(*source, *file)
		if err != nil {
			return printErr("Could not read source", err)
		}
		if name := typeScriptEntrypoint(api.ExecutionRuntime(*runtimeName), *file); name != "" {
			*entrypoint, files, sourceBytes = name, []api.ExecutionFile{{Path: name, Content: sourceBytes}}, nil
		}
	}
	inputBytes, err := resolveExecutionInput(*input)
	if err != nil {
		return printErr("Invalid input", err)
	}
	req := api.CreateExecutionRequest{
		CustomerRef: *customerRef,
		WorkflowID:  *workflowID, StepLabel: *stepLabel,
		Profile: api.ExecutionProfile(*profile),
		Runtime: api.ExecutionRuntime(*runtimeName), Source: string(sourceBytes),
		Entrypoint: *entrypoint, Files: files, ArtifactInputs: artifactInputs,
		Input: inputBytes, InputFiles: inputFileIDs, OutputFiles: outputFiles, ArtifactStorage: api.ExecutionArtifactStorage(*artifactStorage),
		Limits: &api.ExecutionLimitRequest{
			Class:           api.ExecutionClass(*executionClass),
			TimeoutMS:       *timeoutMS,
			MemoryMB:        *memoryMB,
			CPUMillicores:   *cpuMillicores,
			EphemeralDiskMB: *diskMB,
			MaxOutputBytes:  *maxOutputBytes, MaxArtifactBytes: *maxArtifactBytes,
		},
	}
	// Explicitly send the v1 deny-all policy. This keeps receipts and audit
	// records unambiguous and prevents a future server default from widening
	// the security posture of an older CLI binary.
	req.EnvironmentID = *environmentID
	if req.Network, err = executionNetworkFromFlags(allowHosts); err != nil {
		return printErr("Invalid --allow-host", err)
	}
	if req.InputSchema, err = readExecutionSchema(*inputSchemaPath); err != nil {
		return printErr("Invalid input schema", err)
	}
	if req.ResultSchema, err = readExecutionSchema(*resultSchemaPath); err != nil {
		return printErr("Invalid result schema", err)
	}
	if err := executioncontract.CheckRequest(req); err != nil {
		return printErr("Invalid Run contract", err)
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	submitCtx := api.ContextWithIdempotencyKey(context.Background(), key)
	if len(inputFileIDs)+len(inputFiles) > api.ExecutionFileMaxInputs {
		return printErr("Too many input files", fmt.Errorf("at most %d inputs are allowed", api.ExecutionFileMaxInputs))
	}
	localInputs, err := prepareExecutionLocalInputs(submitCtx, client, inputFiles)
	if err != nil {
		return printErr("Could not prepare input files", err)
	}
	defer closeExecutionLocalInputs(localInputs)
	resp, err := submitExecutionWithLocalFiles(submitCtx, client, req, localInputs)
	if err != nil {
		inspect := recoveryCLI() + " sandbox list"
		if *workflowID != "" {
			inspect += " --workflow-id " + recoveryArgument(*workflowID)
		}
		return printRunSubmissionError("Run submission failed", err, inspect, key != "")
	}
	if !*wait && !*watch {
		if jsonOutput {
			return jsonOut(writeJSON(resp))
		}
		PrintOK(osStdout, "Run %s queued (status=%s).", resp.ID, resp.Status)
		return 0
	}

	waitContext := context.Background()
	if *watch {
		var stop func()
		waitContext, stop = signal.NotifyContext(waitContext, os.Interrupt)
		defer stop()
	}
	ctx, cancel := context.WithTimeout(waitContext, *waitTimeout)
	defer cancel()
	if *watch {
		resp, err = watchExecution(ctx, client, resp.ID)
		if err != nil {
			if errors.Is(err, context.Canceled) && waitContext.Err() != nil {
				return 130
			}
			if errors.Is(err, context.DeadlineExceeded) {
				return printErr("Run wait timed out", err)
			}
			return printErr("Run watch failed", err)
		}
		if err := saveExecutionArtifactsWithClient(ctx, client, resp, *outputDir); err != nil {
			return printErr("Could not save artifacts", err)
		}
		if jsonOutput {
			if resp.Status != api.ExecutionStatusSucceeded || resp.ContractFailed() {
				return 1
			}
			return 0
		}
		return renderExecutionTerminalSummary(resp)
	}
	for !resp.Status.Terminal() {
		select {
		case <-ctx.Done():
			return printErr("Run wait timed out", ctx.Err())
		case <-time.After(*pollInterval):
		}
		resp, err = client.GetExecution(ctx, resp.ID)
		if err != nil {
			return printErr("Run status failed", err)
		}
	}
	if err := saveExecutionArtifactsWithClient(ctx, client, resp, *outputDir); err != nil {
		return printErr("Could not save artifacts", err)
	}
	if jsonOutput {
		if code := jsonOut(writeJSON(resp)); code != 0 {
			return code
		}
		if resp.Status != api.ExecutionStatusSucceeded || resp.ContractFailed() {
			return 1
		}
		return 0
	}
	return renderExecutionTerminal(resp)
}

// runsUsage also names where the rest of `gregale sandbox` is: an unknown
// `gregale sandbox` verb reaches cmdRuns, and its usage alone hid session,
// browser, run and the others.
const runsUsage = "usage: gregale runs <list|get|status|cancel|artifacts|workflow|capabilities> [<id>]\n" +
	"  sessions, browsers, run, job and template: gregale sandbox --help"

func cmdRuns(args []string) int {
	if len(args) == 0 {
		PrintUsage(osStderr, runsUsage, "runs")
		return 1
	}
	verb := args[0]
	if verb == "capabilities" {
		return cmdRunsCapabilities(args[1:])
	}
	if verb == "artifacts" {
		return cmdRunsArtifacts(args[1:])
	}
	if verb == "workflow" {
		return cmdRunsWorkflow(args[1:])
	}
	if verb == "list" {
		return cmdRunsList(args[1:])
	}
	if verb != "get" && verb != statusLiteral && verb != "cancel" {
		PrintUsage(osStderr, runsUsage, "runs")
		return 1
	}
	flags, positional := splitArgsForFlags(args[1:])
	if len(flags) != 0 || len(positional) != 1 {
		PrintUsage(osStderr, "usage: gregale runs <list|get|status|cancel|artifacts|capabilities> [<id>]", "runs")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var resp api.ExecutionResponse
	if verb == "cancel" {
		resp, err = client.CancelExecution(ctx, positional[0])
	} else {
		resp, err = client.GetExecution(ctx, positional[0])
	}
	if err != nil {
		return printErr("Run request failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	if verb == "cancel" {
		PrintOK(osStdout, "Run %s cancellation requested (status=%s).", resp.ID, resp.Status)
		return 0
	}
	if resp.Status.Terminal() {
		return renderExecutionTerminal(resp)
	}
	PrintProgress(osStdout, "Run %s status=%s.", resp.ID, resp.Status)
	return 0
}

func cmdRunsWorkflow(args []string) int {
	if len(args) > 0 && args[0] == "watch" {
		return cmdPipelineWatch(args[1:])
	}
	if len(args) > 0 && args[0] == "rerun" {
		return cmdPipelineRerun(args[1:])
	}
	if len(args) > 0 && args[0] == "cancel" {
		return cmdRunsWorkflowCancel(args[1:])
	}
	if len(args) > 0 && args[0] == "run" {
		return cmdRunsWorkflowRun(args[1:])
	}
	flags, positional := splitArgsForFlags(args)
	if len(flags) != 0 || len(positional) != 1 {
		PrintUsage(osStderr, "usage: gregale sandbox workflow <workflow-id> [--json]", "runs")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetExecutionWorkflow(context.Background(), positional[0])
	if err != nil {
		return printErr("Could not get run workflow", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	counts := resp.StatusCounts
	usage := resp.Usage
	PrintOK(osStdout, "Workflow %s: runs=%d queued=%d restoring=%d running=%d succeeded=%d failed=%d timed_out=%d out_of_memory=%d cancelled=%d", resp.WorkflowID, resp.RunCount, counts.Queued, counts.Restoring, counts.Running, counts.Succeeded, counts.Failed, counts.TimedOut, counts.OutOfMemory, counts.Cancelled)
	for _, managed := range resp.Managed {
		PrintProgress(osStdout, "Managed continuation: status=%s steps=%d admitted_steps=%d plan=%s.", managed.Status, managed.StepCount, managed.NextStep, managed.PlanID)
		if managed.Pipeline != nil {
			for _, step := range managed.Pipeline.Steps {
				for _, a := range step.Attempts {
					PrintProgress(osStdout, "Step %q attempt %d: Run %s (%s).", step.Label, a.Attempt, a.RunID, a.Status)
				}
			}
		}
		if managed.Error != "" {
			PrintProgress(osStdout, "Managed workflow detail: %s", managed.Error)
		}
	}
	PrintProgress(osStdout, "Terminal usage: wall=%dms cpu=%dms peak-memory=%dMB output=%d bytes.", usage.WallTimeMS, usage.CPUTimeMS, usage.PeakMemoryMB, usage.OutputBytes)
	return 0
}

func cmdRunsWorkflowRun(args []string) int {
	fs := newFlagSet("runs workflow run", flag.ContinueOnError)
	manifestPath := fs.String("manifest", "", "JSON file describing Run workflow steps")
	pollInterval := fs.Duration("poll-interval", executionPollIntervalDefault, "status polling interval")
	waitTimeout := fs.Duration("wait-timeout", 30*time.Minute, "maximum client wait duration")
	dryRun := fs.Bool("dry-run", false, "validate and preview the workflow without creating Runs")
	managed := fs.Bool("managed", false, "let the control plane continue a bounded Run DAG after this client exits")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if *manifestPath == "" || len(fs.Args()) != 0 || *pollInterval <= 0 || *waitTimeout <= 0 {
		PrintUsage(osStderr, "usage: gregale sandbox workflow run --manifest PLAN.json [--managed] [--dry-run] [--poll-interval D] [--wait-timeout D]", "runs")
		return 1
	}
	if handled, code := cmdPipelineManifest(*manifestPath, *managed, *dryRun); handled {
		return code
	}
	plan, err := loadExecutionWorkflowPlan(*manifestPath)
	if err != nil {
		return printErr("Could not read workflow manifest", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	waitContext, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(waitContext, *waitTimeout)
	defer cancel()
	if *dryRun {
		preview, previewErr := previewExecutionWorkflow(ctx, client, plan)
		if jsonOutput {
			if code := jsonOut(writeJSON(preview)); code != 0 {
				return code
			}
		} else {
			if len(preview.Steps) != 0 {
				PrintOK(osStdout, "Workflow %s preview (plan %s, policy=%s, parallel=%d/%d, available slots=%d).", preview.WorkflowID, preview.PlanID, preview.FailurePolicy, preview.EffectiveMaxParallelSteps, preview.RequestedMaxParallelSteps, preview.AvailableParallelSlots)
				for _, step := range preview.Steps {
					if step.RunID != "" {
						PrintProgress(osStdout, "Step %q: %s (Run %s, status=%s).", step.Label, step.State, step.RunID, step.RunStatus)
					} else {
						PrintProgress(osStdout, "Step %q: %s (runtime=%s, profile=%s).", step.Label, step.State, step.Runtime, step.Profile)
					}
					if step.Detail != "" {
						PrintProgress(osStdout, "Step %q detail: %s", step.Label, step.Detail)
					}
				}
			}
			if len(preview.Steps) != 0 {
				PrintProgress(osStdout, "Dry run only: no Runs were created. Admission or quota can change before execution.")
			}
		}
		if previewErr != nil {
			return printErr("Workflow preview failed", previewErr)
		}
		return 0
	}
	if *managed {
		request, err := managedExecutionWorkflowRequest(plan)
		if err != nil {
			return printErr("Managed workflow is not supported for this manifest", err)
		}
		managedResult, err := client.CreateManagedExecutionWorkflow(ctx, request)
		if err != nil {
			return printErr("Managed workflow submission failed", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(managedResult))
		}
		PrintOK(osStdout, "Managed workflow %s accepted (plan %s, status=%s, steps=%d). The control plane continues after this client exits.", managedResult.WorkflowID, managedResult.PlanID, managedResult.Status, managedResult.StepCount)
		return 0
	}
	result, runErr := runExecutionWorkflow(ctx, client, plan, *pollInterval)
	if jsonOutput {
		if code := jsonOut(writeJSON(result)); code != 0 {
			return code
		}
	} else {
		for _, step := range result.Steps {
			PrintOK(osStdout, "Step %q: Run %s (status=%s).", step.Label, step.Run.ID, step.Run.Status)
		}
		for _, label := range result.BlockedSteps {
			PrintProgress(osStdout, "Step %q was blocked because a dependency did not succeed.", label)
		}
		for _, failure := range result.ResultContractFailures {
			PrintProgress(osStdout, "Step %q result contract failed: %s", failure.Label, failure.Detail)
		}
	}
	if runErr != nil {
		if errors.Is(runErr, context.Canceled) && waitContext.Err() != nil {
			if !jsonOutput {
				PrintProgress(osStdout, "Workflow progress is saved; rerun the same manifest to resume.")
			}
			return 130
		}
		if errors.Is(runErr, context.DeadlineExceeded) {
			return printErr("Workflow wait timed out", runErr)
		}
		return printErr("Workflow stopped", runErr)
	}
	if !jsonOutput {
		PrintOK(osStdout, "Workflow %s completed (%d steps).", result.WorkflowID, len(result.Steps))
	}
	return 0
}

func managedExecutionWorkflowRequest(plan executionWorkflowPlan) (api.CreateManagedExecutionWorkflowRequest, error) {
	if _, _, err := executionWorkflowPlanID(plan); err != nil {
		return api.CreateManagedExecutionWorkflowRequest{}, err
	}
	if _, err := compileExecutionWorkflowResultSchemas(plan); err != nil {
		return api.CreateManagedExecutionWorkflowRequest{}, err
	}
	request := api.CreateManagedExecutionWorkflowRequest{
		WorkflowID: plan.WorkflowID, Version: plan.Version,
		MaxParallelSteps: plan.MaxParallelSteps, FailurePolicy: plan.FailurePolicy,
	}
	for _, step := range plan.Steps {
		if len(step.Request.ArtifactInputs) != 0 {
			return api.CreateManagedExecutionWorkflowRequest{}, fmt.Errorf("step %q uses external artifact inputs, which are not available in managed mode yet", step.Label)
		}
		stepRequest := prepareExecutionWorkflowRequest(plan, "", step)
		stepRequest.WorkflowID = ""
		stepRequest.StepLabel = ""
		artifactInputs := make([]api.ManagedExecutionWorkflowArtifactInput, len(step.ArtifactInputs))
		for i, input := range step.ArtifactInputs {
			artifactInputs[i] = api.ManagedExecutionWorkflowArtifactInput{FromStep: input.FromStep, Name: input.Name, Path: input.Path}
		}
		request.Steps = append(request.Steps, api.CreateManagedExecutionWorkflowStep{
			Label: step.Label, DependsOn: append([]string(nil), step.DependsOn...),
			InputFromPreviousResult:  step.InputFromPreviousResult,
			IncludeDependencyResults: step.IncludeDependencyResults,
			ArtifactInputs:           artifactInputs,
			ResultSchema:             append(json.RawMessage(nil), step.ResultSchema...),
			Request:                  stepRequest,
		})
	}
	if err := api.ValidateCreateManagedExecutionWorkflow(request); err != nil {
		return api.CreateManagedExecutionWorkflowRequest{}, err
	}
	return request, nil
}

func cmdRunsCapabilities(args []string) int {
	if len(args) != 0 {
		PrintUsage(osStderr, "usage: gregale sandbox capabilities [--json]", "runs")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetExecutionCapabilities(context.Background())
	if err != nil {
		return printErr("Could not get Runs capabilities", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}

	availability := "unavailable"
	if resp.AdmissionAvailable {
		availability = "available"
	}
	_, _ = fmt.Fprintf(osStdout, "Admission API: %s (plan=%s)\n", availability, resp.Plan)
	_, _ = fmt.Fprintf(osStdout, "Runtimes: %s\n", joinExecutionRuntimes(resp.Runtimes))
	for _, profile := range resp.Profiles {
		_, _ = fmt.Fprintf(osStdout, "Profile %s: %s\n", profile.Profile, joinExecutionRuntimes(profile.Runtimes))
	}
	_, _ = fmt.Fprintf(osStdout, "Network modes: %s\n", strings.Join(networkModeStrings(resp.NetworkModes), ", "))
	if len(resp.UnavailableReasons) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Unavailable reasons: %s\n", strings.Join(resp.UnavailableReasons, ", "))
	}
	if limits := resp.Limits; limits != nil {
		_, _ = fmt.Fprintf(osStdout, "Limits: concurrent=%d source=%dB input=%dB output=%d..%dB timeout=%d..%dms memory=%d..%dMB cpu=%d..%dmillicores ephemeral_disk=%d..%dMB pids=%d\n",
			limits.MaxConcurrentRuns, limits.MaxSourceBytes, limits.MaxInputBytes,
			limits.DefaultOutputBytes, limits.MaxOutputBytes,
			limits.DefaultTimeoutMS, limits.MaxTimeoutMS,
			limits.DefaultMemoryMB, limits.MaxMemoryMB,
			limits.DefaultCPUMillicores, limits.MaxCPUMillicores,
			limits.DefaultEphemeralDiskMB, limits.MaxEphemeralDiskMB, limits.PIDsMax)
		_, _ = fmt.Fprintf(osStdout, "Request caps: bundle_files=%d artifact_inputs=%d output_files=%d artifact_path=%dB\n",
			limits.MaxBundleFiles, limits.MaxArtifactInputs, limits.MaxOutputFiles, limits.MaxArtifactPathBytes)
	}
	_, _ = fmt.Fprintln(osStdout, "Availability covers account entitlement and the control-plane admission gate; it does not guarantee scheduler or profile-image readiness.")
	return 0
}

func joinExecutionRuntimes(runtimes []api.ExecutionRuntime) string {
	values := make([]string, len(runtimes))
	for i, runtime := range runtimes {
		values[i] = string(runtime)
	}
	return strings.Join(values, ", ")
}

// executionNetworkFromFlags is deny-all without hosts, and an allowlist of
// exactly those hosts with them.
func executionNetworkFromFlags(hosts []string) (*api.ExecutionNetworkPolicy, error) {
	if len(hosts) == 0 {
		return &api.ExecutionNetworkPolicy{Mode: api.ExecutionNetworkNone}, nil
	}
	allow, err := api.NormalizeExecutionNetworkAllow(hosts)
	if err != nil {
		return nil, err
	}
	return &api.ExecutionNetworkPolicy{Mode: api.ExecutionNetworkAllowlist, Allow: allow}, nil
}

func networkModeStrings(modes []api.ExecutionNetworkMode) []string {
	values := make([]string, len(modes))
	for i, mode := range modes {
		values[i] = string(mode)
	}
	return values
}

func cmdRunsList(args []string) int {
	fs := newFlagSet("runs-list", flag.ContinueOnError)
	limit := fs.Int("limit", 50, "maximum number of runs (1..200)")
	offset := fs.Int("offset", 0, "number of matching runs to skip")
	status := fs.String("status", "", "filter by lifecycle status")
	workflowID := fs.String("workflow-id", "", "filter by caller-generated workflow id")
	flags, positional := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) != 0 || validateCLILimit("limit", *limit, 200) != nil || *offset < 0 {
		PrintUsage(osStderr, "usage: gregale sandbox list [--limit N] [--offset N] [--status STATUS] [--workflow-id ID]", "runs")
		return 1
	}
	filter := api.ExecutionStatus(*status)
	if filter != "" && !filter.Valid() {
		PrintUsage(osStderr, "usage: gregale sandbox list [--limit N] [--offset N] [--status STATUS] [--workflow-id ID]", "runs")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var resp api.ExecutionListResponse
	if *workflowID == "" {
		resp, err = client.ListExecutions(context.Background(), *limit, *offset, filter)
	} else {
		resp, err = client.ListExecutionsForWorkflow(context.Background(), *workflowID, *limit, *offset, filter)
	}
	if err != nil {
		return printErr("Could not list runs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderExecutionList(osStdout, resp)
	return 0
}

func renderExecutionList(w io.Writer, resp api.ExecutionListResponse) {
	if len(resp.Executions) == 0 {
		_, _ = fmt.Fprintln(w, "(no runs)")
		return
	}
	_, _ = fmt.Fprintf(w, "%-36s %-12s %-10s %s\n", "id", "status", "runtime", "created")
	for _, execution := range resp.Executions {
		_, _ = fmt.Fprintf(w, "%-36s %-12s %-10s %s\n", execution.ID, execution.Status, execution.Runtime, execution.CreatedAt)
	}
}

func executionSource(inline, path string) ([]byte, error) {
	if inline != "" {
		return []byte(inline), nil
	}
	f, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, int64(api.ExecutionSealedPayloadMaxBytes)+1))
}

// typeScriptEntrypoint is the bundle path for a TypeScript --file on a Node
// runtime, or "". A Run's single source is always loaded as JavaScript; Node
// strips types only from a file named as TypeScript, so it goes as a bundle.
func typeScriptEntrypoint(runtime api.ExecutionRuntime, file string) string {
	if runtime != api.ExecutionRuntimeNode22 && runtime != api.ExecutionRuntimeNode24 {
		return ""
	}
	switch ext := strings.ToLower(filepath.Ext(file)); ext {
	case ".ts", ".mts", ".cts":
		return "source" + ext
	}
	return ""
}

// resolveExecutionInput mirrors the CLI's inline/@file/stdin input shapes but
// keeps customer file reads behind the symlink-safe openCustomerFile boundary.
// A run can contain attacker-controlled input, so silently following a local
// symlink here would turn a submission into an unintended file exfiltration.
func resolveExecutionInput(s string) ([]byte, error) {
	if s == "" {
		return nil, nil
	}
	if s[0] == '@' {
		f, err := openCustomerFile(s[1:])
		if err != nil {
			return nil, fmt.Errorf("read input file %q: %w", s[1:], err)
		}
		defer func() { _ = f.Close() }()
		return io.ReadAll(io.LimitReader(f, int64(api.ExecutionSealedPayloadMaxBytes)+1))
	}
	if s == "-" {
		return io.ReadAll(osStdin)
	}
	return []byte(s), nil
}

func renderExecutionTerminal(resp api.ExecutionResponse) int {
	code := renderExecutionTerminalSummary(resp)
	if resp.Stdout != "" {
		_, _ = fmt.Fprint(osStdout, resp.Stdout)
	}
	if resp.Stderr != "" {
		_, _ = fmt.Fprint(osStderr, resp.Stderr)
	}
	return code
}

func renderExecutionTerminalSummary(resp api.ExecutionResponse) int {
	if resp.ContractFailed() {
		PrintFail(osStdout, "Run %s executed successfully but its result does not match result_schema.", resp.ID)
	} else if resp.Status == api.ExecutionStatusSucceeded {
		PrintOK(osStdout, "Run %s succeeded.", resp.ID)
		for _, artifact := range resp.Artifacts {
			_, _ = fmt.Fprintf(osStdout, "Artifact %s (%d bytes, %s)\n", artifact.Name, artifact.SizeBytes, artifact.SHA256)
		}
	} else {
		PrintFail(osStdout, "Run %s finished with status=%s.", resp.ID, resp.Status)
	}
	if resp.Result != nil {
		_, _ = fmt.Fprintln(osStdout, string(resp.Result))
	}
	if resp.Status != api.ExecutionStatusSucceeded || resp.ContractFailed() {
		return 1
	}
	return 0
}

func readExecutionSchema(path string) (json.RawMessage, error) {
	if path == "" {
		return nil, nil
	}
	f, err := openCustomerFile(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	body, err := io.ReadAll(io.LimitReader(f, api.ExecutionContractSchemaMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > api.ExecutionContractSchemaMaxBytes || !json.Valid(body) {
		return nil, errors.New("schema must be valid JSON and at most 64 KiB")
	}
	return body, nil
}
