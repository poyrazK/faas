package state_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func executionTestParams(t *testing.T, accountID string, admittedAt time.Time, timeoutMS int, payload string) state.CreateExecutionParams {
	t.Helper()
	request := api.CreateExecutionRequest{
		Runtime: api.ExecutionRuntimeNode22,
		Source:  "export default async function main(input) { return input }",
		Input:   []byte(`{"hello":"world"}`),
	}
	if timeoutMS != 0 {
		request.Limits = &api.ExecutionLimitRequest{TimeoutMS: timeoutMS}
	}
	resolved, problem := request.Resolve(api.PlanPro)
	if problem != nil {
		t.Fatalf("resolve request: %v", problem)
	}
	return state.CreateExecutionParams{
		AccountID: accountID, Request: resolved,
		SourceBytes: len(request.Source), InputBytes: len(request.Input),
		AdmittedAt: admittedAt, DeadlineAt: admittedAt.Add(time.Duration(resolved.Limits.TimeoutMS) * time.Millisecond),
		SealedPayload: []byte(payload), PayloadKID: "execution-test-key",
	}
}

func executionTestAccount(t *testing.T, store *state.MemStore, suffix string) state.Account {
	t.Helper()
	account, err := store.CreateAccount(context.Background(), "execution-"+suffix+"@example.com", api.PlanPro)
	if err != nil {
		t.Fatalf("CreateAccount: %v", err)
	}
	return account
}

func TestMemStoreExecutionAdmissionIsAtomic(t *testing.T) {
	store := state.NewMemStore()
	account := executionTestAccount(t, store, "atomic")
	if err := store.UpdateAccountPlan(context.Background(), account.ID, api.PlanHobby); err != nil {
		t.Fatalf("UpdateAccountPlan: %v", err)
	}
	base := time.Now().UTC().Add(time.Second)

	const callers = 12
	start := make(chan struct{})
	results := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			_, err := store.CreateExecution(context.Background(), executionTestParams(t, account.ID, base.Add(time.Duration(i)*time.Microsecond), 0, "sealed"))
			results <- err
		}(i)
	}
	close(start)
	wg.Wait()
	close(results)

	created, rejected := 0, 0
	for err := range results {
		switch {
		case err == nil:
			created++
		case errors.Is(err, state.ErrExecutionQuotaExceeded):
			var quota *state.ExecutionQuotaError
			if !errors.As(err, &quota) || quota.Limit != 1 || quota.Observed != 2 {
				t.Fatalf("quota error = %#v", err)
			}
			rejected++
		default:
			t.Fatalf("unexpected create error: %v", err)
		}
	}
	if created != 1 || rejected != callers-1 {
		t.Fatalf("created=%d rejected=%d, want 1/%d", created, rejected, callers-1)
	}
}

func TestMemStoreAgentWorkflowStepAdmissionRejectsDuplicateReceipt(t *testing.T) {
	store := state.NewMemStore()
	account := executionTestAccount(t, store, "workflow-step-idempotency")
	principalA := "00000000-0000-4000-8000-000000000001"
	principalB := "00000000-0000-4000-8000-000000000002"
	base := time.Now().UTC().Add(time.Second)
	params := executionTestParams(t, account.ID, base, 0, "first-payload")
	params.WorkflowID = "agent-workflow"
	params.StepLabel = "gwf:0123456789abcdef01234567:inspect"
	params.RunsPrincipalID = &principalA
	if _, err := store.CreateExecution(context.Background(), params); err != nil {
		t.Fatalf("CreateExecution(first step): %v", err)
	}
	duplicate := executionTestParams(t, account.ID, base.Add(time.Millisecond), 0, "second-payload")
	duplicate.WorkflowID = params.WorkflowID
	duplicate.StepLabel = params.StepLabel
	duplicate.RunsPrincipalID = &principalA
	if _, err := store.CreateExecution(context.Background(), duplicate); !errors.Is(err, state.ErrExecutionWorkflowStepExists) {
		t.Fatalf("CreateExecution(duplicate step) = %v, want workflow step conflict", err)
	}
	otherPrincipal := executionTestParams(t, account.ID, base.Add(2*time.Millisecond), 0, "other-agent-payload")
	otherPrincipal.WorkflowID = params.WorkflowID
	otherPrincipal.StepLabel = params.StepLabel
	otherPrincipal.RunsPrincipalID = &principalB
	if _, err := store.CreateExecution(context.Background(), otherPrincipal); err != nil {
		t.Fatalf("CreateExecution(other key family step): %v", err)
	}
}

func TestMemStoreExecutionOutboundIntegrationsAreGrantedAndClaimed(t *testing.T) {
	store, ctx, account, _ := state.MemOutboundFixture(t)
	offer := state.MemCustomerOutboundOffer(account.ID, "agent-api")
	createdOffer, err := store.CreateOutboundIntegration(ctx, offer)
	if err != nil {
		t.Fatalf("CreateOutboundIntegration: %v", err)
	}
	if err := store.SetOutboundCredential(ctx, account.ID, createdOffer.ID, []byte("sealed-provider-credential")); err != nil {
		t.Fatalf("SetOutboundCredential: %v", err)
	}
	base := time.Now().UTC().Add(time.Second)
	params := executionTestParams(t, account.ID, base, 0, "sealed-run")
	params.OutboundIntegrationIDs = []string{createdOffer.ID}
	if _, err := store.CreateExecution(ctx, params); !errors.Is(err, state.ErrExecutionOutboundIntegrationUnavailable) {
		t.Fatalf("CreateExecution without Runs grant = %v, want unavailable", err)
	}
	if err := store.SetOutboundIntegrationRunsEnabled(ctx, account.ID, createdOffer.ID, true); err != nil {
		t.Fatalf("SetOutboundIntegrationRunsEnabled: %v", err)
	}
	if _, err := store.CreateExecution(ctx, params); err != nil {
		t.Fatalf("CreateExecution with granted integration: %v", err)
	}
	claim, err := store.ClaimExecution(ctx, "integration-claim", base.Add(time.Millisecond), time.Minute)
	if err != nil {
		t.Fatalf("ClaimExecution: %v", err)
	}
	if len(claim.OutboundIntegrationIDs) != 1 || claim.OutboundIntegrationIDs[0] != createdOffer.ID {
		t.Fatalf("claim integration IDs = %v, want [%s]", claim.OutboundIntegrationIDs, createdOffer.ID)
	}

	if err := store.SetOutboundIntegrationRunsEnabled(ctx, account.ID, createdOffer.ID, false); err != nil {
		t.Fatalf("revoke Runs grant: %v", err)
	}
	params = executionTestParams(t, account.ID, base.Add(2*time.Millisecond), 0, "sealed-run-2")
	params.OutboundIntegrationIDs = []string{createdOffer.ID}
	if _, err := store.CreateExecution(ctx, params); !errors.Is(err, state.ErrExecutionOutboundIntegrationUnavailable) {
		t.Fatalf("CreateExecution after grant revocation = %v, want unavailable", err)
	}
}

func TestMemStoreExecutionClaimCompletionAndPayloadErasure(t *testing.T) {
	store := state.NewMemStore()
	account := executionTestAccount(t, store, "lifecycle")
	base := time.Now().UTC().Add(time.Second)
	created, err := store.CreateExecution(context.Background(), executionTestParams(t, account.ID, base, 0, "sealed-source-and-input"))
	if err != nil {
		t.Fatalf("CreateExecution: %v", err)
	}
	read, err := store.ExecutionByID(context.Background(), account.ID, created.ID)
	if err != nil {
		t.Fatalf("ExecutionByID: %v", err)
	}
	if read.Result != nil || read.Status != api.ExecutionStatusQueued {
		t.Fatalf("customer projection leaked or changed payload: %#v", read)
	}
	if _, err := store.ExecutionByID(context.Background(), "another-account", created.ID); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("cross-account read error = %v, want ErrNotFound", err)
	}

	claim, err := store.ClaimExecution(context.Background(), "schedd-a", base.Add(time.Millisecond), time.Second)
	if err != nil {
		t.Fatalf("ClaimExecution: %v", err)
	}
	if string(claim.SealedPayload) != "sealed-source-and-input" || claim.PayloadKID != "execution-test-key" {
		t.Fatalf("claim payload = %q kid=%q", claim.SealedPayload, claim.PayloadKID)
	}
	claim.SealedPayload[0] = 'X'
	if _, err := store.ClaimExecution(context.Background(), "schedd-b", base.Add(2*time.Millisecond), time.Second); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("second claim error = %v, want ErrNotFound", err)
	}
	running, err := store.MarkExecutionRunning(context.Background(), created.ID, *claim.LeaseToken, base.Add(3*time.Millisecond))
	if err != nil {
		t.Fatalf("MarkExecutionRunning: %v", err)
	}
	if running.Status != api.ExecutionStatusRunning || running.StartedAt == nil {
		t.Fatalf("running row = %#v", running)
	}

	exitCode := 0
	completed, err := store.CompleteExecution(context.Background(), state.CompleteExecutionParams{
		ID: created.ID, LeaseToken: *claim.LeaseToken, Status: api.ExecutionStatusSucceeded,
		Result: []byte(`{"hello":"world"}`), Stdout: "ok\n", ExitCode: &exitCode,
		Usage:      api.ExecutionUsage{WallTimeMS: 3, CPUTimeMS: 2, PeakMemoryMB: 12},
		FinishedAt: base.Add(4 * time.Millisecond),
	})
	if err != nil {
		t.Fatalf("CompleteExecution: %v", err)
	}
	if !completed.Status.Terminal() || completed.LeaseToken != nil || completed.FinishedAt == nil {
		t.Fatalf("completed row = %#v", completed)
	}
	if _, ok := (*store.ExecutionPayloads())[created.ID]; ok {
		t.Fatal("terminal completion retained encrypted payload")
	}
	if _, err := store.CompleteExecution(context.Background(), state.CompleteExecutionParams{
		ID: created.ID, LeaseToken: *claim.LeaseToken, Status: api.ExecutionStatusFailed,
		FinishedAt: base.Add(5 * time.Millisecond),
	}); !errors.Is(err, state.ErrExecutionLeaseLost) {
		t.Fatalf("stale terminal rewrite error = %v, want ErrExecutionLeaseLost", err)
	}
	usage, err := store.ExecutionUsageByAccount(context.Background(), account.ID, base)
	if err != nil {
		t.Fatalf("ExecutionUsageByAccount: %v", err)
	}
	if usage.Runs != 1 || usage.WallTimeMS != 3 || usage.CPUTimeMS != 2 || usage.PeakMemoryMB != 12 ||
		usage.Succeeded != 1 || usage.Failed != 0 || usage.OutputBytes != int64(len(completed.Result)+len(completed.Stdout)) {
		t.Fatalf("execution usage = %+v, want one idempotent succeeded ledger row", usage)
	}
}

func TestMemStoreExecutionQueueViewsAndFairClaim(t *testing.T) {
	store := state.NewMemStore()
	accountA := executionTestAccount(t, store, "queue-a")
	accountB := executionTestAccount(t, store, "queue-b")
	base := time.Now().UTC().Add(time.Second)
	first, err := store.CreateExecution(context.Background(), executionTestParams(t, accountA.ID, base, 0, "a1"))
	if err != nil {
		t.Fatalf("create account A: %v", err)
	}
	if _, err := store.CreateExecution(context.Background(), executionTestParams(t, accountA.ID, base.Add(time.Millisecond), 0, "a2")); err != nil {
		t.Fatalf("create second account A: %v", err)
	}
	second, err := store.CreateExecution(context.Background(), executionTestParams(t, accountB.ID, base.Add(2*time.Millisecond), 0, "b1"))
	if err != nil {
		t.Fatalf("create account B: %v", err)
	}

	stats, err := store.ExecutionQueueStats(context.Background(), base.Add(3*time.Millisecond))
	if err != nil {
		t.Fatalf("ExecutionQueueStats: %v", err)
	}
	if stats.Queued != 3 || stats.OldestCreatedAt == nil || !stats.OldestCreatedAt.Equal(first.CreatedAt) {
		t.Fatalf("queue stats = %+v, want three rows oldest=%s", stats, first.CreatedAt)
	}
	accounts, err := store.ListExecutionQueueAccounts(context.Background(), base.Add(3*time.Millisecond), 10)
	if err != nil {
		t.Fatalf("ListExecutionQueueAccounts: %v", err)
	}
	if len(accounts) != 2 || accounts[0].AccountID >= accounts[1].AccountID {
		t.Fatalf("queue accounts = %+v, want sorted two-account view", accounts)
	}
	if accounts[0].AccountID == accountA.ID && accounts[0].Queued != 2 {
		t.Fatalf("account A queue bucket = %+v, want queued=2", accounts[0])
	}
	claim, err := store.ClaimExecutionForAccount(context.Background(), accountB.ID, "schedd", base.Add(3*time.Millisecond), time.Second)
	if err != nil {
		t.Fatalf("ClaimExecutionForAccount: %v", err)
	}
	if claim.ID != second.ID || claim.AccountID != accountB.ID {
		t.Fatalf("fair claim = %s/%s, want %s/%s", claim.ID, claim.AccountID, second.ID, accountB.ID)
	}
}

func TestMemStoreExecutionCancellationWaitsForTeardownAfterClaim(t *testing.T) {
	store := state.NewMemStore()
	account := executionTestAccount(t, store, "cancel")
	base := time.Now().UTC().Add(time.Second)

	queued, err := store.CreateExecution(context.Background(), executionTestParams(t, account.ID, base, 0, "queued-secret"))
	if err != nil {
		t.Fatalf("create queued: %v", err)
	}
	cancelled, err := store.RequestExecutionCancellation(context.Background(), account.ID, queued.ID, base.Add(time.Millisecond))
	if err != nil {
		t.Fatalf("cancel queued: %v", err)
	}
	if cancelled.Status != api.ExecutionStatusCancelled || cancelled.FinishedAt == nil {
		t.Fatalf("queued cancellation = %#v", cancelled)
	}
	if _, ok := (*store.ExecutionPayloads())[queued.ID]; ok {
		t.Fatal("queued cancellation retained payload")
	}

	active, err := store.CreateExecution(context.Background(), executionTestParams(t, account.ID, base.Add(2*time.Millisecond), 0, "active-secret"))
	if err != nil {
		t.Fatalf("create active: %v", err)
	}
	claim, err := store.ClaimExecution(context.Background(), "schedd-a", base.Add(3*time.Millisecond), time.Second)
	if err != nil {
		t.Fatalf("claim active: %v", err)
	}
	if _, err := store.MarkExecutionRunning(context.Background(), active.ID, *claim.LeaseToken, base.Add(4*time.Millisecond)); err != nil {
		t.Fatalf("mark active running: %v", err)
	}
	requested, err := store.RequestExecutionCancellation(context.Background(), account.ID, active.ID, base.Add(5*time.Millisecond))
	if err != nil {
		t.Fatalf("request running cancellation: %v", err)
	}
	if requested.Status != api.ExecutionStatusRunning || requested.CancelRequested == nil || requested.FinishedAt != nil {
		t.Fatalf("running cancellation request = %#v", requested)
	}
	if _, ok := (*store.ExecutionPayloads())[active.ID]; !ok {
		t.Fatal("running cancellation erased payload before teardown acknowledgement")
	}
	if _, err := store.CompleteExecution(context.Background(), state.CompleteExecutionParams{
		ID: active.ID, LeaseToken: *claim.LeaseToken, Status: api.ExecutionStatusSucceeded,
		Result: []byte(`{"ignored":true}`), FinishedAt: base.Add(5500 * time.Microsecond),
	}); !errors.Is(err, state.ErrExecutionInvalidTerminal) {
		t.Fatalf("success after cancellation request error = %v, want ErrExecutionInvalidTerminal", err)
	}
	completed, err := store.CompleteExecution(context.Background(), state.CompleteExecutionParams{
		ID: active.ID, LeaseToken: *claim.LeaseToken, Status: api.ExecutionStatusCancelled,
		FinishedAt: base.Add(6 * time.Millisecond),
	})
	if err != nil {
		t.Fatalf("complete cancellation: %v", err)
	}
	if completed.Status != api.ExecutionStatusCancelled {
		t.Fatalf("completed status = %q", completed.Status)
	}
	if _, ok := (*store.ExecutionPayloads())[active.ID]; ok {
		t.Fatal("acknowledged cancellation retained payload")
	}
}

func TestMemStoreExecutionAdmissionUsesStoredPlanAndCapsLeaseAtDeadline(t *testing.T) {
	store := state.NewMemStore()
	ctx := context.Background()
	free, err := store.CreateAccount(ctx, "execution-free@example.com", api.PlanFree)
	if err != nil {
		t.Fatalf("create free account: %v", err)
	}
	base := time.Now().UTC().Add(time.Second)
	if _, err := store.CreateExecution(ctx, executionTestParams(t, free.ID, base, 0, "free")); err != nil {
		t.Fatalf("free admission: %v", err)
	}
	var quota *state.ExecutionQuotaError
	if _, err := store.CreateExecution(ctx, executionTestParams(t, free.ID, base, 0, "free-second")); !errors.As(err, &quota) || quota.Limit != 1 {
		t.Fatalf("second free admission = %v, want the limit of 1", err)
	}

	hobby, err := store.CreateAccount(ctx, "execution-hobby@example.com", api.PlanHobby)
	if err != nil {
		t.Fatalf("create hobby account: %v", err)
	}
	oversized := executionTestParams(t, hobby.ID, base, 0, "oversized")
	oversized.Request.Limits.MaxOutputBytes = 4 << 20
	if _, err := store.CreateExecution(ctx, oversized); !errors.Is(err, state.ErrExecutionInvalid) {
		t.Fatalf("cross-plan envelope error = %v, want ErrExecutionInvalid", err)
	}

	created, err := store.CreateExecution(ctx, executionTestParams(t, hobby.ID, base, 100, "deadline"))
	if err != nil {
		t.Fatalf("create deadline execution: %v", err)
	}
	claim, err := store.ClaimExecutionForAccount(ctx, hobby.ID, "schedd", base.Add(10*time.Millisecond), time.Second)
	if err != nil {
		t.Fatalf("claim deadline execution: %v", err)
	}
	if claim.LeaseExpiresAt == nil || !claim.LeaseExpiresAt.Equal(created.DeadlineAt) {
		t.Fatalf("lease expiry = %v, want deadline %v", claim.LeaseExpiresAt, created.DeadlineAt)
	}
	if _, err := store.MarkExecutionRunning(ctx, created.ID, *claim.LeaseToken, created.DeadlineAt); !errors.Is(err, state.ErrExecutionLeaseLost) {
		t.Fatalf("mark running at deadline error = %v, want ErrExecutionLeaseLost", err)
	}
	sweep, err := store.SweepExecutions(ctx, created.DeadlineAt, 10)
	if err != nil {
		t.Fatalf("sweep deadline execution: %v", err)
	}
	if sweep.FinishedRestores != 1 || sweep.PayloadsDeleted != 1 {
		t.Fatalf("deadline sweep = %#v", sweep)
	}
}

func TestMemStoreExecutionSweepRecoveryNeverReplaysRunningCode(t *testing.T) {
	store := state.NewMemStore()
	account := executionTestAccount(t, store, "sweep")
	base := time.Now().UTC().Add(time.Second)

	expired, err := store.CreateExecution(context.Background(), executionTestParams(t, account.ID, base, 100, "expired"))
	if err != nil {
		t.Fatalf("create expired: %v", err)
	}
	restore, err := store.CreateExecution(context.Background(), executionTestParams(t, account.ID, base.Add(time.Millisecond), 5000, "restore"))
	if err != nil {
		t.Fatalf("create restore: %v", err)
	}
	running, err := store.CreateExecution(context.Background(), executionTestParams(t, account.ID, base.Add(2*time.Millisecond), 5000, "running"))
	if err != nil {
		t.Fatalf("create running: %v", err)
	}

	restoreClaim, err := store.ClaimExecution(context.Background(), "schedd-a", base.Add(150*time.Millisecond), 50*time.Millisecond)
	if err != nil || restoreClaim.ID != restore.ID {
		t.Fatalf("restore claim = %s, %v", restoreClaim.ID, err)
	}
	runningClaim, err := store.ClaimExecution(context.Background(), "schedd-b", base.Add(151*time.Millisecond), 50*time.Millisecond)
	if err != nil || runningClaim.ID != running.ID {
		t.Fatalf("running claim = %s, %v", runningClaim.ID, err)
	}
	if _, err := store.MarkExecutionRunning(context.Background(), running.ID, *runningClaim.LeaseToken, base.Add(152*time.Millisecond)); err != nil {
		t.Fatalf("mark running: %v", err)
	}

	sweep, err := store.SweepExecutions(context.Background(), base.Add(300*time.Millisecond), 10)
	if err != nil {
		t.Fatalf("SweepExecutions: %v", err)
	}
	if sweep.ExpiredQueued != 1 || sweep.RequeuedRestores != 1 || sweep.FinishedRuns != 1 || sweep.PayloadsDeleted != 2 {
		t.Fatalf("sweep result = %#v", sweep)
	}
	expiredRow, _ := store.ExecutionByID(context.Background(), account.ID, expired.ID)
	restoreRow, _ := store.ExecutionByID(context.Background(), account.ID, restore.ID)
	runningRow, _ := store.ExecutionByID(context.Background(), account.ID, running.ID)
	if expiredRow.Status != api.ExecutionStatusTimedOut || restoreRow.Status != api.ExecutionStatusQueued ||
		runningRow.Status != api.ExecutionStatusFailed || runningRow.FailureCode == nil || *runningRow.FailureCode != "lease_expired" {
		t.Fatalf("unexpected recovery states: expired=%q restore=%q running=%#v", expiredRow.Status, restoreRow.Status, runningRow)
	}
	if _, ok := (*store.ExecutionPayloads())[restore.ID]; !ok {
		t.Fatal("safe restore requeue lost its payload")
	}
	if _, err := store.CompleteExecution(context.Background(), state.CompleteExecutionParams{
		ID: running.ID, LeaseToken: *runningClaim.LeaseToken, Status: api.ExecutionStatusSucceeded,
		FinishedAt: base.Add(301 * time.Millisecond),
	}); !errors.Is(err, state.ErrExecutionLeaseLost) {
		t.Fatalf("expired running lease completion error = %v", err)
	}
	usage, err := store.ExecutionUsageByAccount(context.Background(), account.ID, base)
	if err != nil {
		t.Fatalf("ExecutionUsageByAccount: %v", err)
	}
	if usage.Runs != 2 || usage.TimedOut != 1 || usage.Failed != 1 || usage.Succeeded != 0 {
		t.Fatalf("sweep usage = %+v, want timed_out=1 failed=1 exactly once", usage)
	}
}
