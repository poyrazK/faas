package agents

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// agentd's side of the store (ADR-20261027090014 §1): it claims queued runs under a
// lease token and owns every later transition. Each write is fenced on the
// token, so a replica that lost its lease changes nothing.

// ErrLeaseLost means the run's lease is no longer this caller's: it expired,
// another replica holds it, or the run already left the expected state.
var ErrLeaseLost = errors.New("agents: lease lost")

// claimWindow is how many accounts with queued runs one claim looks at, so
// accounts at their concurrency limit do not hold back the ones behind them.
const claimWindow = 64

// Claim is a run agentd claimed, with the version it runs.
type Claim struct {
	RunID        string
	AccountID    string
	Plan         string
	AgentID      string
	AgentName    string
	AgentVersion int
	TenantID     string
	Prompt       *string
	Inputs       json.RawMessage
	RAMMB        int
	TimeoutSec   int
	Attempt      int
	// LostNodeID is where the run's last attempt was lost; "" for a first one.
	LostNodeID string
	Harness    Harness
	// ImageKey is the storage key of the image Gregale built for the version
	// (ADR-20261223120000 §6); "" for a preset, or when it is not stored.
	ImageKey string
	Template string
	// Integrations and AIBudgetMillicents come from the version (ADR-20261027090010
	// §7); a zero budget takes the plan's default.
	Integrations       map[string]string
	AIBudgetMillicents int64
	// MissionBudgetMillicents is what the mission had left when the run was
	// admitted for one of its tasks; 0 for every other run.
	MissionBudgetMillicents int64
	// Checkout is the tree the run asked for, if any (ADR-20261027090010 §3).
	Checkout *Checkout
	// GitHub is the issue or pull request the run is about, if any.
	GitHub *GitHubTarget
	// Trigger is what started the run.
	Trigger string
	// Source is a dev run's working files (ADR-20261223120000 §7), or the
	// files a customer sent along, which CustomerFiles names. A run has these
	// or a checkout.
	Source        *RunSource
	CustomerFiles []SentFile
	// Context is the agent context the run names, if any
	// (ADR-20261027090019 §3).
	Context    *RunContext
	LeaseToken string
	// QueuedAt is when apid queued the run. A run queued again keeps it.
	QueuedAt time.Time
	// PauseDuringModelCalls is the version's model-wait pause opt-in
	// (ADR-20261027090012 §1); a version opts out with false.
	PauseDuringModelCalls bool
	// CapabilityPolicy is the version's capability policy
	// (ADR-20261027090016 amendment 1); nil allows only the models.
	CapabilityPolicy *api.AgentCapabilityPolicy
	// RecordContent keeps the run's output text on its timeline
	// (ADR-20261222121500 amendment 1).
	RecordContent bool
	// KeepWorkspace keeps the run's workspace, and Continue is the one it
	// starts from, if any (ADR-20261223080000).
	KeepWorkspace bool
	Checkpoints   bool
	// Override is what a member of a fan-out does differently from its
	// version (ADR-20261224162000).
	Override RunOverride
	// Script is what the run follows in place of its version's harness
	// (ADR-20270101112736).
	Script *RunScript
	// EarlierTries are the candidates of an escalation that did not pass
	// before this one started (ADR-20261224162000 amendment 5).
	EarlierTries []agentfanout.EarlierTry
	// ConversationID is the conversation the run is a turn of, if any.
	ConversationID string
	// ConversationBudgetMillicents is what the conversation has left for this
	// turn, at least 1; 0 when it has no limit. ConversationFiles are the
	// files the turn gets, its own message's first (amendment 6).
	ConversationBudgetMillicents int64
	ConversationFiles            []ConversationFile
	Continue                     *Continuation
	// Memory says the version remembers (ADR-20261224201500), and Memories
	// are its most recent facts for the run's tenant.
	Memory   bool
	Memories []string
	// ResultSchema is the JSON Schema the run's result must match, and
	// Deliveries what a succeeded run delivers (ADR-20261224190100).
	ResultSchema json.RawMessage
	Deliveries   []Delivery
	// Egress is what the version may reach; nil: no network
	// (ADR-20261226200000 §6).
	Egress *api.AgentEgress
	// FixesIssue is a run whose changes to its checkout are the fix of an
	// issue (ADR-20261226173000).
	FixesIssue bool
	// CancelRequested is a run that was asked to stop before this claim.
	CancelRequested bool
}

// ClaimRun moves one queued run to starting under token: the oldest of the
// account with the fewest started runs. An account is passed over when it has
// as many live runs as maxLive returns for its plan; runs customers started
// take at most their share of it (ADR-20261222164500 §7). found is false when
// nothing is claimable.
func (s *Store) ClaimRun(ctx context.Context, owner, token string, ttl time.Duration, maxLive func(plan string) int) (Claim, bool, error) {
	return s.ClaimRunShared(ctx, owner, token, ttl, maxLive, 0)
}

// ClaimRunShared is ClaimRun for a replica that shares its slots: an account
// with maxStarted started runs is passed over, whatever its plan allows. Zero
// sets no such limit.
func (s *Store) ClaimRunShared(ctx context.Context, owner, token string, ttl time.Duration, maxLive func(plan string) int,
	maxStarted int) (claim Claim, found bool, err error) {
	var runID string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		window := sqlc.ListClaimableAgentRunAccountsParams{RetryDelaySeconds: api.AgentRunRequeueDelaySec,
			RestartDelaySeconds: api.AgentRunRestartDelaySec, MaxRows: claimWindow}
		for _, plan := range api.Plans {
			window.Plans = append(window.Plans, string(plan))
			window.CustomerMax = append(window.CustomerMax, int32(api.AgentCustomerShare(maxLive(string(plan)))))
		}
		accounts, err := s.q.ListClaimableAgentRunAccounts(ctx, tx, window)
		if err != nil {
			return fmt.Errorf("list accounts with claimable runs: %w", err)
		}
		for _, accountID := range accounts {
			room, err := s.claimable(ctx, tx, accountID, maxLive, maxStarted)
			if err != nil {
				return err
			}
			if !room.any {
				continue
			}
			head, err := s.q.ReadClaimableAgentRunHead(ctx, tx, sqlc.ReadClaimableAgentRunHeadParams{
				AccountID: accountID, CustomerRoom: room.customer, RetryDelaySeconds: api.AgentRunRequeueDelaySec,
				RestartDelaySeconds: api.AgentRunRestartDelaySec})
			if errors.Is(err, pgx.ErrNoRows) {
				continue
			}
			if err != nil {
				return fmt.Errorf("read the account's oldest queued run: %w", err)
			}
			if !room.fits(RunRAMMB(int(head.RamMb), head.Preset, room.plan)) {
				continue
			}
			n, err := s.q.StartAgentRun(ctx, tx, sqlc.StartAgentRunParams{LeaseToken: token, LeaseOwner: owner, TtlSeconds: ttl.Seconds(), RunID: head.ID})
			if err != nil {
				return fmt.Errorf("start run: %w", err)
			}
			if n == 1 {
				runID = head.ID
				// Read the claim in the same transaction: a failed read rolls
				// the lease back instead of leaving the run leased and
				// undriven until the lease expires.
				row, err := s.q.GetAgentRunClaim(ctx, tx, runID)
				if err != nil {
					return fmt.Errorf("read claimed run: %w", err)
				}
				if claim, err = claimFrom(row, token); err != nil {
					return err
				}
				if claim.Continue, err = s.continuation(ctx, tx, runID); err != nil {
					return err
				}
				if claim.Override, err = s.override(ctx, tx, runID); err != nil {
					return err
				}
				if claim.Script, err = s.runScript(ctx, tx, runID); err != nil {
					return err
				}
				if claim.Script != nil {
					// It has no conversation to recall facts in, or to go back to.
					claim.Checkpoints, claim.Memory = false, false
				}
				if claim.Override.TestCommand != "" || claim.Override.ModelsOnly {
					// A test and a judge leave nothing to go on from and
					// remember nothing, whatever their version does.
					claim.KeepWorkspace, claim.Checkpoints, claim.Memory = false, false, false
				}
				claim.KeepWorkspace = claim.KeepWorkspace || claim.Override.KeepWorkspace
				if claim.EarlierTries, err = s.earlierTries(ctx, tx, claim.AccountID, runID); err != nil {
					return err
				}
				if claim.Memory {
					if claim.Memories, err = s.recentRunMemories(ctx, tx, runID); err != nil {
						return err
					}
				}
				if claim.ConversationID != "" {
					if claim.ConversationFiles, err = s.turnFiles(ctx, tx, runID); err != nil {
						return err
					}
				}
				claim.Context, err = s.runContext(ctx, tx, runID)
				return err
			}
		}
		return nil
	})
	if err != nil || runID == "" {
		return Claim{}, false, err
	}
	return claim, true, nil
}

// QueueStats reports every account's queued runs and how long the oldest
// has waited.
func (s *Store) QueueStats(ctx context.Context) (queued int, oldest time.Duration, err error) {
	row, err := s.q.AgentRunQueueStats(ctx, s.pool)
	if err != nil {
		return 0, 0, fmt.Errorf("read queue stats: %w", err)
	}
	return int(row.Queued), time.Duration(row.OldestSeconds * float64(time.Second)), nil
}

// claimRoom is what an account may still start: any run at all, and a run a
// customer started. memoryMB is the plan RAM its live runs and sessions hold.
type claimRoom struct {
	any, customer bool
	plan          api.Plan
	memoryMB      int
}

// fits reports whether a VM of ramMB stays within the plan's memory. The
// oldest item waits for room and the account's later ones wait behind it, so
// small ones cannot keep a large one out. With nothing live any size fits:
// otherwise an item above the cap would wait forever.
func (r claimRoom) fits(ramMB int) bool {
	return memoryFits(r.plan, r.memoryMB, ramMB)
}

func memoryFits(plan api.Plan, usedMB, ramMB int) bool {
	return usedMB == 0 || usedMB+ramMB <= api.AgentRunMemoryMBPerAccount[plan.PlanIndex()]
}

// liveMemoryMB sums the plan RAM of the account's live runs and sessions.
func (s *Store) liveMemoryMB(ctx context.Context, db sqlc.DBTX, accountID string, plan api.Plan) (int, error) {
	rows, err := s.q.AccountAgentMemory(ctx, db, accountID)
	if err != nil {
		return 0, fmt.Errorf("read account memory: %w", err)
	}
	total := 0
	for _, r := range rows {
		ram := int(r.RamMb)
		if r.IsRun {
			ram = RunRAMMB(ram, r.Preset, plan)
		}
		total += ram * int(r.Vms)
	}
	return total, nil
}

// claimable takes the account's lock without waiting and checks its load.
// maxStarted bounds its started runs alone; zero does not.
func (s *Store) claimable(ctx context.Context, tx pgx.Tx, accountID string, maxLive func(string) int, maxStarted int) (claimRoom, error) {
	locked, err := s.q.TryLockAccountAgents(ctx, tx, accountID)
	if err != nil {
		return claimRoom{}, fmt.Errorf("lock account: %w", err)
	}
	if !locked {
		return claimRoom{}, nil
	}
	load, err := s.q.AccountAgentLoad(ctx, tx, accountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return claimRoom{}, nil
	}
	if err != nil {
		return claimRoom{}, fmt.Errorf("read account load: %w", err)
	}
	limit := maxLive(load.Plan)
	if int(load.Live) >= limit || maxStarted > 0 && int(load.StartedRuns) >= maxStarted {
		return claimRoom{}, nil
	}
	room := claimRoom{any: true, customer: int(load.CustomerLive) < api.AgentCustomerShare(limit), plan: api.Plan(load.Plan)}
	if !room.plan.Valid() {
		return claimRoom{}, nil
	}
	room.memoryMB, err = s.liveMemoryMB(ctx, tx, accountID, room.plan)
	return room, err
}

// MarkRunning records the placement and the run's model spend cap, and moves
// the run to running: from here a lost lease fails or restarts the run
// (RestartRun) instead of only queueing it again. The AI gateway enforces the cap (ADR-20261027090010 §7).
func (s *Store) MarkRunning(ctx context.Context, runID, token, nodeID, instanceID string, aiBudgetMillicents int64) error {
	return s.MarkRunningCredited(ctx, runID, token, nodeID, instanceID, aiBudgetMillicents, 0)
}

// MarkRunningCredited is MarkRunning for a run whose deadline may grow by
// up to creditMaxSec of approval waits (ADR-20261027090016 amendment 3).
// outboundd reads the cap for an approval's expiry.
func (s *Store) MarkRunningCredited(ctx context.Context, runID, token, nodeID, instanceID string, aiBudgetMillicents int64, creditMaxSec int) error {
	if aiBudgetMillicents < 1 {
		return fmt.Errorf("agents: run %s needs a positive model spend cap", runID)
	}
	if creditMaxSec < 0 || creditMaxSec > api.AgentRunApprovalCreditMaxSec {
		return fmt.Errorf("agents: run %s deadline credit %d s is out of range", runID, creditMaxSec)
	}
	n, err := s.q.MarkAgentRunRunning(ctx, s.pool, sqlc.MarkAgentRunRunningParams{NodeID: nodeID, InstanceID: instanceID,
		AiBudgetMillicents: aiBudgetMillicents, DeadlineCreditMaxSec: int32(creditMaxSec), RunID: runID, LeaseToken: token})
	return fenced(n, err, "mark run running")
}

// approvalWaitsMax bounds the waits one credit read sums. A run holds at
// most AgentRunApprovalsPendingMax at a time; past this many in its life it
// earns no more credit, which only shortens its deadline.
const approvalWaitsMax = 500

// RunApprovalCredit is the wall time during which at least one of the run's
// approvals waited, overlapping waits counted once (ADR-20261027090016
// amendment 3). The caller caps it. A lost lease reads as no waits.
func (s *Store) RunApprovalCredit(ctx context.Context, runID, token string) (time.Duration, error) {
	rows, err := s.q.ListAgentRunApprovalWaits(ctx, s.pool, sqlc.ListAgentRunApprovalWaitsParams{RunID: runID, LeaseToken: token,
		MaxRows: approvalWaitsMax})
	if err != nil {
		return 0, fmt.Errorf("read agent run approval waits: %w", err)
	}
	waits := make([][2]time.Time, 0, len(rows))
	for _, r := range rows {
		waits = append(waits, [2]time.Time{r.CreatedAt.Time, r.EndedAt.Time})
	}
	return unionDuration(waits), nil
}

// unionDuration sums the intervals' union. waits is sorted by start.
func unionDuration(waits [][2]time.Time) time.Duration {
	var total time.Duration
	var start, end time.Time
	for i, w := range waits {
		if !w[1].After(w[0]) {
			continue
		}
		switch {
		case i == 0 || start.IsZero():
			start, end = w[0], w[1]
		case w[0].After(end):
			total += end.Sub(start)
			start, end = w[0], w[1]
		case w[1].After(end):
			end = w[1]
		}
	}
	if !start.IsZero() {
		total += end.Sub(start)
	}
	return total
}

// RecordBoot records how long the VM took to boot.
func (s *Store) RecordBoot(ctx context.Context, runID, token string, boot time.Duration) error {
	n, err := s.q.RecordAgentRunBoot(ctx, s.pool, sqlc.RecordAgentRunBootParams{BootMs: int32(boot.Milliseconds()), RunID: runID, LeaseToken: token})
	return fenced(n, err, "record boot")
}

// Usage is vmmd's measured memory of a run VM (ADR-20261027090011, rollout
// step 2): recorded, not billed. MB is MiB; the MBMillis fields sum
// MB × milliseconds.
type Usage struct {
	Method, Samples, ExpectedSamples int
	MeasuredMillis, PausedMillis     int64
	// PrivateMBMillis covers the sampled intervals, UnpausedPrivateMBMillis
	// their unpaused time, and BillableMBMillis that time at the ADR's floor
	// and per-VM overhead.
	PrivateMBMillis, UnpausedPrivateMBMillis, BillableMBMillis int64
	PeakPrivateMB                                              int64
	ColdBoot                                                   bool
}

var errUsageRange = errors.New("agents: usage out of range")

// RecordUsage records a running run's usage while the lease is held. Only
// the first record of a run is kept; a repeat reads as ErrLeaseLost.
func (s *Store) RecordUsage(ctx context.Context, runID, token string, u Usage) error {
	n, err := s.insertUsage(ctx, s.pool, runID, token, u)
	return fenced(n, err, "record usage")
}

// recordLateUsage stores usage with a run's end. Usage the table refuses is
// dropped: it must not keep a run from finishing. An earlier record stays.
func (s *Store) recordLateUsage(ctx context.Context, tx pgx.Tx, runID, token string, u *Usage) error {
	if u == nil {
		return nil
	}
	err := pgx.BeginFunc(ctx, tx, func(tx pgx.Tx) error {
		_, err := s.insertUsage(ctx, tx, runID, token, *u)
		return err
	})
	var refused *pgconn.PgError
	if errors.Is(err, errUsageRange) || errors.As(err, &refused) && refused.Code == "23514" {
		return nil
	}
	if err != nil {
		return fmt.Errorf("record usage at finish: %w", err)
	}
	return nil
}

func (s *Store) insertUsage(ctx context.Context, db sqlc.DBTX, runID, token string, u Usage) (int64, error) {
	if u.Method < 1 || u.Method > math.MaxInt16 || u.Samples < 0 || u.ExpectedSamples > math.MaxInt32 {
		return 0, fmt.Errorf("%w: method %d, %d samples", errUsageRange, u.Method, u.ExpectedSamples)
	}
	return s.q.RecordAgentRunUsage(ctx, db, sqlc.RecordAgentRunUsageParams{Method: int16(u.Method), Samples: int32(u.Samples),
		ExpectedSamples: int32(u.ExpectedSamples), MeasuredMs: u.MeasuredMillis, PausedMs: u.PausedMillis, PrivateMbMs: u.PrivateMBMillis,
		UnpausedPrivateMbMs: u.UnpausedPrivateMBMillis, BillableMbMs: u.BillableMBMillis, PeakPrivateMb: u.PeakPrivateMB,
		ColdBoot: u.ColdBoot, RunID: runID, LeaseToken: token})
}

// Usage returns a run's recorded usage; found is false when none was.
func (s *Store) Usage(ctx context.Context, accountID, runID string) (u Usage, found bool, err error) {
	row, err := s.q.GetAgentRunUsage(ctx, s.pool, sqlc.GetAgentRunUsageParams{RunID: runID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Usage{}, false, nil
	}
	if err != nil {
		return Usage{}, false, fmt.Errorf("get usage: %w", err)
	}
	return Usage{Method: int(row.Method), Samples: int(row.Samples), ExpectedSamples: int(row.ExpectedSamples),
		MeasuredMillis: row.MeasuredMs, PausedMillis: row.PausedMs, PrivateMBMillis: row.PrivateMbMs,
		UnpausedPrivateMBMillis: row.UnpausedPrivateMbMs, BillableMBMillis: row.BillableMbMs, PeakPrivateMB: row.PeakPrivateMb,
		ColdBoot: row.ColdBoot}, true, nil
}

// VersionPeak is the p95 private peak (MB) of a version's last
// api.AgentSizeHistoryWindowRuns measured runs of one input class (with or
// without a checkout), and how many runs it read (ADR-20261027090015 §3).
// Runs missing more than api.AgentSizeHistoryMaxGapPercent of their samples
// are left out.
func (s *Store) VersionPeak(ctx context.Context, accountID, agentID string, version int, checkout bool) (peakMB, runs int, err error) {
	row, err := s.q.AgentVersionPrivatePeak(ctx, s.pool, sqlc.AgentVersionPrivatePeakParams{AccountID: accountID, AgentID: agentID,
		AgentVersion: int32(version), Checkout: checkout, MaxGapPercent: api.AgentSizeHistoryMaxGapPercent,
		WindowRuns: api.AgentSizeHistoryWindowRuns})
	if err != nil {
		return 0, 0, fmt.Errorf("version peak: %w", err)
	}
	return int(row.PeakMb), int(row.Runs), nil
}

// Renew extends the lease and reports whether a cancel was requested.
func (s *Store) Renew(ctx context.Context, runID, token string, ttl time.Duration) (cancelRequested bool, err error) {
	cancelRequested, err = s.q.RenewAgentRunLease(ctx, s.pool, sqlc.RenewAgentRunLeaseParams{TtlSeconds: ttl.Seconds(), RunID: runID, LeaseToken: token})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrLeaseLost
	}
	if err != nil {
		return false, fmt.Errorf("renew lease: %w", err)
	}
	return cancelRequested, nil
}

// Requeue returns a starting run, which reached no VM, to the queue.
func (s *Store) Requeue(ctx context.Context, runID, token string) error {
	n, err := s.q.RequeueAgentRun(ctx, s.pool, sqlc.RequeueAgentRunParams{RunID: runID, LeaseToken: token})
	return fenced(n, err, "requeue run")
}

// OutputFile is one output file's manifest entry.
type OutputFile struct {
	Name   string `json:"name"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
	// Key names the file's contents in the artifact store; empty when the
	// replica that finished the run kept no contents.
	Key string `json:"key,omitempty"`
}

// Finish is a run's terminal record.
type Finish struct {
	// ScriptStep is the step at which the run's script stopped, with the
	// outcome script_stopped.
	ScriptStep     string
	State          string
	OutcomeCode    string
	OutcomeMessage string
	ExitCode       *int
	Signal         *int
	Result         json.RawMessage
	Files          []OutputFile
	LogTail        string
	LogTruncated   bool
	// DeliveriesOff marks a replica that cannot deliver: a succeeded run's
	// declared deliveries fail at once instead of waiting their window.
	DeliveriesOff bool
	// OutcomeChecks runs the version's outcome checks (ADR-20261225110748).
	// Without it a run that has any shows them skipped.
	OutcomeChecks bool
	// Workspace is what the run left for a follow-up; nil records nothing.
	Workspace *SavedWorkspace
	// Reply is what the harness answered, when the run is a conversation's
	// turn (ADR-20261224213000).
	Reply Reply
	// Usage is measured usage RecordUsage could not store; nil records
	// nothing. A sold run is charged for its memory by it.
	Usage *Usage
}

// FinishRun records a terminal state and the run's outputs in one
// transaction, fenced on the lease. A run that succeeded and declares
// outcome checks or deliveries moves to verifying or delivering instead, and
// ends with those.
func (s *Store) FinishRun(ctx context.Context, accountID, runID, token string, f Finish) error {
	if !terminalState(f.State) {
		return fmt.Errorf("agents: %q is not a terminal state", f.State)
	}
	outputs, err := outputRow(accountID, runID, f)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.recordLateUsage(ctx, tx, runID, token, f.Usage); err != nil {
			return err
		}
		if err := s.recordWorkspace(ctx, tx, accountID, runID, f.State == StateSucceeded, f.Workspace); err != nil {
			return err
		}
		// A member of a fan-out delivers nothing: the winner's outputs are
		// delivered by the run that fanned out.
		member, err := s.member(ctx, tx, runID)
		if err != nil {
			return err
		}
		if member == nil {
			delivering, err := s.beginDelivering(ctx, tx, accountID, runID, f, outputs, enterRun{
				verifying: func() (int64, error) {
					return s.q.EnterAgentRunVerifying(ctx, tx, sqlc.EnterAgentRunVerifyingParams{ExitCode: optPtrInt(f.ExitCode),
						Signal: optPtrInt(f.Signal), RunID: runID, LeaseToken: token})
				},
				delivering: func() (int64, error) {
					return s.q.EnterAgentRunDelivering(ctx, tx, sqlc.EnterAgentRunDeliveringParams{ExitCode: optPtrInt(f.ExitCode),
						Signal: optPtrInt(f.Signal), RunID: runID, LeaseToken: token})
				},
			})
			if err != nil || delivering {
				return err
			}
		}
		if err := s.explainGatewayStop(ctx, tx, runID, &f); err != nil {
			return err
		}
		n, err := s.q.FinishAgentRun(ctx, tx, sqlc.FinishAgentRunParams{State: f.State, OutcomeCode: optText(f.OutcomeCode),
			OutcomeMessage: optText(truncateMessage(f.OutcomeMessage)), ExitCode: optPtrInt(f.ExitCode), Signal: optPtrInt(f.Signal), RunID: runID, LeaseToken: token})
		if err := fenced(n, err, "finish run"); err != nil {
			return err
		}
		if err := s.recordScriptStop(ctx, tx, runID, f); err != nil {
			return err
		}
		if err := s.saveReply(ctx, tx, runID, f.Reply); err != nil {
			return err
		}
		if err := s.q.InsertAgentRunOutputs(ctx, tx, outputs); err != nil {
			return fmt.Errorf("store outputs: %w", err)
		}
		return s.notifyFinished(ctx, tx, accountID, runID)
	})
}

// notifyFinished fans agent_run.finished out to the account's subscribed
// receivers in the finishing transaction, so a finished run is always
// announced and never twice (ADR-20261027090010 §8). It reads what it announces from
// the transaction: the run, its outputs and its deliveries. A member of a
// fan-out is not announced; the run that fanned out is.
func (s *Store) notifyFinished(ctx context.Context, tx pgx.Tx, accountID, runID string) error {
	if member, err := s.member(ctx, tx, runID); err != nil || member != nil {
		return err
	}
	// Every way a run ends comes here, so a conversation's turn always gets
	// a reply; one without text when none was saved.
	if err := s.saveReply(ctx, tx, runID, Reply{}); err != nil {
		return err
	}
	row, err := s.q.GetAgentRun(ctx, tx, sqlc.GetAgentRunParams{RunID: runID, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("read finished run: %w", err)
	}
	if err := s.q.InsertAgentRunMemoryJob(ctx, tx, runID); err != nil {
		return fmt.Errorf("queue the run's memory: %w", err)
	}
	if err := s.q.InsertAgentRunGrading(ctx, tx, runID); err != nil {
		return fmt.Errorf("queue the run's grading: %w", err)
	}
	run := runFrom(row)
	payload := api.AgentRunFinishedWebhookPayload{RunID: run.ID, Agent: run.AgentName, AgentID: run.AgentID,
		AgentVersion: run.AgentVersion, Tenant: run.TenantID, Trigger: run.Trigger, State: run.State, ExitCode: run.ExitCode,
		NoResult: run.NoResult}
	if run.FinishedAt != nil {
		payload.FinishedAt = *run.FinishedAt
	}
	if run.OutcomeCode != "" {
		payload.Outcome = &api.AgentRunOutcome{Code: run.OutcomeCode, Message: run.OutcomeMessage}
	}
	out, err := s.outputs(ctx, tx, accountID, runID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	payload.LogTruncated = out.LogTruncated
	// Only a succeeded run delivers its result (ADR-20261027090010 §8); any other end
	// is announced with its state and outcome alone.
	if run.State == StateSucceeded {
		payload.Result, payload.ResultOmitted, payload.Files = announcedOutputs(out)
	}
	if payload.Deliveries, err = s.runDeliveries(ctx, tx, accountID, runID); err != nil {
		return err
	}
	if payload.OutcomeChecks, err = s.runOutcomeChecks(ctx, tx, accountID, runID); err != nil {
		return err
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode run webhook: %w", err)
	}
	if _, err := s.q.InsertAgentRunFinishedDeliveries(ctx, tx, sqlc.InsertAgentRunFinishedDeliveriesParams{Payload: body, RunID: runID,
		AccountID: accountID}); err != nil {
		return fmt.Errorf("queue run webhooks: %w", err)
	}
	if err := s.announceReply(ctx, tx, accountID, runID); err != nil {
		return err
	}
	return s.announceCustomerRun(ctx, tx, accountID, run, payload.FinishedAt, out)
}

// announcedOutputs is what an event holds of a run's outputs. A result too
// large for one is left out, and omitted says so.
func announcedOutputs(out Outputs) (result json.RawMessage, omitted bool, files []api.AgentOutputFile) {
	if omitted = len(out.Result) > api.AgentRunWebhookResultMaxBytes; !omitted && len(out.Result) > 0 {
		result = out.Result
	}
	for _, file := range out.Files {
		files = append(files, api.AgentOutputFile{Name: file.Name, Size: file.Size, SHA256: file.SHA256})
	}
	return result, omitted, files
}

// Reasons a run's attempt was lost (ADR-20261224110000).
const (
	LostTransport = "transport_failed"
	LostLease     = "lease_lost"
)

// Expired is what ExpireLeases did.
type Expired struct {
	Requeued  int64 // starting runs, which reached no VM
	Restarted int64 // running runs, queued as their next attempt
	Failed    int64
}

// ExpireLeases queues expired starting runs again. An expired running run
// restarts if it has not acted outside its VM and has an attempt left of
// maxAttempts, and fails otherwise. maxAttempts 1 restarts none.
func (s *Store) ExpireLeases(ctx context.Context, maxAttempts int) (Expired, error) {
	requeued, err := s.q.RequeueExpiredStartingAgentRuns(ctx, s.pool)
	if err != nil {
		return Expired{}, fmt.Errorf("requeue expired runs: %w", err)
	}
	out := Expired{Requeued: requeued}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := s.q.LockExpiredRunningAgentRuns(ctx, tx)
		if err != nil {
			return fmt.Errorf("lock expired runs: %w", err)
		}
		for _, row := range rows {
			restarted, err := s.restart(ctx, tx, row.AccountID, row.ID, LostLease, maxAttempts)
			if err != nil {
				return err
			}
			if restarted {
				out.Restarted++
				continue
			}
			if _, err := s.q.FailExpiredAgentRun(ctx, tx, row.ID); err != nil {
				return fmt.Errorf("fail expired run: %w", err)
			}
			if err := s.notifyFinished(ctx, tx, row.AccountID, row.ID); err != nil {
				return err
			}
			out.Failed++
		}
		return nil
	})
	if err != nil {
		return Expired{Requeued: requeued}, err
	}
	return out, s.closeStaleCallerCalls(ctx)
}

// RestartRun queues a running run whose machine was lost as its next
// attempt, fenced on the lease. It reports false, and changes nothing, for a
// run that must fail instead: it may have acted outside its VM, was
// cancelled, or has used its maxAttempts.
func (s *Store) RestartRun(ctx context.Context, runID, token, reason string, maxAttempts int) (restarted bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		accountID, err := s.q.LockLeasedAgentRun(ctx, tx, sqlc.LockLeasedAgentRunParams{RunID: runID, LeaseToken: token})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrLeaseLost
		}
		if err != nil {
			return fmt.Errorf("lock lost run: %w", err)
		}
		restarted, err = s.restart(ctx, tx, accountID, runID, reason, maxAttempts)
		return err
	})
	return restarted && err == nil, err
}

// restart moves a locked running run to its next attempt when it may, and
// clears what the lost attempt left open.
func (s *Store) restart(ctx context.Context, tx pgx.Tx, accountID, runID, reason string, maxAttempts int) (bool, error) {
	attempt, err := s.q.RestartAgentRun(ctx, tx, sqlc.RestartAgentRunParams{RunID: runID, MaxAttempts: int32(maxAttempts),
		RestartDelaySeconds: api.AgentRunRestartDelaySec})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("restart run: %w", err)
	}
	if err := s.q.ReleaseAgentRunApprovals(ctx, tx, runID); err != nil {
		return false, fmt.Errorf("release the lost attempt's approvals: %w", err)
	}
	if err := s.q.CloseAgentRunCallerCalls(ctx, tx, runID); err != nil {
		return false, fmt.Errorf("close the lost attempt's tool calls: %w", err)
	}
	if err := s.q.DropAgentRunUsage(ctx, tx, runID); err != nil {
		return false, fmt.Errorf("drop the lost attempt's usage: %w", err)
	}
	if err := s.q.DeleteAgentConversationDraft(ctx, tx, runID); err != nil {
		return false, fmt.Errorf("drop the lost attempt's live text: %w", err)
	}
	if err := s.q.ExpireAgentRunCheckpoints(ctx, tx, runID); err != nil {
		return false, fmt.Errorf("expire the lost attempt's checkpoints: %w", err)
	}
	if err := s.q.AppendAgentRunRestartEvent(ctx, tx, sqlc.AppendAgentRunRestartEventParams{RunID: runID, AccountID: accountID,
		Attempt: attempt, Reason: reason}); err != nil {
		return false, fmt.Errorf("record the restart: %w", err)
	}
	return true, nil
}

// CancelSuspendedTenantRuns cancels the queued runs of suspended platform
// tenants (ADR-20261222164500 §2) and announces each end.
func (s *Store) CancelSuspendedTenantRuns(ctx context.Context) (cancelled int64, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		rows, err := s.q.CancelSuspendedTenantAgentRuns(ctx, tx)
		if err != nil {
			return fmt.Errorf("cancel suspended tenants' runs: %w", err)
		}
		for _, row := range rows {
			if err := s.notifyFinished(ctx, tx, row.AccountID, row.ID); err != nil {
				return err
			}
		}
		cancelled = int64(len(rows))
		return nil
	})
	if err != nil {
		return 0, err
	}
	return cancelled, nil
}

// Outputs is a finished run's stored outputs and its deliveries.
type Outputs struct {
	Result       json.RawMessage
	Files        []OutputFile
	LogTail      string
	LogTruncated bool
	Deliveries   []api.AgentRunDelivery
}

// RunOutputs reads a finished run's outputs and deliveries.
func (s *Store) RunOutputs(ctx context.Context, accountID, runID string) (Outputs, error) {
	if !isUUID(runID) {
		return Outputs{}, ErrNotFound
	}
	out, err := s.outputs(ctx, s.pool, accountID, runID)
	if err != nil {
		return Outputs{}, err
	}
	out.Deliveries, err = s.runDeliveries(ctx, s.pool, accountID, runID)
	return out, err
}

func (s *Store) outputs(ctx context.Context, db sqlc.DBTX, accountID, runID string) (Outputs, error) {
	row, err := s.q.GetAgentRunOutputs(ctx, db, sqlc.GetAgentRunOutputsParams{RunID: runID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return Outputs{}, ErrNotFound
	}
	if err != nil {
		return Outputs{}, fmt.Errorf("read outputs: %w", err)
	}
	out := Outputs{Result: row.Result, LogTail: row.LogTail, LogTruncated: row.LogTruncated}
	if err := json.Unmarshal(row.Files, &out.Files); err != nil {
		return Outputs{}, fmt.Errorf("decode output files: %w", err)
	}
	return out, nil
}

func claimFrom(row sqlc.GetAgentRunClaimRow, token string) (Claim, error) {
	var models, integrations map[string]string
	if err := json.Unmarshal(row.HarnessModels, &models); err != nil {
		return Claim{}, fmt.Errorf("decode harness models: %w", err)
	}
	if err := json.Unmarshal(row.ModelIntegrations, &integrations); err != nil {
		return Claim{}, fmt.Errorf("decode model integrations: %w", err)
	}
	c := Claim{RunID: row.ID, AccountID: row.AccountID, Plan: row.Plan, AgentID: row.AgentID, AgentName: row.AgentName,
		AgentVersion: int(row.AgentVersion), TenantID: row.TenantID, Inputs: row.Inputs, RAMMB: int(row.RamMb.Int32),
		TimeoutSec: int(row.TimeoutSec), Attempt: int(row.Attempt), LostNodeID: row.LostNodeID, Template: row.PromptTemplate, LeaseToken: token,
		Integrations: nilIfEmpty(integrations), AIBudgetMillicents: row.AiBudgetMillicents.Int64, MissionBudgetMillicents: row.MissionBudgetMillicents,
		Checkout: checkoutFrom(row.CheckoutRepository, row.CheckoutCommit, row.CheckoutInstallationID),
		Harness:  Harness{Preset: row.HarnessPreset.String, Image: row.HarnessImage.String, Run: row.HarnessRun, Models: models},
		Trigger:  row.Trigger,
		ImageKey: row.ImageKey, QueuedAt: row.QueuedAt.Time, PauseDuringModelCalls: row.PauseDuringModelCalls,
		RecordContent: row.RecordContent, KeepWorkspace: row.KeepWorkspace, Checkpoints: row.Checkpoints, Memory: row.HasMemory, ConversationID: row.ConversationID, ConversationBudgetMillicents: row.ConversationBudgetMillicents, CancelRequested: row.CancelRequested, FixesIssue: row.FixesIssue, ResultSchema: compactJSON(row.ResultSchema)}
	if row.RequestedAiBudgetMillicents.Valid {
		c.AIBudgetMillicents = row.RequestedAiBudgetMillicents.Int64
	}
	if err := json.Unmarshal(row.Deliveries, &c.Deliveries); err != nil {
		return Claim{}, fmt.Errorf("decode deliveries: %w", err)
	}
	if row.GithubRepository.Valid {
		c.GitHub = &GitHubTarget{Repository: row.GithubRepository.String, Number: row.GithubNumber.Int64,
			InstallationID: row.GithubInstallationID.Int64}
	} else {
		// A team that no pull request started skips these.
		c.Deliveries = slices.DeleteFunc(c.Deliveries, func(d Delivery) bool { return api.AgentDeliveryNeedsGitHubTarget(d.Type) })
	}
	if c.Checkout == nil {
		c.Deliveries = slices.DeleteFunc(c.Deliveries, func(d Delivery) bool { return d.Type == api.AgentDeliveryGitHubPullRequest })
	}
	if row.SourceSha256.Valid {
		c.Source = &RunSource{SHA256: row.SourceSha256.String, Bytes: row.SourceBytes.Int64}
	}
	var err error
	if c.CustomerFiles, err = sentFiles(row.CustomerFiles); err != nil {
		return Claim{}, err
	}
	if row.Prompt.Valid {
		prompt := row.Prompt.String
		c.Prompt = &prompt
	}
	if len(row.CapabilityPolicy) > 0 {
		c.CapabilityPolicy = &api.AgentCapabilityPolicy{}
		if err := json.Unmarshal(row.CapabilityPolicy, c.CapabilityPolicy); err != nil {
			return Claim{}, fmt.Errorf("decode capability policy: %w", err)
		}
	}
	if c.Egress, err = decodeEgress(row.Egress); err != nil {
		return Claim{}, err
	}
	return c, nil
}

func fenced(n int64, err error, op string) error {
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n != 1 {
		return ErrLeaseLost
	}
	return nil
}

func terminalState(state string) bool {
	return Run{State: state}.Terminal()
}

func nonNilFiles(files []OutputFile) []OutputFile {
	if files == nil {
		return []OutputFile{}
	}
	return files
}

func optPtrInt(n *int) pgtype.Int4 {
	if n == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*n), Valid: true}
}

// compactJSON undoes the spaces jsonb adds, which could take a document over
// the size it was accepted at.
func compactJSON(raw []byte) json.RawMessage {
	var buf bytes.Buffer
	if len(raw) == 0 || json.Compact(&buf, raw) != nil {
		return raw
	}
	return buf.Bytes()
}
