// Package sched — engine surface for jobs (issue #1184 Workstream A / ADR-099).
//
// Engine.WakeJob / CancelJob / RetryJob / HandleJobExit + the
// dispatchJobsTick loop are the load-bearing pieces M5 ships. They
// are intentionally thin: the heavy state work lives in the
// pkg/state JobStore (M3), the lease primitive lives in lease.go
// (M4), and the vmmd/guest-init plumbing lives in pkg/fcvm + guest/
// init (M7/M8). M5 wires the engine to all four surfaces.
//
// Why this file lives next to engine.go instead of inside it:
// engine.go is 5500+ lines and already does ten things. Pulling
// the job surface out keeps the diff small, the reviewable surface
// focused, and the cross-PR slot gate clean (ADR-134 will refactor
// the lease half later without touching the WakeJob wiring).

package sched

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ci"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/financial"
	"github.com/onebox-faas/faas/pkg/jobresult"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// JobWakeResult is the engine-level outcome of WakeJob. Distinct
// from WakeResult (app wakes) because the job lifecycle has no
// "fast-path Phase 1" and the deploymentID is implicit (the job's
// image_ref carries the deployment).
type JobWakeResult struct {
	InstanceID string
	NodeID     string
	RunID      string
	TaskIndex  int
	LeaseToken LeaseToken
	Method     string // "cold_boot" — jobs never restore (no snapshot reuse path)
}

// Engine job-surface methods. Each method takes a pointer receiver
// and a ctx; the ctx carries the per-account rate-limit token (M5's
// JobDispatch bucket, distinct from wakeBuckets so jobs can't starve
// app wakes) and the scope (set by WithScope for free).

// WakeJob admits one job task for execution. Resolves the (runID,
// taskIndex) tuple, atomically creates and claims its instance, then issues
// the vmmd cold-boot RPC (M7). A boot failure after the claim consumes a
// bounded retry with backoff, or settles the task with a durable
// infrastructure error when its retry budget is exhausted.
//
// Idempotency: a duplicate WakeJob call for the same (runID,
// taskIndex) returns ErrJobTaskAlreadyClaimed. The first call wins;
// the second is a no-op success on the assumption that the caller
// is the dispatcher retrying after a timeout.
//
// Why cold-boot-only: ADR-005 + job-snapshot reuse don't compose.
// A snapshot is a specific image + state; jobs are arbitrary
// (image_ref, command, env) and the platform has no snapshot
// template cache for them. The 350ms cold-boot budget is the same
// as app cold-boot; the wake latency is what customers pay.
func (e *Engine) WakeJob(ctx context.Context, accountID, runID string, taskIndex int) (JobWakeResult, error) {
	for range api.NodeAdmissionPlacementAttempts {
		result, err := e.wakeJobOnce(ctx, accountID, runID, taskIndex)
		if !errors.Is(err, state.ErrNodeAdmissionStale) {
			return result, err
		}
		ctx = context.WithValue(ctx, freshNodePlacementKey{}, true)
	}
	return JobWakeResult{}, api.ErrCapacity("The node fleet changed during job placement; retry dispatch")
}

func (e *Engine) wakeJobOnce(ctx context.Context, accountID, runID string, taskIndex int) (JobWakeResult, error) {
	if accountID == "" || runID == "" {
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob: empty accountID/runID")
	}
	// 1. Resolve the parent job + run. The dispatch tick already
	// claimed the task (JobTaskClaimBatch returned this row), so the
	// task is status='queued' from our perspective; the MarkClaimed
	// call below flips it to 'claimed' under the lease token.
	run, err := e.store.JobRunGetByID(ctx, runID)
	if err != nil {
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob resolve run: %w", err)
	}
	if run.AccountID != accountID {
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob account mismatch: %s != %s", accountID, run.AccountID)
	}
	if run.ExecutionClass == "flexible" {
		now := time.Now().UTC()
		if run.EligibleAt == nil || run.LatestStartAt == nil || now.Before(*run.EligibleAt) || !now.Before(*run.LatestStartAt) {
			return JobWakeResult{}, ErrJobRunNotEligible
		}
	}
	task, err := e.store.JobTaskGet(ctx, runID, taskIndex)
	if err != nil {
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob resolve task: %w", err)
	}
	if task.Status != "queued" {
		return JobWakeResult{}, ErrJobTaskAlreadyClaimed
	}
	ciOwned, ciDeadline, err := e.ciJobPreflight(ctx, run, taskIndex)
	if err != nil {
		return JobWakeResult{}, err
	}
	if task.NextAttemptAt != nil && task.NextAttemptAt.After(time.Now()) {
		return JobWakeResult{}, ErrJobRetryBackoff
	}
	job, err := e.store.JobGetByID(ctx, run.JobID)
	if err != nil {
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob resolve job: %w", err)
	}
	if job.Status != "active" {
		// Paused / deleted jobs cannot dispatch. Mark the task
		// cancelled so the run aggregate can settle.
		_ = e.store.JobTaskCancel(ctx, runID, taskIndex)
		return JobWakeResult{}, ErrJobNotActive
	}
	operationOwned := false
	if adapter, ok := e.store.(state.JobOperationStore); ok {
		op, owned, err := adapter.OperationForJobRun(ctx, runID)
		if err != nil {
			return JobWakeResult{}, err
		}
		operationOwned = owned
		if owned && (op.JobRunID != runID || op.CancellationRequested) {
			return JobWakeResult{}, state.ErrOperationStaleAttempt
		}
	}
	if ciOwned && operationOwned {
		return JobWakeResult{}, ci.ErrRuntimeAuthority
	}
	imageKey := job.ImageStorageKey
	if run.ImageRefSnapshot != "" {
		imageKey = run.ImageStorageKeySnapshot
	}
	if (!operationOwned && job.ImageMaterializationStatus != "ready") || imageKey == "" {
		// The dispatch query normally filters these tasks before WakeJob is
		// called. Keep the guard here as defense in depth for direct callers
		// and stale queue snapshots; no VM or admission slot is created.
		return JobWakeResult{}, ErrJobImageNotReady
	}
	if !operationOwned && run.ImageStorageKeySnapshot != "" && job.ImageStorageKey != run.ImageStorageKeySnapshot {
		return JobWakeResult{}, ErrJobImageNotReady
	}

	// 2. Admit. Per-account concurrency was already gated at the
	// dispatch tick (so we don't burn a ledger slot on a request
	// the quota will refuse); here we only enforce per-node RAM +
	// vCPU ceilings via the ledger. The per-plan RAM cap is
	// re-checked defensively — a job created on Hobby and re-edited
	// to a Pro plan via PATCH /v1/jobs/{name} cannot exceed the
	// Hobby ceiling until the next run is created. Plan is read
	// from the account row, NOT hardcoded to Hobby — Pro/Scale
	// customers were silently clamped to Hobby RAM + concurrency
	// ceilings on the dispatch path (CR-4 / code-review #4).
	account, err := e.store.AccountByID(ctx, accountID)
	if err != nil {
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob resolve account: %w", err)
	}
	if !account.Active() {
		return JobWakeResult{}, errors.Join(ErrPermanentWake, account.InactiveProblem())
	}
	if compute, ok := e.store.(state.FinancialComputeStore); ok {
		if err := compute.PrepareFinancialJobCompute(ctx, accountID, job.ID); err != nil {
			return JobWakeResult{}, err
		}
	}
	plan := account.Plan
	if operationOwned && !plan.JobsAllowed() {
		return JobWakeResult{}, state.ErrConflict
	}
	if plan == api.PlanFree {
		// Free plans return 404 at apid; if a row sneaks through
		// (corrupted state) we still treat it as a Hobby-equivalent
		// floor so the WakeJob doesn't propagate a zero-quota plan
		// into the ledger.
		plan = api.PlanHobby
	}
	planIdx := plan.PlanIndex()
	ramMB := job.RAMMB
	if run.RAMMBSnapshot != nil {
		ramMB = *run.RAMMBSnapshot
	}
	if operationOwned && (ramMB > api.JobRAMMB[planIdx] || run.TaskTimeoutS == nil || *run.TaskTimeoutS > api.JobTaskTimeoutSec[planIdx]) {
		return JobWakeResult{}, state.ErrConflict
	}
	if ramMB > api.JobRAMMB[planIdx] {
		ramMB = api.JobRAMMB[planIdx]
	}
	instanceID := uuid.NewString()
	req := Request{
		Instance:      instanceID,
		AppID:         "", // jobs have no appID
		Plan:          plan,
		RAMMB:         ramMB,
		VCPU:          1, // jobs are single-vCPU today (M5); future SxS uses more
		CPUMillicores: api.DefaultAppCPUMillicores,
		Kind:          KindJob,
		Flexible:      run.ExecutionClass == "flexible",
	}
	volumes, err := e.claimJobRunVolumes(ctx, runID)
	if err != nil {
		e.settleRefusedJob(ctx, runID, taskIndex, err)
		return JobWakeResult{}, err
	}
	// Jobs submitted to the control-plane fleet scheduler have no app row
	// whose owner can drive routing. Select an admitting compute node through
	// the same capacity-aware chooser as ordinary cold boots. A node-local
	// schedd still pins the chooser to ownerNodeID in choosePlacementLocked.
	placement, err := e.placeJob(ctx, req, runID, accountID, volumes)
	if err != nil {
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob placement: %w", err)
	}
	nodeID := placement.NodeID
	req.NodeID = nodeID
	req.NodeCeilingMB = placement.CeilingMB
	req.VCPUBudget = placement.VCPUBudget
	req.CPUBudgetMillicores = placement.CPUBudgetMillicores
	if err := e.ledger.Admit(req); err != nil {
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob admit: %w", err)
	}

	// Resolve the effective per-run timeout before minting the lease. The run
	// override must govern both guest enforcement and lease expiry.
	taskTimeoutSec := job.TaskTimeoutS
	if run.TaskTimeoutS != nil {
		taskTimeoutSec = *run.TaskTimeoutS
	}
	if taskTimeoutSec <= 0 {
		taskTimeoutSec = 300
	}
	if ciOwned {
		remaining := int(time.Until(ciDeadline).Seconds())
		if remaining < 1 {
			e.ledger.Release(instanceID)
			return JobWakeResult{}, ci.ErrRuntimeAuthority
		}
		taskTimeoutSec = min(taskTimeoutSec, remaining)
	}

	// 3. Mint lease + claim. Lease TTL = task_timeout_s + 90s grace
	// (mirrors the §6.1 cold-boot + cleanup envelope for app
	// wakes). For Free-plan jobs the task_timeout_s is 0 — we
	// default to 5 minutes (300s) so a misconfigured job doesn't
	// pin a tenant-RAM slot forever.
	ttl := time.Duration(taskTimeoutSec) * time.Second
	ttl += time.Duration(api.OperationJobDispatchGraceSeconds) * time.Second
	leaseExpires := time.Now().Add(ttl)
	if e.jobLeaser == nil {
		// Keep the compatibility path fail-closed if a test or degraded
		// deployment intentionally omits the production leaser. Returning
		// the sentinel lets dispatchJobsTick classify the run as failed →
		// retryable; callers see CodeJobLeaserUnavailable rather than a
		// nil-deref panic.
		e.ledger.Release(instanceID)
		return JobWakeResult{}, ErrJobLeaserNil
	}
	tok, err := e.jobLeaser.Acquire(ctx, formatLeaseKeyForJob(runID, taskIndex), LeasePolicy{TTL: ttl}, e.ownerNodeID)
	if err != nil {
		e.ledger.Release(instanceID)
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob lease: %w", err)
	}
	// 4. Create the instance and attach it to the task in one store transaction.
	//    PostgreSQL's job_tasks_instance_id_fkey is immediate, so the insert must
	//    happen first inside the transaction. If another dispatcher won the task,
	//    the store rolls the insert back and no unbound billable row can escape.
	//
	//    CR-H / code-review #2 round-8:
	//    the previous shape deferred this to M7 — but without an
	//    instances row, SampleJobsAndRoll finds 0 kind='job_task'
	//    rows (meter customer never billed) and JobConcurrentByAccount
	//    returns 0 (Hobby quota of 3 is never enforced; a Hobby
	//    customer can run 100 concurrent tasks). CreateJobInstance
	//    writes the job-specific shape: app_id and deployment_id are
	//    NULL, job_id identifies the definition, and the pre-admitted
	//    instance ID is persisted before the vmmd boot RPC. mode='job'
	//    is observability for the dashboard (the bill path keys on kind).
	//
	//    On any create-instance failure, release the lease + ledger slot. The
	//    task has not been claimed yet, so it remains queued for the next tick.
	if _, err := e.store.CreateAndClaimJobInstance(e.nodePlacementContext(ctx, placement, req), instanceID, job.ID, runID, taskIndex, string(state.StateColdBooting), ramMB, nodeID, instanceID, string(tok), leaseExpires, e.ownerNodeID); err != nil {
		e.rollbackUnclaimedJobAdmission(ctx, instanceID, tok, "")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob create and claim instance: %w", err)
	}
	var ciProof ci.RuntimeProof
	if ciOwned {
		ciProof, err = e.ciJobProof(ctx, runID, instanceID, tok)
		if err != nil {
			e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0, "ci_runtime_refused", "CI runtime authorization was refused")
			return JobWakeResult{}, err
		}
	}

	operationEnv := map[string]string{}
	if adapter, ok := e.store.(state.JobOperationStore); ok {
		operationEnv, err = adapter.OperationJobDispatchEnv(ctx, runID, instanceID, string(tok))
		if err != nil {
			e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0, "job_operation_context_invalid", "operation execution context unavailable")
			return JobWakeResult{}, err
		}
	}
	// 5. vmmd RPC. The engine validates that vmmd acknowledges the same
	// instance and node selected during admission; a mismatched response is
	// treated as a failed boot and all host-side resources are released.
	if e.jobVmmClient == nil {
		// No vmmd wired — treat as test path. The instance row
		// has already been written (step 4), so the test path
		// exercises the full CreateJobInstance contract.
		return JobWakeResult{
			InstanceID: instanceID,
			NodeID:     nodeID,
			RunID:      runID,
			TaskIndex:  taskIndex,
			LeaseToken: tok,
			Method:     "cold_boot",
		}, nil
	}

	// M7: real cold-boot. Keep the job and run overrides together so the
	// vmmd request cannot silently omit a per-run environment or timeout.
	jobEnv, runEnv := job.EnvOverrides, run.EnvOverrides
	if len(run.EffectiveEnvSnapshot) > 0 {
		jobEnv, runEnv = run.EffectiveEnvSnapshot, nil
	}
	env, err := mergeJobEnvOverrides(jobEnv, runEnv)
	if err != nil {
		e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0, "job_env_invalid", "job environment overrides are invalid; update the job or run")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob decode env overrides: %w", err)
	}
	scrubCIJobEnv(env)
	if ciOwned {
		env["GREGALE_CI_RUNTIME_URL"] = e.ciJobs.origin
		env["GREGALE_CI_INSTANCE_ID"] = instanceID
		env["GREGALE_CI_CAPABILITY"] = ciProof.Capability
	}
	// These values identify the actual task and attempt, so customer-supplied
	// job/run environment entries must never be able to replace them.
	for key := range env {
		if strings.HasPrefix(key, "GREGALE_CUSTOMER_OPERATION_") {
			delete(env, key)
		}
	}
	for key, value := range operationEnv {
		env[key] = value
	}
	if len(operationEnv) > 0 {
		env["GREGALE_CUSTOMER_OPERATION_JOB_INSTANCE_ID"] = instanceID
	}
	partitionIndex, partitionCount := e.jobPartition(ctx, run, task)
	env["GREGALE_RUN_ID"] = run.ID
	env["GREGALE_TASK_INDEX"] = strconv.Itoa(partitionIndex)
	env["GREGALE_TASK_ATTEMPT"] = strconv.Itoa(task.Attempt)
	env["GREGALE_TASK_COUNT"] = strconv.Itoa(partitionCount)
	env["GREGALE_PARTITION_INDEX"] = strconv.Itoa(partitionIndex)
	env["GREGALE_PARTITION_COUNT"] = strconv.Itoa(partitionCount)
	env["GREGALE_OUTPUT_MANIFEST_PATH"] = jobresult.GuestPath
	if task.InputID != "" {
		env["GREGALE_INPUT_ID"] = task.InputID
		env["GREGALE_INPUT_REF"] = task.InputRef
	}
	prefixEnv, err := e.jobPrefixDispatchEnv(ctx, run.ID, taskIndex, instanceID, string(tok))
	if err != nil {
		// A transient lookup failure spends one attempt of the job's retry
		// budget, not the task: prefix runs cannot be replayed.
		e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, effectiveJobRetryMax(job, run), "job_prefix_context_unavailable",
			"the prefix run's task context was unavailable; the task is retried while it has retries left")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob prefix env: %w", err)
	}
	for key, value := range prefixEnv {
		env[key] = value
	}
	startHeld := false
	var sealedEnv []fcvm.SealedEnvEntry
	var runtimeInputs *state.RuntimeConfigInputs
	var runtimeInputsAppID string
	var startGateReleaser interface {
		ReleaseJobStart(context.Context, JobStartSpec) error
	}
	intentReader, canReadWorkloadIntent := e.store.(interface {
		EnvironmentWorkloadIntentByJob(context.Context, string, string) (state.EnvironmentWorkloadIntent, error)
	})
	if !canReadWorkloadIntent {
		if job.Kind == "recurring" {
			e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt,
				effectiveJobRetryMax(job, run), "job_gitops_intent_reader_unavailable",
				"managed job runtime intent could not be verified; retry after the scheduler is updated")
			return JobWakeResult{}, fmt.Errorf("sched: WakeJob requires workload intent lookup for recurring jobs")
		}
	} else {
		intent, intentErr := intentReader.EnvironmentWorkloadIntentByJob(ctx, accountID, job.ID)
		if intentErr != nil && !errors.Is(intentErr, state.ErrNotFound) {
			e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt,
				effectiveJobRetryMax(job, run), "job_gitops_intent_lookup_failed",
				"managed job runtime intent could not be verified; retry the run")
			return JobWakeResult{}, fmt.Errorf("sched: WakeJob workload intent: %w", intentErr)
		}
		if errors.Is(intentErr, state.ErrNotFound) && strings.HasPrefix(job.ImageRef, "gregale-source://") {
			e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0,
				"job_gitops_source_binding_missing", "source Job no longer has a reviewed workload binding")
			return JobWakeResult{}, state.ErrConflict
		}
		var prefixRun bool
		if intentErr == nil {
			var prefixErr error
			if prefixRun, prefixErr = e.environmentGitOpsPrefixRun(ctx, job, run, intent); prefixErr != nil {
				e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt,
					effectiveJobRetryMax(job, run), "job_gitops_intent_lookup_failed",
					"managed job runtime intent could not be verified; retry the run")
				return JobWakeResult{}, fmt.Errorf("sched: WakeJob prefix run: %w", prefixErr)
			}
		}
		if intentErr == nil {
			if !environmentGitOpsJobBindingIntentMatches(job, run, accountID, intent, prefixRun) ||
				e.validateEnvironmentGitOpsSourceJob(ctx, job, run, intent) != nil {
				e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt,
					effectiveJobRetryMax(job, run), "job_gitops_binding_contract_mismatch",
					"managed job service bindings no longer match the reviewed workload; reconcile the environment")
				return JobWakeResult{}, fmt.Errorf("sched: WakeJob managed service binding contract mismatch")
			}
			inputs, sealedDelivery, inputErr := e.prepareEnvironmentGitOpsJobRuntimeInputs(ctx, accountID, intent)
			if inputErr != nil {
				e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt,
					effectiveJobRetryMax(job, run), "job_gitops_runtime_inputs_invalid",
					"managed Job configuration or secret references no longer match the reviewed workload")
				return JobWakeResult{}, fmt.Errorf("sched: WakeJob managed runtime inputs: %w", inputErr)
			}
			runtimeInputs, runtimeInputsAppID = &inputs, intent.AppID
			// App secret delivery receipts require an app deployment instance.
			// Job task instances have neither, so do not claim an app delivery.
			sealedEnv = sealedDelivery.Entries
			var canRelease bool
			startGateReleaser, canRelease = e.jobVmmClient.(interface {
				ReleaseJobStart(context.Context, JobStartSpec) error
			})
			if !canRelease {
				e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt,
					effectiveJobRetryMax(job, run), "job_vmm_start_gate_unavailable",
					"managed Job configuration cannot be verified without a held-start gate")
				return JobWakeResult{}, fmt.Errorf("sched: WakeJob managed job requires start-gate release capability")
			}
			startHeld = true
			if len(intent.ServiceBindings) != 0 {
				var bindErr error
				env, bindErr = appendEnvironmentGitOpsJobServiceBindings(env, intent)
				if bindErr != nil {
					e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt,
						effectiveJobRetryMax(job, run), "job_gitops_binding_injection_failed",
						"managed job service bindings conflict with its environment; reconcile the environment")
					return JobWakeResult{}, fmt.Errorf("sched: WakeJob inject managed service bindings: %w", bindErr)
				}
			}
		}
	}
	if strings.HasPrefix(job.ImageRef, "gregale-source://") && !startHeld {
		e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0,
			"job_gitops_source_binding_unavailable", "source Job requires a verified workload binding and held-start gate")
		return JobWakeResult{}, state.ErrConflict
	}
	command := run.Command
	if command == nil { // existing runs created before command snapshots
		command = job.Command
	}
	// An image run takes the image's USER, WORKDIR and ENV, as Docker does
	// (ADR-1790); other jobs keep the guest default.
	imageProcess := job.Kind == state.JobKindImageRun
	if len(command) == 0 || command[0] == "" {
		// A job created without a command runs the image's own ENTRYPOINT
		// and CMD, as the image runs elsewhere: with its USER, WORKDIR and ENV.
		command = api.ResolveImageRunCommand(job.ImageEntrypoint, job.ImageCmd, nil, nil)
		if len(command) == 0 || command[0] == "" {
			e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0,
				"job_command_required", "the job has no command and its image has no ENTRYPOINT or CMD; set one with gregale job update --command")
			return JobWakeResult{}, fmt.Errorf("sched: WakeJob %s: no command and none in the image", job.ID)
		}
		imageProcess = true
	}
	interactive, err := e.jobRunAttach(ctx, runID)
	if ciOwned {
		if runtimeInputs != nil || len(sealedEnv) != 0 || len(operationEnv) != 0 {
			err = ci.ErrRuntimeAuthority
		}
		startHeld = true
		startGateReleaser, _ = e.jobVmmClient.(interface {
			ReleaseJobStart(context.Context, JobStartSpec) error
		})
	}
	if err == nil && interactive != nil && startHeld {
		err = errors.New("an interactive run cannot be start-held")
	}
	if err != nil {
		e.rollbackUnbootedJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0,
			"job_interactive_session_unavailable", "the interactive session could not be prepared; start a new run")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob interactive session: %w", err)
	}
	out, err := e.jobVmmClient.JobColdBoot(ctx, JobVmmSpec{
		JobID:      job.ID,
		AccountID:  accountID,
		RunID:      runID,
		TaskIndex:  taskIndex,
		InstanceID: instanceID,
		// vmmd's ImageRef field is a StorageBackend key at this boundary;
		// the customer-facing OCI source remains in jobs.image_ref.
		ImageRef:         imageKey,
		Command:          append([]string(nil), command...),
		Env:              env,
		RAMMB:            ramMB,
		TaskTimeoutSec:   taskTimeoutSec,
		StartHeld:        startHeld,
		SealedEnvEntries: sealedEnv,
		SecretsAppID:     runtimeInputsAppID,
		LeaseToken:       string(tok),
		NodeID:           nodeID,
		Plan:             plan,
		KernelKey:        KernelKey(e.fcVer),
		BaseKey:          BaseKey(""),
		VcpuCount:        1,
		Interactive:      interactive,
		ImageProcess:     imageProcess,
		ProcessUser:      run.ProcessUser,
		ProcessWorkdir:   run.ProcessWorkdir,
		Volumes:          volumes,
	})
	if err != nil {
		if financialJobBudgetDenied(err) || financialJobAuthorityUnavailable(err) {
			reason := financial.ErrComputeBudget
			if financialJobAuthorityUnavailable(err) {
				reason = financial.ErrComputeUnavailable
			}
			deferErr := e.deferFinancialJobClaim(ctx, runID, taskIndex, instanceID, nodeID, tok)
			return JobWakeResult{}, errors.Join(reason, deferErr)
		}
		if len(volumes) > 0 && nodeVolumeDiskFull(err) {
			deferErr := e.deferFullNodeJob(ctx, runID, taskIndex, instanceID, nodeID, tok)
			if deferErr == nil {
				return JobWakeResult{}, fmt.Errorf("%w: node %s: %w", errJobVolumesNotPlaced, nodeID, err)
			}
			e.log.Warn("sched: a job's full node costs it an attempt", "run", runID, "task", taskIndex, "err", deferErr)
		}
		e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, effectiveJobRetryMax(job, run), "job_vmm_cold_boot_failed", "job VM failed to boot before execution; verify the image artifact exists and is readable")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob vmmd cold boot: %w", err)
	}
	if out.InstanceID != instanceID {
		e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0, "job_vmm_instance_mismatch", "vmmd returned a mismatched job instance; contact support")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob vmmd returned instance %q, want %q", out.InstanceID, instanceID)
	}
	if out.NodeID == "" {
		out.NodeID = nodeID
	}
	if out.StartHeld != startHeld {
		e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0,
			"job_vmm_start_gate_mismatch", "job VM did not honor the reviewed service-binding start gate; retry the run")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob vmmd held-start mismatch: requested=%t returned=%t", startHeld, out.StartHeld)
	}
	if out.ImageProcess != imageProcess {
		// A vmmd that predates ADR-1790 runs the command without the image's
		// USER, WORKDIR and ENV, and ignores -u/-w.
		e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0,
			"job_vmm_image_process_unsupported", "this node cannot run image runs with the image's user and environment yet; start the run again after the platform update")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob vmmd image-process mismatch: requested=%t returned=%t", imageProcess, out.ImageProcess)
	}
	if out.Interactive != (interactive != nil) {
		// A vmmd that predates ADR-1330 boots the command without stdin.
		e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0,
			"job_vmm_interactive_unsupported", "this node cannot run interactive sessions yet; start the run again after the platform update")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob vmmd interactive mismatch: requested=%t returned=%t", interactive != nil, out.Interactive)
	}
	if nodeID != "" && out.NodeID != nodeID {
		e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0, "job_vmm_node_mismatch", "vmmd returned a mismatched job node; contact support")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob vmmd returned node %q, want %q", out.NodeID, nodeID)
	}
	if out.Netns == "" || out.GuestUID <= 0 {
		e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0, "job_vmm_runtime_identity_missing", "job VM did not return its runtime network identity; retry the run")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob vmmd omitted job runtime identity")
	}
	hostIP, err := netip.ParseAddr(strings.TrimSpace(out.HostIP))
	if err != nil || !hostIP.Is4() || hostIP.String() != strings.TrimSpace(out.HostIP) {
		e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0, "job_vmm_runtime_identity_invalid", "job VM returned an invalid runtime network identity; retry the run")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob vmmd returned invalid host IP %q", out.HostIP)
	}
	if strings.HasPrefix(job.ImageRef, "gregale-source://") {
		if err := e.recheckEnvironmentGitOpsSourceJob(ctx, job, run); err != nil {
			// A changed binding, artifact or release is final for this run. A
			// store read failure is not evidence of staleness; keep the run's
			// retry budget so the next attempt revalidates before booting.
			retryMax, reason, message := 0, "job_gitops_source_artifact_stale", "source Job artifact or release changed during boot"
			if !errors.Is(err, state.ErrConflict) && !errors.Is(err, state.ErrNotFound) {
				retryMax, reason, message = effectiveJobRetryMax(job, run), "job_gitops_source_recheck_unavailable", "source Job artifact could not be rechecked during boot; retry the run"
			}
			e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, retryMax, reason, message)
			return JobWakeResult{}, err
		}
	}
	if runtimeInputs != nil {
		receipts, ok := e.store.(interface {
			RuntimeConfigInputsFresh(context.Context, string, state.RuntimeConfigInputs) (bool, error)
		})
		fresh, freshnessErr := false, error(nil)
		if ok {
			fresh, freshnessErr = receipts.RuntimeConfigInputsFresh(ctx, runtimeInputsAppID, *runtimeInputs)
		}
		if !ok || freshnessErr != nil || !fresh {
			e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0,
				"job_gitops_runtime_inputs_stale", "managed Job configuration changed during boot; retry the run")
			if freshnessErr != nil {
				return JobWakeResult{}, fmt.Errorf("sched: WakeJob verify managed runtime inputs: %w", freshnessErr)
			}
			return JobWakeResult{}, fmt.Errorf("sched: WakeJob managed runtime inputs changed during boot")
		}
	}
	published, err := e.store.PublishInstanceRuntime(ctx, instanceID, string(state.StateColdBooting),
		out.Netns, hostIP.String(), out.GuestUID)
	if err != nil {
		e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0, "job_vmm_runtime_identity_persist_failed", "job VM runtime identity could not be recorded; retry the run")
		return JobWakeResult{}, fmt.Errorf("sched: WakeJob publish runtime identity: %w", err)
	}
	e.recordCommittedInstanceTransition(ctx, published, state.StateColdBooting, state.StateRunning,
		"", "job_boot_completed", "job_vmmd_boot_completed")
	if startHeld {
		if ciOwned {
			if err := e.ciJobStartAllowed(ctx, ciProof); err != nil {
				e.rollbackJobAdmission(ctx, runID, taskIndex, instanceID, tok, task.Attempt, 0,
					"ci_start_revoked", "CI authorization changed before command start")
				return JobWakeResult{}, err
			}
		}
		releaseCtx, releaseCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err := startGateReleaser.ReleaseJobStart(releaseCtx, JobStartSpec{NodeID: out.NodeID, InstanceID: instanceID})
		releaseCancel()
		if err != nil {
			// The release may have reached the guest even if its ACK was lost.
			// Keep the attempt claimed and wait for its receipt; the guest's
			// bounded hold timeout reports infrastructure failure if it stayed shut.
			e.log.Error("sched: managed job start-gate release failed", "run", runID,
				"task", taskIndex, "instance", instanceID, "err", err)
		}
	}
	exitDeadline := fcvm.EffectiveDestroyWait(taskTimeoutSec)
	if startHeld {
		exitDeadline += fcvm.JobStartGateTimeout
	}
	if interactive != nil {
		exitDeadline += time.Duration(interactive.AttachTimeoutSec) * time.Second
	}
	e.startJobExitWatch(ctx, JobExitSpec{
		AccountID: accountID, RunID: runID, TaskIndex: taskIndex,
		InstanceID: instanceID, NodeID: out.NodeID, LeaseToken: string(tok),
		Deadline: exitDeadline,
	})
	return JobWakeResult{
		InstanceID: instanceID,
		NodeID:     out.NodeID,
		RunID:      runID,
		TaskIndex:  taskIndex,
		LeaseToken: tok,
		Method:     "cold_boot",
	}, nil
}

// prepareEnvironmentGitOpsJobRuntimeInputs resolves only the exact scoped
// variables and secret references captured by a managed Job's environment.
// Empty secret intent is explicit: it never falls back to the legacy
// all-secrets deployment behavior.
func (e *Engine) prepareEnvironmentGitOpsJobRuntimeInputs(ctx context.Context, accountID string, intent state.EnvironmentWorkloadIntent) (state.RuntimeConfigInputs, sealedEnvDelivery, error) {
	environments, ok := e.store.(interface {
		ProjectEnvironmentByID(context.Context, string) (state.ProjectEnvironment, error)
	})
	if !ok {
		return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, fmt.Errorf("project environment lookup is unavailable")
	}
	environment, err := environments.ProjectEnvironmentByID(ctx, intent.EnvironmentID)
	if err != nil {
		return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, fmt.Errorf("load managed job environment: %w", err)
	}
	if environment.AccountID != accountID || environment.ID != intent.EnvironmentID || api.ValidateScope(environment.Slug) != nil {
		return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, state.ErrConflict
	}
	boundary, stamped, err := state.RuntimeConfigChangedAtForScope(ctx, e.store, intent.AppID, environment.Slug)
	if err != nil {
		return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, fmt.Errorf("load managed job runtime boundary: %w", err)
	}
	if !stamped {
		boundary = time.Unix(0, 0).UTC()
	}
	rows, err := e.store.ListAppEnvInScope(ctx, accountID, intent.AppID, environment.Slug)
	if err != nil {
		return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, fmt.Errorf("load managed job variables: %w", err)
	}
	inputs := state.RuntimeConfigInputs{Scope: environment.Slug, Boundary: boundary,
		Variables: map[string]string{}, SecretVersions: map[string]int64{}}
	for _, row := range rows {
		if row.AccountID != accountID || row.AppID != intent.AppID || row.Scope != environment.Slug ||
			api.ValidateEnvKey(row.Key) != nil {
			return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, state.ErrConflict
		}
		if _, duplicate := inputs.Variables[row.Key]; duplicate {
			return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, state.ErrConflict
		}
		inputs.Variables[row.Key] = row.Value
		if row.UpdatedAt.After(inputs.Boundary) {
			inputs.Boundary = row.UpdatedAt
		}
	}
	if !maps.Equal(inputs.Variables, intent.Variables) {
		return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, fmt.Errorf("managed job variables do not match the scoped runtime environment")
	}
	secretReferences, ok := e.store.(state.AppEnvironmentSecretReferenceReader)
	if !ok {
		return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, fmt.Errorf("scoped secret reference lookup is unavailable")
	}
	refs, err := secretReferences.AppEnvironmentSecretReferences(ctx, accountID, intent.AppID, environment.Slug)
	if err != nil {
		return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, fmt.Errorf("load managed job secret references: %w", err)
	}
	delivery, err := e.resolveSealedEnvDeliveryForRoleWithEmptyAll(ctx, accountID, intent.AppID,
		environment.Slug, refs, false, false, false)
	if err != nil {
		return state.RuntimeConfigInputs{}, sealedEnvDelivery{}, fmt.Errorf("resolve managed job secret references: %w", err)
	}
	inputs.SecretRefs = maps.Clone(delivery.References)
	addRuntimeSecretVersions(&inputs, delivery.Candidates, false)
	return inputs, delivery, nil
}

// rollbackJobAdmission makes every post-claim failure reversible. The
// dispatcher may call WakeJob with a short-lived tick context, so cleanup is
// detached and bounded; otherwise a cancelled request can leak the lease and
// ledger reservation until the reaper notices it.
func (e *Engine) rollbackJobAdmission(ctx context.Context, runID string, taskIndex int, instanceID string, tok LeaseToken, attempt, retryMax int, reason, errorMessage string) {
	e.rollbackJobAdmissionAfter(ctx, true, runID, taskIndex, instanceID, tok, attempt, retryMax, reason, errorMessage)
}

// rollbackUnbootedJobAdmission is for failures before the vmmd boot RPC: no VM
// can exist, so there is nothing to destroy before releasing the claim.
func (e *Engine) rollbackUnbootedJobAdmission(ctx context.Context, runID string, taskIndex int, instanceID string, tok LeaseToken, attempt, retryMax int, reason, errorMessage string) {
	e.rollbackJobAdmissionAfter(ctx, false, runID, taskIndex, instanceID, tok, attempt, retryMax, reason, errorMessage)
}

func (e *Engine) rollbackJobAdmissionAfter(ctx context.Context, bootRequested bool, runID string, taskIndex int, instanceID string, tok LeaseToken, attempt, retryMax int, reason, errorMessage string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if e.ciJobs != nil && e.ciJobs.store != nil {
		owned, err := e.ciJobs.store.JobsRetryBlocked(cleanupCtx, runID)
		if err != nil {
			e.log.Warn("sched: job rollback ownership unavailable", "run", runID)
			return
		}
		if owned {
			e.rollbackCIJobAdmission(ctx, runID, taskIndex, instanceID, tok, errorMessage)
			return
		}
	}
	if bootRequested && e.vmm != nil {
		ins, err := e.store.InstanceByID(cleanupCtx, instanceID)
		if err != nil {
			e.log.Warn("sched: job boot cleanup still pending; instance lookup failed", "instance", instanceID, "err", err)
			return // the node is unknown, so a late boot cannot be excluded
		}
		if err := e.vmm.Destroy(cleanupCtx, e.nodeForRoute(ins.NodeID), instanceID); err != nil {
			e.log.Warn("sched: job boot cleanup still pending", "instance", instanceID, "err", err)
			return // retain task, RAM and funding while a late boot may exist
		}
		e.abandonJobVolume(cleanupCtx, runID, ins.NodeID, instanceID)
	}
	if retryMax < 0 {
		retryMax = 0
	}
	// The schema bounds task.attempt to 11 (initial execution plus the
	// Scale-plan maximum of 10 retries). Fail safely if a stale or corrupt
	// job/run row advertises a larger budget.
	if retryMax > api.JobMaxRetries[api.PlanScale.PlanIndex()] {
		retryMax = api.JobMaxRetries[api.PlanScale.PlanIndex()]
	}
	next := time.Now().UTC().Add(jobRetryDelay(attempt))
	retried, failErr := e.store.JobTaskFailBoot(cleanupCtx, runID, taskIndex, instanceID, string(tok), retryMax, next, errorMessage)
	if failErr != nil && !errors.Is(failErr, state.ErrNotFound) {
		e.log.Warn("sched: job cleanup: record boot failure", "run", runID, "task", taskIndex, "err", failErr)
	}
	if e.jobLeaser != nil {
		if err := e.jobLeaser.Release(cleanupCtx, tok, e.ownerNodeID); err != nil && !errors.Is(err, ErrLeaseNotFound) {
			e.log.Warn("sched: job cleanup: release lease", "run", runID, "task", taskIndex, "err", err)
		}
	}
	e.ledger.Release(instanceID)
	if failErr == nil {
		e.transitionWithKind(cleanupCtx, instanceID, "", state.StateFailed, "wake_boot_error", reason)
		if !retried {
			if err := e.store.JobRunIncrementDeadLetter(cleanupCtx, runID); err != nil {
				e.log.Warn("sched: job cleanup: count exhausted boot retry", "run", runID, "task", taskIndex, "err", err)
			}
			if _, err := e.store.JobRunRecompute(cleanupCtx, runID); err != nil {
				e.log.Warn("sched: job cleanup: recompute failed run", "run", runID, "task", taskIndex, "err", err)
			}
		}
	}
}

// rollbackUnclaimedJobAdmission releases resources acquired before the task's
// queued→claimed transition. It must not requeue the task: a concurrent
// dispatcher may already have claimed it with a different instance.
func (e *Engine) rollbackUnclaimedJobAdmission(ctx context.Context, instanceID string, tok LeaseToken, reason string) {
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if e.jobLeaser != nil {
		if err := e.jobLeaser.Release(cleanupCtx, tok, e.ownerNodeID); err != nil && !errors.Is(err, ErrLeaseNotFound) {
			e.log.Warn("sched: job cleanup: release unclaimed lease", "instance", instanceID, "err", err)
		}
	}
	e.ledger.Release(instanceID)
	if reason != "" {
		e.transitionWithKind(cleanupCtx, instanceID, "", state.StateFailed, "wake_boot_error", reason)
	}
}

func mergeJobEnvOverrides(jobRaw, runRaw json.RawMessage) (map[string]string, error) {
	env := make(map[string]string)
	for _, raw := range []json.RawMessage{jobRaw, runRaw} {
		if len(raw) == 0 || string(raw) == "null" {
			continue
		}
		var values map[string]string
		if err := json.Unmarshal(raw, &values); err != nil {
			return nil, err
		}
		for key, value := range values {
			env[key] = value
		}
	}
	return env, nil
}

// CancelJob cancels a job run. For non-terminal tasks:
//   - status='queued'  → JobTaskCancel (no SIGTERM needed)
//   - status='claimed' → SIGTERM via vmmd (M7); guest job supervisor
//     writes job_exit{exit_code=143, error_class='cancelled'},
//     then poweroff. Host reaps via
//     HandleJobExit → MarkTaskTerminal(cancelled).
//
// Already-terminal tasks return ErrJobRunTerminal. Idempotent on
// runs that are already 'cancelled'.
func (e *Engine) CancelJob(ctx context.Context, accountID, runID string) (state.JobRun, error) {
	run, err := e.store.JobRunGetByID(ctx, runID)
	if err != nil {
		return state.JobRun{}, fmt.Errorf("sched: CancelJob: %w", err)
	}
	if run.AccountID != accountID {
		return state.JobRun{}, fmt.Errorf("sched: CancelJob account mismatch: %s != %s", accountID, run.AccountID)
	}
	if isTerminalRunStatus(run.AggregateStatus) {
		return run, ErrJobRunTerminal
	}
	return e.store.JobRunCancel(ctx, runID)
}

// RetryJob re-queues a single task from a dead_letter run. Valid
// only on tasks in {failed, timeout, oom, cancelled} status where
// attempt < job.retry_max+1. The dispatch tick picks the task back
// up on the next sweep via JobTaskRetry's next_attempt_at.
//
// Distinct from CancelJob's "give up" semantics: RetryJob is the
// explicit customer action to re-run a failed task without
// re-creating the run.
func (e *Engine) RetryJob(ctx context.Context, accountID, runID string, taskIndex int) error {
	run, err := e.store.JobRunGetByID(ctx, runID)
	if err != nil {
		return fmt.Errorf("sched: RetryJob: %w", err)
	}
	if run.AccountID != accountID {
		return fmt.Errorf("sched: RetryJob account mismatch: %s != %s", accountID, run.AccountID)
	}
	task, err := e.store.JobTaskGet(ctx, runID, taskIndex)
	if err != nil {
		return fmt.Errorf("sched: RetryJob resolve task: %w", err)
	}
	if task.Status != "failed" && task.Status != "timeout" && task.Status != "oom" && task.Status != "cancelled" {
		return ErrJobTaskNotRetriable
	}
	job, err := e.store.JobGetByID(ctx, run.JobID)
	if err != nil {
		return fmt.Errorf("sched: RetryJob resolve job: %w", err)
	}
	retryMax := effectiveJobRetryMax(job, run)
	if !jobTaskHasRetryRemaining(task.Attempt, retryMax) {
		return ErrJobTaskMaxRetriesReached
	}
	// Capped exponential backoff: base * 2^(attempt-1), capped at
	// api.JobBackoffMaxSeconds. The base is api.JobBackoffBaseSeconds
	// = 5s; cap is 300s.
	delay := jobRetryDelay(task.Attempt)
	next := time.Now().Add(delay)
	if run.ExecutionClass == "flexible" && (run.LatestStartAt == nil || !next.Before(*run.LatestStartAt)) {
		return ErrJobRunNotEligible
	}
	if err := e.store.JobTaskRetry(ctx, runID, taskIndex, next); err != nil {
		return fmt.Errorf("sched: RetryJob: %w", err)
	}
	// Remove the exhausted-task marker and reopen the terminal run after the
	// task is successfully re-queued. The next recompute derives exact counters.
	if run.DeadLetterCount > 0 {
		if err := e.store.JobRunReopenDeadLetter(ctx, runID); err != nil {
			return fmt.Errorf("sched: RetryJob reopen run: %w", err)
		}
	}
	return nil
}

// HandleJobExit is invoked from vmmd's terminal receipt on port
// 1026 (M7). Validates the lease token, then runs the cleanup chain:
//  1. MarkTaskTerminal with the observed exit_code + error_class.
//  2. Release the lease (the lease columns are cleared as part of
//     MarkTaskTerminal's UPDATE).
//  3. If the task failed retryably AND attempt < retry_max+1,
//     call JobTaskRetry to re-queue for the next tick.
//  4. JobRunRecompute to settle the aggregate counters.
//
// Idempotency: a duplicate HandleJobExit for an already-terminal
// task returns nil (the second receipt is a vmmd retransmit).
//
// Error classes that retry: failed, timeout, oom. Cancelled is
// terminal-no-retry. Succeeded is terminal-no-retry.
func (e *Engine) HandleJobExit(ctx context.Context, accountID, runID string, taskIndex int, exitCode int, errorClass string, leaseTokenStr string, outputManifest ...json.RawMessage) error {
	if accountID == "" || runID == "" {
		return fmt.Errorf("sched: HandleJobExit: empty accountID/runID")
	}
	run, err := e.store.JobRunGetByID(ctx, runID)
	if err != nil {
		return fmt.Errorf("sched: HandleJobExit resolve run: %w", err)
	}
	if run.AccountID != accountID {
		return fmt.Errorf("sched: HandleJobExit account mismatch: %s != %s", accountID, run.AccountID)
	}
	task, err := e.store.JobTaskGet(ctx, runID, taskIndex)
	if err != nil {
		return fmt.Errorf("sched: HandleJobExit resolve task: %w", err)
	}
	if isTerminalTaskStatus(task.Status) {
		// A cancellation or boot failure can settle the task before vmmd's
		// late exit arrives. The old VM still needs idempotent cleanup.
		if task.InstanceID != nil {
			nodeID := e.ownerNodeID
			if ins, lookupErr := e.store.InstanceByID(ctx, *task.InstanceID); lookupErr == nil && ins.NodeID != "" {
				nodeID = ins.NodeID
			}
			e.cleanupJobInstance(ctx, *task.InstanceID, nodeID, "late_job_exit")
			e.abandonJobVolume(ctx, runID, nodeID, *task.InstanceID)
		}
		return nil
	}
	instanceID := ""
	if task.InstanceID != nil {
		instanceID = *task.InstanceID
	}
	leaseOwnerNodeID := e.ownerNodeID
	if task.LastLeaseNode != nil && *task.LastLeaseNode != "" {
		leaseOwnerNodeID = *task.LastLeaseNode
	}
	if task.LeaseToken == nil || *task.LeaseToken != leaseTokenStr {
		return ErrLeaseHeldByOther
	}
	// Map the (exit_code, error_class) tuple onto a terminal
	// status. The mapping mirrors guest/init/job_supervisor_linux.go
	// (M8); keep them in lock-step.
	status := mapExitToTerminalStatus(exitCode, errorClass)
	var output json.RawMessage
	var outcomeCode string
	if len(outputManifest) > 0 && len(outputManifest[0]) > 0 {
		if manifest, err := jobresult.Validate(outputManifest[0]); err == nil {
			outcomeCode = manifest.OutcomeCode
			if status == "succeeded" {
				output = outputManifest[0]
			}
		} else if status == "succeeded" {
			// A successful process with malformed result metadata is itself a
			// confirmed task failure. Preserve the existing protocol-error exit
			// code so customers can classify and retry it explicitly.
			status, exitCode, errorClass = "failed", 65, "failed"
		}
	}
	computeNodeID := e.ownerNodeID
	if instanceID != "" {
		if ins, lookupErr := e.store.InstanceByID(ctx, instanceID); lookupErr == nil && ins.NodeID != "" {
			computeNodeID = ins.NodeID
		}
	}
	logContent, logTruncated, logErr := e.captureJobTaskLogs(ctx, computeNodeID, instanceID)
	if logErr != nil {
		// The task still has to settle and release capacity when vmmd's log
		// stream is unavailable. Marking it truncated makes the partial result
		// explicit to the customer instead of reporting a known-incomplete empty
		// response as complete.
		logTruncated = true
		e.log.Warn("sched: capture terminal job logs", "run", runID, "task", taskIndex, "instance", instanceID, "node", computeNodeID, "err", logErr)
	}
	writes, err := e.jobRunWrites(ctx, runID)
	if err != nil {
		return fmt.Errorf("sched: HandleJobExit: %w", err) // supervision is re-armed
	}
	decision := workpolicy.Evaluate(run.FailureRules, workpolicy.Evidence{
		Succeeded: status == "succeeded", Cancelled: status == "cancelled",
		Infra: errorClass == "infra", ExitCode: &exitCode, OutcomeCode: outcomeCode,
	})
	if decision.Reason == "outcome_code_matched" && status == "succeeded" {
		// A configured application outcome can make a clean process exit a
		// failed partition (for example, a record rejected by validation).
		status, errorClass = "failed", "user_error"
		output = nil
	}
	errorMessage := ""
	if writes && status == "succeeded" {
		attempt := agentstore.JobAttempt{RunID: runID, InstanceID: instanceID, LeaseToken: leaseTokenStr}
		err := e.publishJobVolume(ctx, attempt, computeNodeID, output)
		if errors.Is(err, errJobVolumeAttemptEnded) {
			e.stopJobInstance(ctx, instanceID, computeNodeID, "stale_job_exit")
			e.dropJobVolume(ctx, computeNodeID, accountID, instanceID)
			return nil
		}
		if err != nil {
			e.log.Error("sched: job volume not stored", "run", runID, "task", taskIndex, "instance", instanceID, "node", computeNodeID, "err", err)
			status, exitCode, errorClass, output, errorMessage = "failed", jobInfraExitCode, "infra", nil, jobVolumeNotStored(err)
			decision = workpolicy.Evaluate(run.FailureRules, workpolicy.Evidence{Infra: true, ExitCode: &exitCode})
		}
	}
	retryRequested := decision.Action == "retry" && (status == "failed" || status == "timeout" || status == "oom")
	retryMax, retryMaxKnown := 0, false
	if retryRequested {
		if job, err := e.store.JobGetByID(ctx, run.JobID); err == nil {
			retryMax, retryMaxKnown = effectiveJobRetryMax(job, run), true
		}
		if retryMaxKnown && !jobTaskHasRetryRemaining(task.Attempt, retryMax) {
			// The classifier still says "retry", but no attempt is left: the
			// task dead-letters. Recording retryable/retry on that final
			// attempt told production-us operators a retry was coming.
			decision.Action, decision.Reason = "dead_letter", "retry_budget_exhausted"
		}
	}
	var completionErr error
	if classified, ok := e.store.(state.JobTaskCompletionStore); ok {
		completionErr = classified.CompleteJobTaskAttempt(ctx, state.JobTaskCompletion{RunID: runID, TaskIndex: taskIndex, InstanceID: instanceID, LeaseToken: leaseTokenStr, Status: status, ExitCode: exitCode, ErrorClass: errorClass, ErrorMessage: errorMessage, LogContent: logContent, LogTruncated: logTruncated, FinishedAt: time.Now(), OutputManifest: output, OutcomeCode: outcomeCode, Decision: &decision})
	} else if run.FailureRules != nil {
		completionErr = errors.New("classified job completion store unavailable")
	} else {
		completionErr = e.store.JobTaskCompleteClaimedWithLogs(ctx, runID, taskIndex, instanceID, leaseTokenStr, status, exitCode, errorClass, errorMessage, logContent, logTruncated, time.Now(), output)
	}
	if err := completionErr; err != nil {
		if errors.Is(err, state.ErrNotFound) {
			// A boot failure, cancellation, or newer claim won while logs were
			// captured. Never settle that newer attempt with this old receipt.
			e.stopJobInstance(ctx, instanceID, computeNodeID, "stale_job_exit")
			if writes {
				e.dropJobVolume(ctx, computeNodeID, accountID, instanceID)
			}
			return nil
		}
		return fmt.Errorf("sched: HandleJobExit mark terminal: %w", err)
	}
	// Release the lease — the lease columns were cleared by
	// MarkTaskTerminal, but the in-memory MemLeaser (tests) still
	// tracks the record. PgLeaser.Release is a no-op if the row is
	// already gone, so calling it twice is safe.
	//
	// The nil guard keeps the compatibility/test path safe when a caller
	// intentionally omits the optional leaser. Production schedd wires the
	// concrete PgLeaser through AdaptJobLeaser.
	if tok := LeaseToken(leaseTokenStr); tok != "" && e.jobLeaser != nil {
		_ = e.jobLeaser.Release(ctx, tok, leaseOwnerNodeID)
	}
	// Retry-on-failure: re-queue failed/timeout/oom tasks if budget
	// remains, before the VM teardown. Until the re-queue the task reads
	// failed, and a sibling task's recompute in that window settled the
	// whole run as failed (PulseWatch F7). JobTaskRetry reopens the run.
	retryAttempted := retryRequested && retryMaxKnown && jobTaskHasRetryRemaining(task.Attempt, retryMax)
	var retryErr error
	if retryAttempted {
		retryErr = e.store.JobTaskRetry(ctx, runID, taskIndex, time.Now().Add(jobRetryDelay(task.Attempt)))
	}
	if writes {
		// A publication stopped the VM already.
		e.stopJobInstance(ctx, instanceID, computeNodeID, "job_exit")
		if status != "succeeded" {
			e.dropJobVolume(ctx, computeNodeID, accountID, instanceID)
		}
	} else {
		e.cleanupJobInstance(ctx, instanceID, computeNodeID, "job_exit")
	}
	if retryAttempted && retryErr == nil {
		return nil
	}
	if retryRequested {
		if retryAttempted {
			e.settleRefusedJobRetry(ctx, runID, task, decision, retryErr)
		}
		// Exhausted retries → dead-letter. JobRunRecompute picks
		// this up via the dead_letter_count column.
		if retryMaxKnown && !jobTaskHasRetryRemaining(task.Attempt, retryMax) {
			_ = e.store.JobRunIncrementDeadLetter(ctx, runID)
		}
	}
	// Settle the run aggregate counters. Failure here is logged but
	// not fatal — the dispatch tick will pick it up.
	if _, err := e.store.JobRunRecompute(ctx, runID); err != nil {
		return fmt.Errorf("sched: HandleJobExit recompute: %w", err)
	}
	return nil
}

// settleRefusedJobRetry handles an attempt classified retry, with budget
// left, whose retry JobTaskRetry refused: an interactive run, a run owned by
// an operation or CI, a job image that changed under the run, or a lost
// exclusive lease. The task will not run again, so the attempt dead-letters
// as one past its retry budget does: fail-fast stops the run and job replay
// can re-run its input. Before, the attempt kept "retry", the run ended
// failed without a dead letter, and nothing said why the retry never ran.
func (e *Engine) settleRefusedJobRetry(ctx context.Context, runID string, task state.JobTask, decision workpolicy.Decision, cause error) {
	store, ok := e.store.(state.JobTaskRetryRefusalStore)
	if !ok {
		e.log.Warn("sched: job task retry refused", "run", runID, "task", task.TaskIndex, "attempt", task.Attempt, "err", cause)
		return
	}
	decision.Action, decision.Reason = "dead_letter", "retry_refused"
	settled, err := store.SettleRefusedJobTaskRetry(ctx, runID, task.TaskIndex, task.Attempt, decision)
	switch {
	case err != nil:
		e.log.Warn("sched: job task retry refused; recording its dead letter failed", "run", runID, "task", task.TaskIndex, "attempt", task.Attempt, "refusal", cause, "err", err)
	case settled:
		e.log.Warn("sched: job task retry refused; attempt dead-lettered", "run", runID, "task", task.TaskIndex, "attempt", task.Attempt, "refusal", cause)
	default:
		// A manual retry or cancellation changed the task first.
		e.log.Info("sched: job task retry refused; task changed meanwhile", "run", runID, "task", task.TaskIndex, "attempt", task.Attempt, "refusal", cause)
	}
}

// effectiveJobRetryMax resolves the immutable policy recorded for a run. A
// nil run value inherits the job default; an explicit zero disables retries.
func effectiveJobRetryMax(job state.Job, run state.JobRun) int {
	if run.RetryMax != nil {
		return *run.RetryMax
	}
	return job.RetryMax
}

// attempt starts at one, while retry_max counts executions after the initial
// attempt. Therefore attempt <= retry_max means another retry remains.
func jobTaskHasRetryRemaining(attempt, retryMax int) bool {
	return attempt <= retryMax
}

func jobRetryDelay(attempt int) time.Duration {
	return api.JobRetryDelay(attempt)
}

// jobInfraExitCode is what guest-init reports for a failure of the platform.
const jobInfraExitCode = 75

const (
	jobTaskLogRetentionBytes = 1024 * 1024
	jobTaskLogCaptureTimeout = 2 * time.Second
	// Firecracker delivers the guest serial stream asynchronously. A job can
	// therefore ship its exit envelope before the final stdout/stderr bytes
	// have reached vmmd's ring. Keep replaying the one-shot snapshot briefly
	// after the first page goes quiet so terminal persistence does not race
	// serial delivery.
	jobTaskLogSettleWindow = 250 * time.Millisecond
	// A task that ran for a few milliseconds can ship its exit envelope before
	// any of its output is in the ring, and an empty first snapshot used to end
	// the capture with nothing. Wait this long for a first line: vmmd's console
	// tail polls an idle console every consoleTailIdle (200 ms).
	jobTaskLogFirstLineWindow = 500 * time.Millisecond
	jobTaskLogPollInterval    = 25 * time.Millisecond
)

// captureJobTaskLogs copies vmmd's bounded per-instance ring before the job
// cleanup path destroys the microVM and its only in-memory log source. vmmd
// already merges stdout/stderr by host ingest order; this method preserves that
// order and stores the most recent 1 MiB when the ring is larger.
func (e *Engine) captureJobTaskLogs(ctx context.Context, nodeID, instanceID string) (string, bool, error) {
	if e.vmm == nil || instanceID == "" {
		return "", false, nil
	}
	logCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobTaskLogCaptureTimeout)
	defer cancel()
	buf := make([]byte, 0, 4096)
	truncated := false
	var lastSeq int64
	sequenced := true
	settleUntil := time.Now().Add(jobTaskLogFirstLineWindow)
	for {
		// Logs snapshots are inclusive, so advance one past the last line
		// already persisted to avoid duplicating it on a replay.
		sinceSeq := lastSeq + 1
		if sinceSeq <= 0 {
			sinceSeq = 1
		}
		stream, err := e.vmm.Logs(logCtx, nodeID, instanceID, sinceSeq, time.Time{}, false)
		if err != nil {
			return string(buf), true, err
		}
		gotLine := false
		for {
			line, recvErr := stream.Recv()
			if errors.Is(recvErr, io.EOF) {
				break
			}
			if recvErr != nil {
				return string(buf), true, recvErr
			}
			if line.IsGap {
				truncated = true
				continue
			}
			// A few injected/legacy streams omit sequence numbers. Real vmmd
			// lines are always sequenced; only deduplicate when the number is
			// present so those compatibility streams retain their output.
			if line.Seq > 0 {
				if line.Seq <= lastSeq {
					continue
				}
				lastSeq = line.Seq
			} else {
				sequenced = false
			}
			gotLine = true
			buf = append(buf, line.Line...)
			if !strings.HasSuffix(line.Line, "\n") {
				buf = append(buf, '\n')
			}
			if len(buf) > jobTaskLogRetentionBytes {
				truncated = true
				buf = append([]byte(nil), buf[len(buf)-jobTaskLogRetentionBytes:]...)
				for len(buf) > 0 && !utf8.Valid(buf) {
					buf = buf[1:]
				}
			}
		}

		if gotLine && !sequenced {
			// Compatibility fakes/older clients without sequence numbers
			// cannot be replayed without duplicating their entire snapshot.
			return string(buf), truncated, nil
		}
		if gotLine {
			settleUntil = time.Now().Add(jobTaskLogSettleWindow)
		} else if time.Now().After(settleUntil) {
			return string(buf), truncated, nil
		}

		timer := time.NewTimer(jobTaskLogPollInterval)
		select {
		case <-logCtx.Done():
			return string(buf), true, logCtx.Err()
		case <-timer.C:
		}
	}
}

// ReconcileCancelledJobRun tears down VMs for claimed tasks after the state
// store marks the run cancelled. The cancel write intentionally wins the race
// with a late guest receipt, so HandleJobExit cannot be the only cleanup path.
func (e *Engine) ReconcileCancelledJobRun(ctx context.Context, runID string) error {
	if runID == "" {
		return fmt.Errorf("sched: reconcile cancelled job: empty run id")
	}
	tasks, err := e.store.JobTaskList(ctx, runID, 0, 0)
	if err != nil {
		return fmt.Errorf("sched: reconcile cancelled job list: %w", err)
	}
	for _, task := range tasks {
		if task.Status != "cancelled" || task.InstanceID == nil || *task.InstanceID == "" {
			continue
		}
		nodeID := e.ownerNodeID
		if ins, ierr := e.store.InstanceByID(ctx, *task.InstanceID); ierr == nil && ins.NodeID != "" {
			nodeID = ins.NodeID
		}
		if e.vmm != nil {
			// Let guest-init terminate the workload process group and report its
			// final status. vmmd escalates to a hard Firecracker kill if the guest
			// control channel is unavailable or the grace period expires.
			stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), jobCancelStopTimeout)
			_, stopErr := e.vmm.StopInstanceOnNode(
				stopCtx,
				e.nodeForRoute(nodeID),
				*task.InstanceID,
				int32(syscall.SIGTERM),
				int32(jobCancelGrace/time.Second),
			)
			cancel()
			if stopErr != nil {
				e.log.Warn("sched: graceful job cancellation failed; falling back to destroy", "instance", *task.InstanceID, "node", nodeID, "err", stopErr)
				e.cleanupJobInstance(ctx, *task.InstanceID, nodeID, "job_cancelled")
				e.abandonJobVolume(ctx, runID, nodeID, *task.InstanceID)
				continue
			}
			e.settleJobInstance(ctx, *task.InstanceID, "job_cancelled")
			e.abandonJobVolume(ctx, runID, nodeID, *task.InstanceID)
			continue
		}
		e.settleJobInstance(ctx, *task.InstanceID, "job_cancelled")
	}
	return nil
}

const (
	jobCancelGrace       = 30 * time.Second
	jobCancelStopTimeout = jobCancelGrace + 10*time.Second
)

// cleanupJobInstance releases host resources after a terminal job receipt.
// Destruction uses a detached bounded context because the dispatch/wait
// context may already be cancelled when the guest exits.
func (e *Engine) cleanupJobInstance(ctx context.Context, instanceID, nodeID, reason string) {
	if instanceID == "" {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DestroyTimeout)
	defer cancel()
	if e.vmm != nil {
		if err := e.vmm.Destroy(cleanupCtx, e.nodeForRoute(nodeID), instanceID); err != nil {
			e.log.Warn("sched: destroy completed job VM", "instance", instanceID, "node", nodeID, "err", err)
			// Keep the instance state and ledger reservation intact while the
			// VM may still be alive. Releasing capacity on a failed destroy
			// would let the next dispatch over-admit the node; restart or
			// operator reconciliation must retry the idempotent destroy.
			return
		}
	}
	e.settleJobInstance(cleanupCtx, instanceID, reason)
}

// settleJobInstance releases scheduler-side ownership only after vmmd confirms
// the VM has stopped. Keeping this separate lets graceful cancellation and
// receipt-driven hard cleanup share the same final state transition.
func (e *Engine) settleJobInstance(ctx context.Context, instanceID, reason string) {
	if e.ledger != nil {
		e.ledger.Release(instanceID)
	}
	e.transitionWithKind(ctx, instanceID, "", state.StateStopped, "job_exit", reason)
}

// claimJobTasks lists queued tasks this schedd may dispatch: a managed job
// goes to the schedd of its app's owner node.
func (e *Engine) claimJobTasks(ctx context.Context, limit int) ([]state.JobTask, error) {
	if scoped, ok := e.store.(state.NodeScopedJobTaskClaimer); ok {
		return scoped.JobTaskClaimBatchForNode(ctx, e.ClaimNodeID(), limit)
	}
	return e.store.JobTaskClaimBatch(ctx, limit)
}

// dispatchJobsTick is the per-second loop. cmd/schedd/main.go
// starts it alongside the cronLoop + reaper. Each tick:
//
//  1. Per-account quota gate (api.JobConcurrentPerAccount): reject
//     accounts already at the cap.
//  2. JobTaskClaimBatch(N) returns up to N queued tasks (FOR UPDATE
//     SKIP LOCKED in PgStore).
//  3. For each claimed task, call WakeJob. The WakeJob's per-task
//     admit (ledger) + lease mint + MarkClaimed is the atomic
//     transition queued → claimed.
//
// Tick interval is 1s. Tick budget is bounded by the sum of
// per-account caps × wake latency; on a Hobby account with cap=3,
// that's 3 × ~350ms cold-boot ≈ 1s worst-case. We cap the
// per-tick batch at 32 (a Pro-friendly number) so a runaway fleet
// can't starve the cron loop.
func (e *Engine) DispatchJobsTick(ctx context.Context) error {
	const perTickBatch = 32
	expiredRuns, err := e.store.JobTaskExpireUnstarted(ctx, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("sched: expire flexible tasks: %w", err)
	}
	for _, runID := range expiredRuns {
		e.jobFlexibleMetrics.ExpiredRun()
		if _, err := e.store.JobRunRecompute(ctx, runID); err != nil && !errors.Is(err, state.ErrNotFound) {
			return fmt.Errorf("sched: recompute expired flexible run %s: %w", runID, err)
		}
	}
	tasks, err := e.claimJobTasks(ctx, perTickBatch)
	if err != nil {
		return fmt.Errorf("sched: dispatchJobsTick claim: %w", err)
	}
	for _, t := range tasks {
		// Look up the parent run for the account_id (JobTask doesn't
		// carry account_id directly; it's denormalised on the run
		// row). The JobRunGetByID read is cheap (~1ms) and the
		// dispatch tick budget is 1s/tick so the round-trip is
		// well within the SLA.
		run, err := e.store.JobRunGetByID(ctx, t.RunID)
		if err != nil {
			// ClaimBatch only reads queued tasks; no state was changed.
			// A concurrent scheduler may already have claimed this row, so
			// a blind requeue here could erase its live lease.
			continue
		}
		// A prefix run's tasks wait until its listing is marked listed
		// (ADR-20261211103408): before that they have no object list.
		if e.jobPrefixListingPending(ctx, t.RunID) {
			if err := e.store.JobTaskDeferQueued(ctx, t.RunID, t.TaskIndex, t.Attempt, time.Now().Add(2*time.Second)); err != nil && !errors.Is(err, state.ErrNotFound) {
				return fmt.Errorf("sched: defer job task of an unfinished prefix listing: %w", err)
			}
			continue
		}
		// Per-account gate (the ledger Admit already covers
		// per-node RAM; this is the per-account concurrency
		// ceiling). Plan is read from the account row so Pro/Scale
		// customers hit their per-plan cap (CR-4 / code-review #4).
		concurrent, err := e.store.JobConcurrentByAccount(ctx, run.AccountID)
		if err != nil {
			return fmt.Errorf("sched: dispatchJobsTick concurrent: %w", err)
		}
		account, err := e.store.AccountByID(ctx, run.AccountID)
		if err != nil {
			return fmt.Errorf("sched: dispatchJobsTick resolve account: %w", err)
		}
		// ADR-20261023115741: jobs switched off for the account stay queued.
		if !e.accountCapabilityAllowed(account, "jobs") {
			e.jobDispatchMetrics.Observe(wire.JobDispatchCapability)
			if err := e.store.JobTaskDeferQueued(ctx, t.RunID, t.TaskIndex, t.Attempt, time.Now().Add(capabilityDeferral)); err != nil && !errors.Is(err, state.ErrNotFound) {
				return fmt.Errorf("sched: defer capability-held job task: %w", err)
			}
			continue
		}
		plan := account.Plan
		if plan == api.PlanFree {
			// Free plans are 404 at apid; if a row sneaks through
			// we still treat it as Hobby-equivalent so the cap
			// lookup doesn't index [-1].
			plan = api.PlanHobby
		}
		planIdx := plan.PlanIndex()
		if cap := api.JobConcurrentPerAccount[planIdx]; concurrent >= cap {
			e.jobDispatchMetrics.Observe(wire.JobDispatchAccountCapacity)
			if run.ExecutionClass == "flexible" {
				e.jobFlexibleMetrics.DeferredTask("account_capacity")
			}
			// Only defer the unchanged queued attempt: another schedd may
			// have claimed it since ClaimBatch returned.
			if err := e.store.JobTaskDeferQueued(ctx, t.RunID, t.TaskIndex, t.Attempt, time.Now().Add(2*time.Second)); err != nil && !errors.Is(err, state.ErrNotFound) {
				return fmt.Errorf("sched: defer account-capacity job task: %w", err)
			}
			continue
		}
		// ADR-1162: an account at its monthly spend cap starts no new job
		// task. The task stays queued until the cap is raised or the month
		// rolls over; it is never failed for the cap.
		if e.spendCapReached(ctx, run.AccountID) {
			e.jobDispatchMetrics.Observe(wire.JobDispatchSpendCap)
			if run.ExecutionClass == "flexible" {
				e.jobFlexibleMetrics.DeferredTask("spend_cap")
			}
			if err := e.store.JobTaskDeferQueued(ctx, t.RunID, t.TaskIndex, t.Attempt, time.Now().Add(api.SpendCapJobDeferInterval)); err != nil && !errors.Is(err, state.ErrNotFound) {
				return fmt.Errorf("sched: defer spend-capped job task: %w", err)
			}
			continue
		}
		if _, err := e.WakeJob(ctx, run.AccountID, t.RunID, t.TaskIndex); err != nil {
			e.jobDispatchMetrics.Observe(jobDispatchResult(err))
			if run.ExecutionClass == "flexible" {
				e.jobFlexibleMetrics.DeferredTask("wake_error")
			}
			if errors.Is(err, ErrPermanentWake) {
				// An inactive account starts nothing; check again later rather
				// than every tick.
				if err := e.store.JobTaskDeferQueued(ctx, t.RunID, t.TaskIndex, t.Attempt, time.Now().Add(capabilityDeferral)); err != nil && !errors.Is(err, state.ErrNotFound) {
					return fmt.Errorf("sched: defer inactive-account job task: %w", err)
				}
				continue
			}
			if errors.Is(err, state.ErrJobQuotaExceeded) || financialJobBudgetDenied(err) || errors.Is(err, financial.ErrComputeUnavailable) {
				// Recheck capacity shortly; monetary holds use the same bounded
				// backoff as the account spend cap. Never shorten a budget defer
				// already recorded after an unfunded boot was physically joined.
				backoff := 2 * time.Second
				if financialJobBudgetDenied(err) || errors.Is(err, financial.ErrComputeUnavailable) {
					backoff = api.SpendCapJobDeferInterval
				}
				if err := e.store.JobTaskDeferQueued(ctx, t.RunID, t.TaskIndex, t.Attempt, time.Now().Add(backoff)); err != nil && !errors.Is(err, state.ErrNotFound) {
					return fmt.Errorf("sched: defer claim-capacity job task: %w", err)
				}
				continue
			}
			if backoff := jobVolumeDefer(err); backoff > 0 {
				if errors.Is(err, errJobVolumesNotPlaced) {
					e.log.Warn("sched: no node for a job's volumes", "run", t.RunID, "task", t.TaskIndex, "err", err)
				}
				if err := e.store.JobTaskDeferQueued(ctx, t.RunID, t.TaskIndex, t.Attempt, time.Now().Add(backoff)); err != nil && !errors.Is(err, state.ErrNotFound) {
					return fmt.Errorf("sched: defer job task for its volumes: %w", err)
				}
				continue
			}
			e.log.Warn("sched: job dispatch failed", "run", t.RunID, "task", t.TaskIndex, "err", err)
			// Before-claim errors leave the task queued. WakeJob settles any
			// claimed boot failure itself, including retry backoff. Requeueing
			// here would erase that backoff or race a successful exit.
		} else {
			e.jobDispatchMetrics.Observe(wire.JobDispatchStarted)
			if run.ExecutionClass == "flexible" {
				e.jobFlexibleMetrics.StartedTask(run.CreatedAt)
			}
		}
	}
	return nil
}

// jobDispatchResult names why WakeJob did not start a ready task, separating
// customer limits and benign races from the platform failing to start it.
func jobDispatchResult(err error) string {
	switch {
	case errors.Is(err, state.ErrJobQuotaExceeded):
		return wire.JobDispatchQuota
	case financialJobBudgetDenied(err):
		return wire.JobDispatchBudget
	case errors.Is(err, financial.ErrComputeUnavailable):
		return wire.JobDispatchComputeUnavailable
	case errors.Is(err, ErrPermanentWake):
		return wire.JobDispatchAccountInactive
	case errors.Is(err, ErrJobTaskAlreadyClaimed), errors.Is(err, ErrJobRetryBackoff),
		errors.Is(err, ErrJobRunNotEligible), errors.Is(err, ErrJobNotActive), errors.Is(err, ErrJobImageNotReady),
		errors.Is(err, errJobVolumeBusy), errors.Is(err, errJobVolumesPreparing), jobVolumeRefusal(err) != "":
		return wire.JobDispatchNotReady
	case isCapacityProblem(err), errors.Is(err, state.ErrNodeCapacity):
		return wire.JobDispatchNodeCapacity
	default:
		return wire.JobDispatchWakeError
	}
}

// ----------------------------------------------------------------------------
// Engine job-surface wiring (test seams; production wiring lives in
// cmd/schedd/main.go).
// ----------------------------------------------------------------------------

// jobVmmClient is the vmmd gRPC client interface the engine uses to
// boot job-task VMs.
type jobVmmClient interface {
	JobColdBoot(ctx context.Context, spec JobVmmSpec) (JobVmmResult, error)
}

// JobVmmSpec is the vmmd-side job boot payload. Mirrors the shape
// pkg/fcvm.BootMode=ModeJobColdBoot will accept (M7).
type JobVmmSpec struct {
	JobID string
	// QualificationExecution selects the isolated GitOps candidate path. It is
	// nil for customer JobRuns, which keep their existing stateless lifecycle.
	QualificationExecution *state.EnvironmentQualificationExecution
	// StartHeld selects the distinct vmmd held-boot RPC. The guest command
	// remains stopped until runtime identity is persisted and ReleaseJobStart
	// succeeds; older vmmd servers reject that RPC before starting a VM.
	StartHeld  bool
	AccountID  string
	RunID      string
	TaskIndex  int
	InstanceID string
	// ImageRef is the resolved immutable StorageBackend key for the job image.
	// The source OCI reference remains in state.Job.ImageRef.
	ImageRef string
	Command  []string
	Env      map[string]string
	// SealedEnvEntries carry selected ciphertext only; vmmd owns unsealing and
	// writes the resulting process environment to this task's private layer.
	SealedEnvEntries []fcvm.SealedEnvEntry
	// SecretsAppID is the app whose secrets SealedEnvEntries are; a vmmd that
	// opens through secretd is authorized by it (ADR-20261110210000). Empty
	// when the job carries none.
	SecretsAppID   string
	RAMMB          int
	TaskTimeoutSec int
	LeaseToken     string
	NodeID         string
	Plan           api.Plan
	KernelKey      string
	BaseKey        string
	VcpuCount      int
	// Interactive holds the guest command until one client attaches
	// (ADR-1330). Only the token digest is carried.
	Interactive *state.JobRunAttach
	// ImageProcess runs an image run with the image's ENV, USER and
	// WORKDIR; ProcessUser and ProcessWorkdir override them (ADR-1790).
	ImageProcess   bool
	ProcessUser    string
	ProcessWorkdir string
	// Volumes are the named volumes the VM attaches, one of them for writing
	// at most (ADR-20261228093500 §4).
	Volumes []JobVmmVolume
}

// JobVmmResult is the vmmd-side cold-boot outcome.
type JobVmmResult struct {
	InstanceID string
	NodeID     string
	Netns      string
	HostIP     string
	GuestUID   int
	StartHeld  bool
	// Interactive echoes JobVmmSpec.Interactive; an older vmmd leaves it
	// false.
	Interactive bool
	// ImageProcess echoes JobVmmSpec.ImageProcess (ADR-1790).
	ImageProcess bool
}

type JobStartSpec struct {
	NodeID     string
	InstanceID string
}

// JobExitSpec identifies the claimed task whose guest exit is being awaited.
// The identity is retained here because the vmmd exit envelope is intentionally
// small and the scheduler must never trust a receipt for a different task.
type JobExitSpec struct {
	AccountID  string
	RunID      string
	TaskIndex  int
	InstanceID string
	NodeID     string
	LeaseToken string
	Deadline   time.Duration
}

// JobExitResult is the normalized vmmd job-exit envelope.
type JobExitResult struct {
	ExitCode           int
	ErrorClass         string
	Signal             int
	FinishedAtUnixNano int64
	LeaseToken         string
	OutputManifest     json.RawMessage
}

// JobExitWaiter waits for a claimed job task to finish in vmmd.
type JobExitWaiter interface {
	WaitJobExit(context.Context, JobExitSpec) (JobExitResult, error)
}

// Engine wiring. The production schedd main.go fills these
// in via Engine.WithJobVmmClient + WithJobLeaser + WithJobLedger.
// The unit tests build an Engine directly via these accessors.

// WithJobVmmClient wires the vmmd client into the engine.
func (e *Engine) WithJobVmmClient(c jobVmmClient) *Engine {
	e.jobVmmClient = c
	return e
}

// WithJobExitWaiter wires the asynchronous guest-exit supervisor.
func (e *Engine) WithJobExitWaiter(w JobExitWaiter) *Engine {
	e.jobExitWaiter = w
	return e
}

// jobExitWatchKey names one claimed attempt: a retry gets a new lease token
// and so a new key.
func jobExitWatchKey(runID string, taskIndex int, leaseToken string) string {
	return runID + "/" + strconv.Itoa(taskIndex) + "/" + leaseToken
}

// startJobExitWatch supervises one claimed attempt's exit. It reports false,
// starting nothing, when this process already supervises that attempt.
func (e *Engine) startJobExitWatch(ctx context.Context, spec JobExitSpec) bool {
	if e.jobExitWaiter == nil {
		return false
	}
	key := jobExitWatchKey(spec.RunID, spec.TaskIndex, spec.LeaseToken)
	if _, loaded := e.jobExitWatches.LoadOrStore(key, struct{}{}); loaded {
		return false
	}
	lifecycleCtx := e.jobContext //nolint:contextcheck // exit supervision is owned by the engine lifecycle, not the dispatch request.
	if lifecycleCtx == nil {
		// Preserve request values in compatibility tests while detaching the
		// waiter from the short-lived dispatch request's cancellation.
		lifecycleCtx = context.WithoutCancel(ctx)
	}
	go func() {
		defer e.jobExitWatches.Delete(key)
		waitCtx := lifecycleCtx
		cancel := func() {}
		if spec.Deadline > 0 {
			waitCtx, cancel = context.WithTimeout(lifecycleCtx, spec.Deadline)
		}
		defer cancel()
		result, err := e.jobExitWaiter.WaitJobExit(waitCtx, spec)
		if err != nil {
			if lifecycleCtx.Err() != nil {
				return
			}
			class, code := "infra", 1
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(waitCtx.Err(), context.DeadlineExceeded) {
				class, code = "timeout", 124
			}
			e.log.Warn("sched: job exit wait failed", "run", spec.RunID, "task", spec.TaskIndex,
				"instance", spec.InstanceID, "node", spec.NodeID, "class", class, "err", err)
			if herr := e.HandleJobExit(context.WithoutCancel(lifecycleCtx), spec.AccountID, spec.RunID, spec.TaskIndex, code, class, spec.LeaseToken); errors.Is(herr, ErrLeaseHeldByOther) {
				e.cleanupJobInstance(context.WithoutCancel(lifecycleCtx), spec.InstanceID, spec.NodeID, "stale_job_exit")
			} else if herr != nil {
				e.log.Warn("sched: handle job exit after wait failure", "run", spec.RunID, "task", spec.TaskIndex, "err", herr)
			}
			return
		}
		token := result.LeaseToken
		if token == "" {
			token = spec.LeaseToken
		}
		if herr := e.HandleJobExit(context.WithoutCancel(lifecycleCtx), spec.AccountID, spec.RunID, spec.TaskIndex, result.ExitCode, result.ErrorClass, token, result.OutputManifest); errors.Is(herr, ErrLeaseHeldByOther) {
			e.cleanupJobInstance(context.WithoutCancel(lifecycleCtx), spec.InstanceID, spec.NodeID, "stale_job_exit")
		} else if herr != nil {
			e.log.Warn("sched: handle job exit", "run", spec.RunID, "task", spec.TaskIndex, "err", herr)
		}
	}()
	return true
}

// WithJobLeaser wires the token-only lease primitive into the engine. Use
// AdaptJobLeaser with a concrete generic Leaser implementation; the engine
// deliberately does not retain implementation-specific handles.
func (e *Engine) WithJobLeaser(l JobLeaser) *Engine {
	e.jobLeaser = l
	return e
}

// Leaser accessor for the engine — used by tests + cmd/schedd/main.go.
func (e *Engine) JobLeaser() JobLeaser { return e.jobLeaser }

// ----------------------------------------------------------------------------
// helpers
// ----------------------------------------------------------------------------

// formatLeaseKeyForJob is the canonical (runID|"\x00"|taskIndex)
// string the Leaser[T] expects. Mirrors parseLeaseKey in lease_pg.go.
func formatLeaseKeyForJob(runID string, taskIndex int) string {
	return runID + "\x00" + itoa(taskIndex)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func isTerminalRunStatus(s string) bool {
	switch s {
	case "succeeded", "failed", "cancelled", "dead_letter":
		return true
	}
	return false
}

func isTerminalTaskStatus(s string) bool {
	switch s {
	case "succeeded", "failed", "timeout", "cancelled", "oom":
		return true
	}
	return false
}

// mapExitToTerminalStatus is the canonical (exit_code, error_class)
// → job_tasks.status mapping. Mirrors
// guest/init/job_supervisor_linux.go::mapExitToErrorClass (M8).
//
// error_class precedence: when the guest-supervised DGRAM payload
// carries a non-empty error_class from the canonical set
// {succeeded, failed, timeout, oom, cancelled, infra}, we trust
// it as authoritative and skip the exit-code fallback. The
// exit-code mapping is the legacy fallback for hosts that don't
// yet ship the v2 payload schema (CR-5 / code-review #5 — the
// previous version silently ignored errorClass, so a guest that
// correctly classified "infra" with exit_code=139 was demoted to
// "failed" and the task dead-lettered on first signal death).
//
// exit_code conventions (fallback path):
//
//	0    → succeeded
//	124  → timeout (per `timeout` coreutils)
//	137  → oom (kernel OOM killer)
//	143  → cancelled (SIGTERM)
//	any  → failed
func mapExitToTerminalStatus(exitCode int, errorClass string) string {
	switch errorClass {
	case "succeeded", "failed", "timeout", "oom", "cancelled", "infra":
		// "infra" maps to "failed" at the status layer — the wire
		// error_class preserves the signal-death distinction for
		// observability, but the task status is still terminal-
		// failure so the retry + dead-letter logic in
		// HandleJobExit takes the standard path.
		if errorClass == "infra" {
			return "failed"
		}
		return errorClass
	}
	switch exitCode {
	case 0:
		return "succeeded"
	case 124:
		return "timeout"
	case 137:
		return "oom"
	case 143:
		return "cancelled"
	default:
		return "failed"
	}
}

// ----------------------------------------------------------------------------
// errors
// ----------------------------------------------------------------------------

// ErrJobTaskAlreadyClaimed marks a duplicate WakeJob call for the
// same (runID, taskIndex) tuple. The caller treats this as a benign
// no-op (the first call won the lease).
var ErrJobTaskAlreadyClaimed = errors.New("sched: job task already claimed")

// ErrJobRetryBackoff prevents direct callers from bypassing the durable
// next-attempt deadline. The dispatch batch already filters these rows.
var ErrJobRetryBackoff = errors.New("sched: job retry backoff has not elapsed")

var ErrJobRunNotEligible = errors.New("sched: flexible run is outside its start window")

// ErrJobNotActive marks a WakeJob against a paused / deleted job.
// The task is cancelled before returning.
var ErrJobNotActive = errors.New("sched: job is not active")

// ErrJobImageNotReady marks a queued task whose OCI source has not yet been
// materialized into the immutable ext4 artifact vmmd consumes.
var ErrJobImageNotReady = errors.New("sched: job image is not materialized")

// ErrJobRunTerminal marks a CancelJob against a run that's already
// succeeded / failed / cancelled / dead_letter. Idempotent no-op.
var ErrJobRunTerminal = errors.New("sched: job run is terminal")

// ErrJobTaskNotRetriable marks a RetryJob against a task that's
// not in {failed, timeout, oom, cancelled}. Succeeded tasks can't
// be retried (the work is done).
var ErrJobTaskNotRetriable = errors.New("sched: job task not retriable")

// ErrJobTaskMaxRetriesReached marks a RetryJob against a task
// that's already exhausted job.retry_max+1 attempts.
var ErrJobTaskMaxRetriesReached = errors.New("sched: job task max retries reached")

// maxJobReplayDepth bounds the source_run_id walk for a replay of a replay.
const maxJobReplayDepth = 8

// jobPartition returns the partition identity a task works on. Ordinary tasks
// are partition TaskIndex of run.Tasks. A replayed task (jobs replay-failed)
// keeps the index and count of the run it replays, the stable partition
// identity docs/jobs.md promises. On production-us replay-failed re-ran failed
// partition 2 of 4 as partition 0 of 1: the task redid partition 0's work, the
// replay run reported OK, and partition 2 was never redone. A source run that
// cannot be read falls back to the replay run's count.
func (e *Engine) jobPartition(ctx context.Context, run state.JobRun, task state.JobTask) (index, count int) {
	if task.SourceTaskIndex == nil {
		return task.TaskIndex, run.Tasks
	}
	index, count = *task.SourceTaskIndex, run.Tasks
	source := run
	for hop := 0; hop < maxJobReplayDepth && source.SourceRunID != nil && *source.SourceRunID != ""; hop++ {
		parent, err := e.store.JobRunGetByID(ctx, *source.SourceRunID)
		if err != nil {
			break
		}
		source = parent
	}
	if source.Tasks > count {
		count = source.Tasks
	}
	if index >= count {
		count = index + 1
	}
	return index, count
}
