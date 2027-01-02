// Package agentd runs agent runs (ADR-20261027090010 §4-§6, ADR-20261027090014 §1). Replicas
// claim queued runs with FOR UPDATE SKIP LOCKED under lease tokens, so no
// leader is needed; each claimed run goes to a schedd's RunAgent stream,
// which admits it on the agent pool and runs it through vmmd. agentd owns
// every agent_runs transition after queued and never touches instances or
// Firecracker.
package agentd

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/agentimage"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Store is the agent_runs surface agentd writes; *agentstore.Store
// implements it.
type Store interface {
	ClaimRunShared(ctx context.Context, owner, token string, ttl time.Duration, maxLive func(plan string) int, maxStarted int) (agentstore.Claim, bool, error)
	MarkRunning(ctx context.Context, runID, token, nodeID, instanceID string, aiBudgetMillicents int64) error
	RecordBoot(ctx context.Context, runID, token string, boot time.Duration) error
	RecordUsage(ctx context.Context, runID, token string, u agentstore.Usage) error
	VersionPeak(ctx context.Context, accountID, agentID string, version int, checkout bool) (peakMB, runs int, err error)
	Renew(ctx context.Context, runID, token string, ttl time.Duration) (bool, error)
	Requeue(ctx context.Context, runID, token string) error
	PinCheckout(ctx context.Context, runID, token, commit string) (string, error)
	DropIssueSource(ctx context.Context, runID, token string) (inputs json.RawMessage, ok bool, err error)
	FinishRun(ctx context.Context, accountID, runID, token string, f agentstore.Finish) error
	SettleVerifyingRuns(ctx context.Context, limit int, deliveriesOff bool) ([]agentstore.VerifiedRun, error)
	ExpireLeases(ctx context.Context, maxAttempts int) (agentstore.Expired, error)
	RestartRun(ctx context.Context, runID, token, reason string, maxAttempts int) (bool, error)
	CancelSuspendedTenantRuns(ctx context.Context) (int64, error)
	QueueStats(ctx context.Context) (int, time.Duration, error)
	RecordOutput(ctx context.Context, accountID, runID, token string, n int64, text agentcontent.Part) error
	PruneTimelines(ctx context.Context) (int64, error)
}

// Schedd opens RunAgent streams; scheddpb.ScheddClient implements it.
type Schedd interface {
	RunAgent(ctx context.Context, opts ...grpc.CallOption) (grpc.BidiStreamingClient[scheddpb.AgentRunRequest, scheddpb.AgentRunEvent], error)
}

// Config tunes one replica.
type Config struct {
	// Owner names this replica in lease_owner.
	Owner string
	// LeaseTTL bounds how long a run outlives a replica that stopped
	// renewing; renewals come every third of it.
	LeaseTTL time.Duration
	// Concurrency bounds the runs this replica drives at once.
	Concurrency int
	// PollInterval is the wait after an empty claim or a capacity refusal.
	PollInterval time.Duration
	// SweepInterval is how often expired leases are handled.
	SweepInterval time.Duration
	// ApprovalDeadlineCredit lets a run's deadline grow while its approvals
	// wait (ADR-20261027090016 amendment 3). It stays off until every node
	// runs a guest that accepts the higher timeout ceiling.
	ApprovalDeadlineCredit bool
	// PartialOutputs keeps what a run that did not succeed left in output/
	// (ADR-20261027090010 amendment 2). It stays off until every node's
	// schedd, vmmd and guest know the request field.
	PartialOutputs bool
	// Checkpoints takes a run's checkpoints when its version asks for them
	// (ADR-20261224211500). It needs kept workspaces, and stays off until
	// every node's schedd, vmmd and guest know the request field.
	Checkpoints bool
	// SaveSinceCheckout has a run that started from a commit save only what
	// changed since (ADR-20261224211500 amendment 3). It stays off until every
	// node's schedd, vmmd and guest know the request field of a run that goes
	// on from such files.
	SaveSinceCheckout bool
	// RunResults lets a preset's agent fix a result its schema refuses, and
	// collects a checkout's changes for a pull request (ADR-20261224190100).
	// It stays off for the same reason.
	RunResults bool
	// RunHandover hands the running runs of a replica that stops to the next
	// one (ADR-20261225190100). It stays off until schedd knows the frames.
	RunHandover bool
	// OutcomeChecks holds a succeeded run in verifying until its version's
	// outcome checks have ended (ADR-20261225110748). It stays off until every
	// apid runs the checks and knows the state.
	OutcomeChecks bool
	// Memory tells runs of versions with memory what earlier runs learned
	// (ADR-20261224201500).
	Memory bool
	// CreditPoll is how often a credited run's approval waits are read;
	// zero: AgentRunApprovalCreditPollSec.
	CreditPoll time.Duration
	// RestartLostRuns starts a run again, up to api.AgentRunAttemptsMax
	// attempts, when its machine was lost before it acted outside its VM
	// (ADR-20261224110000). It stays off until every outboundd counts the
	// calls that only read.
	RestartLostRuns bool
}

// maxAttempts is how many times one run may start on a machine.
func (c Config) maxAttempts() int {
	if c.RestartLostRuns {
		return api.AgentRunAttemptsMax
	}
	return 1
}

func (c Config) withDefaults() Config {
	if c.Owner == "" {
		c.Owner = "agentd"
	}
	if c.LeaseTTL <= 0 {
		c.LeaseTTL = 30 * time.Second
	}
	if c.Concurrency <= 0 {
		c.Concurrency = 8
	}
	if c.PollInterval <= 0 {
		c.PollInterval = time.Second
	}
	if c.SweepInterval <= 0 {
		c.SweepInterval = 10 * time.Second
	}
	return c
}

// logTailBytes is how much of a run's output is kept with its outputs.
const logTailBytes = 64 << 10

// recvMaxBytes bounds one schedd event; the result carries inline outputs.
const recvMaxBytes = (api.AgentRunOutputFilesMaxBytes+agentrunproto.MaxResultBytes)*4/3 + 1<<20

// Agentd is one replica.
type Agentd struct {
	store     Store
	schedd    Schedd
	cfg       Config
	log       *slog.Logger
	checkouts *Checkouts
	// pullRequests is nil on a replica without githubd.
	pullRequests PullRequests
	contexts     RunContextStore
	deliverer    *Deliverer
	outputs      *OutputFiles
	workspaces   *Workspaces
	// workspaceCleanup deletes expired workspaces.
	workspaceCleanup *workspaceCleanup
	conversations    *conversations
	metrics          *Metrics
	runSecrets       RunSecrets
	cancels          runCancels

	mu           sync.Mutex
	backoffUntil time.Time
}

// New returns a replica.
func New(store Store, schedd Schedd, cfg Config, log *slog.Logger) *Agentd {
	if log == nil {
		log = slog.Default()
	}
	return &Agentd{store: store, schedd: schedd, cfg: cfg.withDefaults(), log: log}
}

// WithCheckouts lets the replica prepare runs' checkouts (ADR-20261027090010 §3).
// Without it a run that asks for one fails with checkout_failed.
func (a *Agentd) WithCheckouts(c *Checkouts) *Agentd {
	a.checkouts = c
	return a
}

// RunContextStore pins the context version a run's VM gets;
// *agentcontexts.Store implements it.
type RunContextStore interface {
	PinRunContext(ctx context.Context, accountID, runID string) (agentcontexts.RunImages, error)
}

// WithRunContexts lets the replica start runs that name an agent context
// (ADR-20261027090019 §3). Without it such a run fails with
// context_unavailable.
func (a *Agentd) WithRunContexts(s RunContextStore) *Agentd {
	a.contexts = s
	return a
}

// outcomeContextUnavailable: the run's context has no ready version, or
// this deployment does not attach contexts.
const outcomeContextUnavailable = "context_unavailable"

// pinContext pins the run's context version and returns its image keys. ok
// is false when the run was finished or queued again here.
func (a *Agentd) pinContext(ctx context.Context, claim agentstore.Claim, req *agentrunproto.Request) (images agentcontexts.RunImages, ok bool) {
	fail := func(msg string) {
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: outcomeContextUnavailable, OutcomeMessage: msg})
	}
	if claim.Checkout != nil {
		fail("a run takes a context or a checkout, not both")
		return agentcontexts.RunImages{}, false
	}
	if a.contexts == nil {
		fail("agent contexts are not attached to runs on this deployment")
		return agentcontexts.RunImages{}, false
	}
	images, err := a.contexts.PinRunContext(ctx, claim.AccountID, claim.RunID)
	switch {
	case errors.Is(err, agentcontexts.ErrRunContextUnavailable):
		fail(fmt.Sprintf("context %s has no ready version to attach; build it and run again", claim.Context.Name))
		return agentcontexts.RunImages{}, false
	case err != nil:
		a.requeue(ctx, claim, err)
		return agentcontexts.RunImages{}, false
	}
	req.Context = &agentrunproto.Context{Deps: images.DepsKey != "", Packages: images.PkgKey != ""}
	if err := req.Validate(); err != nil {
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: "invalid_run", OutcomeMessage: err.Error()})
		return agentcontexts.RunImages{}, false
	}
	return images, true
}

// WithOutputFiles keeps succeeded runs' output file contents (ADR-20261027090010 §3).
// Without it only their manifest is kept.
func (a *Agentd) WithOutputFiles(o *OutputFiles) *Agentd {
	a.outputs = o
	return a
}

// WithDeliveries lets the replica deliver succeeded runs (ADR-20261027090010 §8).
// Without it a run's declared deliveries fail as deliveries_unavailable.
func (a *Agentd) WithDeliveries(d *Deliverer) *Agentd {
	a.deliverer = d
	return a
}

// WithMetrics records the replica's runs and the queue on m.
func (a *Agentd) WithMetrics(m *Metrics) *Agentd {
	a.metrics = m
	return a
}

// Run claims and drives runs until ctx ends, sweeps expired leases, and
// delivers when deliveries are on.
func (a *Agentd) Run(ctx context.Context) error {
	go a.sweep(ctx)
	go a.prune(ctx)
	go a.settleVerified(ctx)
	go a.advanceFanouts(ctx)
	go a.watchCancels(ctx)
	if a.deliverer != nil {
		go a.deliverer.Run(ctx)
	}
	queued := a.queuedRuns(ctx)
	slots := make(chan struct{}, a.cfg.Concurrency)
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Add(1)
	go func() {
		defer wg.Done()
		a.adopt(ctx, &wg)
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case slots <- struct{}{}:
		}
		if wait := a.backoff(); wait > 0 {
			if !sleep(ctx, wait) {
				<-slots
				return nil
			}
		}
		claim, found, err := a.claim(ctx)
		if err != nil || !found {
			<-slots
			if err != nil && ctx.Err() == nil {
				a.log.Warn("agentd: claim failed", "err", err)
			}
			if !a.waitQueued(ctx, &queued) {
				return nil
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			a.drive(ctx, claim)
		}()
	}
}

// queuedRunSource is the store's notifications of queued runs
// (ADR-20261224213000 amendment 1); without it claims wait out the poll.
type queuedRunSource interface {
	QueuedRunNudges(ctx context.Context, log *slog.Logger) (<-chan struct{}, error)
}

// queuedRuns receives as runs are queued; nil, which never receives, when
// the store sends none.
func (a *Agentd) queuedRuns(ctx context.Context) <-chan struct{} {
	src, ok := a.store.(queuedRunSource)
	if !ok {
		return nil
	}
	queued, err := src.QueuedRunNudges(ctx, a.log)
	if err != nil {
		a.log.Warn("agentd: queued runs are claimed on the poll only", "err", err)
		return nil
	}
	return queued
}

// waitQueued waits out the claim poll, or less when a run is queued. It
// reports false once ctx ends.
func (a *Agentd) waitQueued(ctx context.Context, queued *<-chan struct{}) bool {
	t := time.NewTimer(a.cfg.PollInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return false
		case <-t.C:
			return true
		case _, ok := <-*queued:
			if ok {
				return true
			}
			*queued = nil // closed: the poll goes on alone
		}
	}
}

// ClaimOnce claims one run and drives it to the end. It reports whether a
// run was claimed.
func (a *Agentd) ClaimOnce(ctx context.Context) (bool, error) {
	claim, found, err := a.claim(ctx)
	if err != nil || !found {
		return false, err
	}
	a.drive(ctx, claim)
	return true, nil
}

// claim leaves one slot no single account can take, so an account whose plan
// allows more runs than this replica has slots cannot hold them all.
func (a *Agentd) claim(ctx context.Context) (agentstore.Claim, bool, error) {
	return a.store.ClaimRunShared(ctx, a.cfg.Owner, uuid.NewString(), a.cfg.LeaseTTL, func(plan string) int {
		p := api.Plan(plan)
		if !p.Valid() {
			return 0
		}
		return api.AgentRunConcurrentPerAccount[p.PlanIndex()]
	}, a.cfg.Concurrency-1)
}

// SweepOnce handles expired leases once, cancels suspended tenants' queued
// runs and refreshes the queue gauges.
func (a *Agentd) SweepOnce(ctx context.Context) error {
	expired, err := a.store.ExpireLeases(ctx, a.cfg.maxAttempts())
	if expired != (agentstore.Expired{}) {
		a.log.Info("agentd: expired leases", "requeued", expired.Requeued, "restarted", expired.Restarted, "failed", expired.Failed)
	}
	a.metrics.restarted(agentstore.LostLease, expired.Restarted)
	cancelled, cancelErr := a.store.CancelSuspendedTenantRuns(ctx)
	if cancelled > 0 {
		a.log.Info("agentd: cancelled suspended tenants' queued runs", "cancelled", cancelled)
	}
	a.observeQueue(ctx)
	return errors.Join(err, cancelErr, a.AdvanceConversationsOnce(ctx))
}

func (a *Agentd) sweep(ctx context.Context) {
	tick := time.NewTicker(a.cfg.SweepInterval)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
			if err := a.SweepOnce(ctx); err != nil && ctx.Err() == nil {
				a.log.Warn("agentd: sweep failed", "err", err)
			}
		}
	}
}

// observeQueue reads the queue for the queue gauges. Every replica reports
// the same queue, so dashboards take the max across replicas.
func (a *Agentd) observeQueue(ctx context.Context) {
	if a.metrics == nil {
		return
	}
	depth, oldest, err := a.store.QueueStats(ctx)
	if err != nil {
		if ctx.Err() == nil {
			a.log.Warn("agentd: read queue stats", "err", err)
		}
		return
	}
	a.metrics.queue(depth, oldest)
}

func (a *Agentd) backoff() time.Duration {
	a.mu.Lock()
	defer a.mu.Unlock()
	return time.Until(a.backoffUntil)
}

func (a *Agentd) holdOff() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.backoffUntil = time.Now().Add(a.cfg.PollInterval)
}

func sleep(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// run is one claimed run in flight.
type run struct {
	a       *Agentd
	claim   agentstore.Claim
	stream  grpc.BidiStreamingClient[scheddpb.AgentRunRequest, scheddpb.AgentRunEvent]
	sendMu  sync.Mutex
	mu      sync.Mutex
	running bool
	lost    bool
	cancel  bool
	// proceeded is set once schedd was told to boot the run; stopping once
	// this replica stops, and detached once it asked schedd to detach
	// (ADR-20261225190100).
	proceeded, stopping, detached bool
	tail                          logTail
	stopRun                       context.CancelFunc
	// stopLease ends keepLease, which then closes leaseDone.
	stopLease context.CancelFunc
	leaseDone chan struct{}
	// aiBudget is the run's model spend cap, recorded with the fence.
	aiBudget int64
	// ramMB is the run's configured RAM, the base its measured usage is
	// compared with.
	ramMB int
	// opened is when the RunAgent stream was opened; placedAt is when
	// schedd placed the run (zero until then).
	opened   time.Time
	placedAt time.Time
	// creditMaxSec is the approval-wait credit the run may earn; 0: none.
	creditMaxSec int
	// runCtx ends when the run's stream does.
	runCtx context.Context
	// output is what the run wrote for its timeline; only receive uses it.
	output outputNote
	// workspace spools the run's workspace archive; only receive uses it.
	workspace workspaceSpool
	// checkout is the commit's archive the run's files started from, when the
	// guest may save only what changed since; it is not changed once set.
	checkout *agentstore.CheckoutArchive
	// checkpoints stores the run's checkpoints; only receive uses it.
	checkpoints checkpointSaver
	// reply is the standard output of a conversation's turn; only receive
	// uses it.
	reply tailBuffer
	// lateUsage is usage the store did not take yet; only receive uses it.
	lateUsage *agentstore.Usage
}

// drive takes one claimed run from starting to a terminal state, or back to
// the queue if it never reached a VM.
func (a *Agentd) drive(ctx context.Context, claim agentstore.Claim) {
	defer a.cancels.watch(claim.RunID)()
	if !claim.QueuedAt.IsZero() && claim.Attempt <= 1 { // a restarted run keeps its place, not a new wait
		a.metrics.stage(stageQueue, time.Since(claim.QueuedAt))
	}
	if claim.CancelRequested {
		// The issue it explains was deleted while it waited, or it was queued
		// again after a cancel: end it before it costs anything.
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateCancelled, OutcomeCode: "cancelled"})
		return
	}
	if !a.cfg.Memory {
		claim.Memory, claim.Memories = false, nil
	}
	claim = overridden(claim)
	if co := claim.Checkout; co != nil && co.Commit == "" {
		var err error
		if claim.Checkout, err = a.pinCheckout(ctx, claim); err != nil {
			a.checkoutFailed(ctx, claim, err)
			return
		}
	}
	var sent []agentrunproto.File
	if len(claim.ConversationFiles) > 0 {
		if err := a.whileLeased(ctx, claim, func(ctx context.Context) (err error) {
			claim.ConversationFiles, sent, err = a.readConversationFiles(ctx, claim)
			return err
		}); err != nil {
			a.checkoutFailed(ctx, claim, err)
			return
		}
	}
	if claim.Checkout != nil && claim.Source != nil {
		// The input drive holds the checkout, so the files travel in the
		// run's start frame.
		if err := a.whileLeased(ctx, claim, func(ctx context.Context) (err error) {
			sent, err = a.checkouts.sourceFiles(ctx, claim)
			return err
		}); err != nil {
			a.checkoutFailed(ctx, claim, err)
			return
		}
	}
	machine, req, err := prepare(claim)
	if err == nil && len(sent) > 0 {
		req.Files = append(req.Files, sent...)
		err = req.Validate()
	}
	if err != nil {
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: "invalid_run", OutcomeMessage: err.Error()})
		return
	}
	if _, built := agentimage.Digest(claim.Harness.Image); built && claim.ImageKey == "" {
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: "image_unavailable",
			OutcomeMessage: "the agent's image is not stored any more; deploy the app again to build it"})
		return
	}
	if claim.Override.ModelsOnly {
		if err := a.whileLeased(ctx, claim, func(ctx context.Context) error {
			return a.addJudgeFiles(ctx, claim, &req)
		}); err != nil {
			a.checkoutFailed(ctx, claim, err)
			return
		}
	}
	req.PartialOutputs = a.cfg.PartialOutputs
	repair := repairCommand(claim, req)
	if claim.GitHub != nil && a.pullRequests != nil {
		if err := a.whileLeased(ctx, claim, func(ctx context.Context) error {
			a.addPullRequest(ctx, claim, &req)
			return nil
		}); err != nil {
			a.checkoutFailed(ctx, claim, err)
			return
		}
	}
	if claim.Continue != nil && (claim.Continue.Rewind != nil || claim.Continue.ChangesKey != "") {
		if err := a.whileLeased(ctx, claim, func(ctx context.Context) error {
			from, err := a.continuedImage(ctx, claim)
			claim.Continue = &from
			return err
		}); err != nil {
			a.checkoutFailed(ctx, claim, err)
			return
		}
	}
	inputKey, err := a.wireWorkspace(claim, &req)
	if err != nil {
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: outcomeWorkspaceUnavailable, OutcomeMessage: err.Error()})
		return
	}
	// A continued run's workspace holds its checkout as the last run left it.
	if (claim.Checkout != nil || claim.Source != nil) && claim.Continue == nil {
		prepared := time.Now()
		key, checkout, err := a.prepareCheckout(ctx, claim)
		if err != nil {
			if evidenceOnly, ok := a.withoutIssueSource(ctx, claim, err); ok {
				a.drive(ctx, evidenceOnly)
				return
			}
			a.checkoutFailed(ctx, claim, err)
			return
		}
		a.metrics.stage(stageInput, time.Since(prepared))
		inputKey, req.Checkout = key, &checkout
		if err := req.Validate(); err != nil {
			a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: "invalid_run", OutcomeMessage: err.Error()})
			return
		}
	}
	var savedFrom *agentstore.CheckoutArchive
	if a.cfg.SaveSinceCheckout {
		savedFrom = saveSinceCheckout(claim, &req)
	}
	a.wireRunResults(claim, repair, &req)
	if err := req.Validate(); err != nil {
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: "invalid_run", OutcomeMessage: err.Error()})
		return
	}
	var images agentcontexts.RunImages
	if claim.Context != nil {
		var ok bool
		if images, ok = a.pinContext(ctx, claim, &req); !ok {
			return
		}
	}
	egress, missing, ok := a.runEgress(ctx, claim)
	if !ok {
		return
	}
	// Past this point live, not ctx, bounds the run: a replica that stops
	// first hands it over.
	live, end := a.liveContext(ctx)
	defer end()
	runCtx, stop := context.WithCancel(live)
	defer stop()
	opened := time.Now()
	stream, err := a.schedd.RunAgent(runCtx, grpc.MaxCallRecvMsgSize(recvMaxBytes))
	if err != nil {
		a.requeue(ctx, claim, err)
		return
	}
	r := &run{a: a, claim: claim, stream: stream, stopRun: stop, aiBudget: aiBudget(claim), ramMB: machine.RAMMB, opened: opened,
		runCtx: runCtx, checkout: savedFrom}
	r.checkpoints.run = r
	r.tail.write([]byte(missing))
	var deadlineSec int32
	if a.cfg.ApprovalDeadlineCredit && a.creditStore() != nil {
		if r.creditMaxSec, req.TimeoutSec = deadlineCredit(claim); r.creditMaxSec > 0 {
			deadlineSec = int32(claim.TimeoutSec)
		}
	}
	body, err := json.Marshal(req)
	if err == nil {
		err = r.send(&scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Start{Start: &scheddpb.AgentRunStart{
			RunId: claim.RunID, AccountId: claim.AccountID, Plan: claim.Plan, RamMb: int32(machine.RAMMB),
			Vcpu: int32(machine.VCPU), CpuMillicores: int32(machine.CPUMillicores), Run: body,
			Relay: &scheddpb.AgentRunRelay{LeaseToken: claim.LeaseToken, TenantId: claim.TenantID, AgentId: claim.AgentID,
				AgentVersion: int32(claim.AgentVersion)},
			InputKey: inputKey, ContextSrcKey: images.SrcKey, ContextDepsKey: images.DepsKey, ContextPkgKey: images.PkgKey,
			ImageKey:              claim.ImageKey,
			PauseDuringModelCalls: claim.PauseDuringModelCalls,
			HistoryPeakPrivateMb:  int32(a.versionPeak(ctx, claim)), DeadlineSec: deadlineSec,
			Attempt: int32(claim.Attempt), AvoidNodeId: claim.LostNodeID, Egress: egress,
		}}})
	}
	if err != nil {
		a.requeue(ctx, claim, err)
		return
	}
	r.startLease(runCtx)
	if a.handsOver() {
		//nolint:contextcheck // shutdown runs because ctx ended; the run's own context bounds it.
		defer context.AfterFunc(ctx, r.shutdown)()
	}
	//nolint:contextcheck // live is ctx, or outlives it for a hand-over.
	r.receive(live)
}

// versionPeak is the run's version p95 private peak for schedd's measured
// charge (ADR-20261027090015 §3), or 0 while the version has fewer than
// api.AgentSizeHistoryMinRuns measured runs of the run's input class. A
// failed read is logged and sends 0, which books the run in full.
func (a *Agentd) versionPeak(ctx context.Context, claim agentstore.Claim) int {
	if claim.Override.Preset != "" || claim.Override.TestCommand != "" {
		return 0 // the version's runs say nothing about another program
	}
	peak, runs, err := a.store.VersionPeak(ctx, claim.AccountID, claim.AgentID, claim.AgentVersion, claim.Checkout != nil || claim.Source != nil)
	if err != nil {
		a.log.Warn("agentd: version peak", "run_id", claim.RunID, "err", err)
		return 0
	}
	if runs < api.AgentSizeHistoryMinRuns {
		return 0
	}
	return min(peak, math.MaxInt32)
}

// errCancelledBeforeBoot is a cancel that arrived while the checkout was
// prepared.
var errCancelledBeforeBoot = errors.New("agentd: cancelled before the run booted")

// prepareCheckout prepares the run's input drive while holding its lease,
// which a large fetch could otherwise outlast.
// pinCheckout gives a run that names a branch the branch's head as its commit
// (ADR-20261231160000 §1). A restarted run already has one.
func (a *Agentd) pinCheckout(ctx context.Context, claim agentstore.Claim) (*agentstore.Checkout, error) {
	co := *claim.Checkout
	err := a.whileLeased(ctx, claim, func(ctx context.Context) error {
		head, err := a.checkouts.head(ctx, claim.AccountID, &co)
		if err == nil {
			co.Commit, err = a.store.PinCheckout(ctx, claim.RunID, claim.LeaseToken, head)
		}
		return err
	})
	return &co, err
}

func (a *Agentd) prepareCheckout(ctx context.Context, claim agentstore.Claim) (string, agentrunproto.Checkout, error) {
	if a.checkouts == nil {
		return "", agentrunproto.Checkout{}, &CheckoutError{Code: outcomeCheckoutFailed, Err: errors.New("this agentd has no checkout source")}
	}
	var key string
	var checkout agentrunproto.Checkout
	err := a.whileLeased(ctx, claim, func(ctx context.Context) (err error) {
		key, checkout, err = a.checkouts.Prepare(ctx, claim)
		return err
	})
	return key, checkout, err
}

// whileLeased runs do while renewing the starting run's lease. A lost lease
// or a requested cancel ends do's context and is the error returned.
func (a *Agentd) whileLeased(ctx context.Context, claim agentstore.Claim, do func(context.Context) error) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	held := make(chan error, 1)
	go func() { held <- a.holdLease(ctx, claim, stop) }()
	err := do(ctx)
	stop()
	if leaseErr := <-held; leaseErr != nil {
		return leaseErr
	}
	return err
}

// holdLease renews a starting run's lease until ctx ends. It stops the
// caller when the lease is lost or a cancel is requested.
func (a *Agentd) holdLease(ctx context.Context, claim agentstore.Claim, stop context.CancelFunc) error {
	tick := time.NewTicker(a.cfg.LeaseTTL / 3)
	defer tick.Stop()
	cancelled := a.cancels.of(claim.RunID)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		case <-cancelled:
		}
		cancelRequested, err := a.store.Renew(ctx, claim.RunID, claim.LeaseToken, a.cfg.LeaseTTL)
		switch {
		case errors.Is(err, agentstore.ErrLeaseLost):
			stop()
			return agentstore.ErrLeaseLost
		case err != nil:
			a.log.Warn("agentd: renew failed", "run_id", claim.RunID, "err", err)
		case cancelRequested:
			stop()
			return errCancelledBeforeBoot
		}
	}
}

// withoutIssueSource turns a run that explains an issue, and whose source can
// never be fetched, into one that explains it from the evidence alone
// (ADR-20261223090000). ok is false for every other run and failure.
func (a *Agentd) withoutIssueSource(ctx context.Context, claim agentstore.Claim, cause error) (agentstore.Claim, bool) {
	var final *CheckoutError
	if !errors.As(cause, &final) {
		return claim, false
	}
	inputs, ok, err := a.store.DropIssueSource(ctx, claim.RunID, claim.LeaseToken)
	if err != nil {
		a.log.Warn("agentd: drop issue source failed", "run_id", claim.RunID, "err", err)
	}
	if err != nil || !ok {
		return claim, false
	}
	a.log.Info("agentd: explaining an issue without its source", "run_id", claim.RunID, "code", final.Code)
	claim.Inputs, claim.Checkout, claim.QueuedAt = inputs, nil, time.Time{} // Its queue wait is already recorded.
	return claim, true
}

// checkoutFailed ends or requeues a run whose checkout was not prepared.
func (a *Agentd) checkoutFailed(ctx context.Context, claim agentstore.Claim, err error) {
	var final *CheckoutError
	switch {
	case errors.Is(err, agentstore.ErrLeaseLost):
		// Another replica owns the run now.
	case errors.Is(err, errCancelledBeforeBoot):
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateCancelled, OutcomeCode: "cancelled"})
	case errors.As(err, &final):
		a.finish(ctx, claim, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: final.Code, OutcomeMessage: final.Err.Error()})
	default:
		a.requeue(ctx, claim, err)
	}
}

func (r *run) send(frame *scheddpb.AgentRunRequest) error {
	r.sendMu.Lock()
	defer r.sendMu.Unlock()
	if r.stream == nil {
		return errNotAttached
	}
	return r.stream.Send(frame)
}

func (r *run) sendCancel() {
	_ = r.send(&scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Cancel{Cancel: &scheddpb.AgentRunCancel{}}})
}

// startLease keeps the run's lease until stopLease, or until ctx, the run
// stream's, ends.
func (r *run) startLease(ctx context.Context) {
	ctx, r.stopLease = context.WithCancel(ctx)
	r.leaseDone = make(chan struct{})
	go func() {
		defer close(r.leaseDone)
		r.keepLease(ctx)
	}()
}

// keepLease renews the lease every third of its TTL, and at once when a
// cancel is requested. It forwards the cancel to schedd once, and ends the stream if the lease is lost.
func (r *run) keepLease(ctx context.Context) {
	tick := time.NewTicker(r.a.cfg.LeaseTTL / 3)
	defer tick.Stop()
	cancelled := r.a.cancels.of(r.claim.RunID)
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-cancelled:
		}
		cancelRequested, err := r.a.store.Renew(ctx, r.claim.RunID, r.claim.LeaseToken, r.a.cfg.LeaseTTL)
		if errors.Is(err, agentstore.ErrLeaseLost) {
			r.mu.Lock()
			r.lost = true
			r.mu.Unlock()
			r.stopRun()
			return
		}
		if err != nil {
			r.a.log.Warn("agentd: renew failed", "run_id", r.claim.RunID, "err", err)
			continue
		}
		r.mu.Lock()
		first := cancelRequested && !r.cancel
		r.cancel = r.cancel || cancelRequested
		r.mu.Unlock()
		if first {
			r.sendCancel()
		}
	}
}

func (r *run) receive(ctx context.Context) {
	defer r.dropWorkspaceSpool()
	defer r.checkpoints.drop()
	for {
		event, err := r.stream.Recv()
		if err != nil {
			r.streamEnded(ctx, err)
			return
		}
		switch {
		case event.GetPlaced() != nil:
			if !r.placed(ctx, event.GetPlaced()) {
				return
			}
		case event.GetBooted() != nil:
			boot := time.Duration(event.GetBooted().GetBootMs()) * time.Millisecond
			r.a.metrics.stage(stageBoot, boot)
			if err := r.a.store.RecordBoot(ctx, r.claim.RunID, r.claim.LeaseToken, boot); err != nil {
				r.a.log.Warn("agentd: record boot", "run_id", r.claim.RunID, "err", err)
			}
		case event.GetOutput().GetStream() == agentrunproto.StreamWorkspace:
			r.spoolWorkspace(event.GetOutput().GetChunk())
		case event.GetOutput().GetStream() == agentrunproto.StreamCheckpoint || event.GetOutput().GetStream() == agentrunproto.StreamCheckpointData:
			r.checkpoints.receive(ctx, event.GetOutput().GetStream(), event.GetOutput().GetChunk())
		case event.GetOutput() != nil:
			r.tail.write(event.GetOutput().GetChunk())
			r.noteReply(event.GetOutput().GetStream(), event.GetOutput().GetChunk())
			r.noteOutput(ctx, event.GetOutput().GetChunk())
		case event.GetUsage() != nil:
			r.usage(ctx, event.GetUsage())
		case event.GetResult() != nil:
			r.result(ctx, event.GetResult().GetResult())
			return
		case event.GetDetached() != nil:
			r.handOver(ctx)
			return
		}
	}
}

// usage records vmmd's measured memory of the run VM (ADR-20261027090011,
// charged for a sold run by ADR-20261222164500). A failed write is tried
// again with the run's end.
func (r *run) usage(ctx context.Context, u *scheddpb.AgentRunUsage) {
	usage := agentstore.Usage{Method: int(u.GetMethod()), Samples: int(u.GetSamples()), ExpectedSamples: int(u.GetExpectedSamples()),
		MeasuredMillis: u.GetMeasuredMs(), PausedMillis: u.GetPausedMs(), PrivateMBMillis: u.GetPrivateMbMs(),
		UnpausedPrivateMBMillis: u.GetUnpausedPrivateMbMs(), BillableMBMillis: u.GetBillableMbMs(), PeakPrivateMB: u.GetPeakPrivateMb(),
		ColdBoot: u.GetColdBoot()}
	r.a.metrics.used(usage, r.ramMB)
	if err := r.a.store.RecordUsage(ctx, r.claim.RunID, r.claim.LeaseToken, usage); err != nil {
		r.a.log.Warn("agentd: record usage", "run_id", r.claim.RunID, "err", err)
		r.lateUsage = &usage
	}
}

// placed records the fence, then lets schedd boot the run.
func (r *run) placed(ctx context.Context, p *scheddpb.AgentRunPlaced) bool {
	if err := r.markRunning(ctx, p); err != nil {
		// Lost lease, or the store is down: nothing has booted, so stop
		// here; the sweeper queues the starting run again.
		r.a.log.Warn("agentd: mark running", "run_id", r.claim.RunID, "err", err)
		r.sendCancel()
		r.stopRun()
		return false
	}
	r.a.metrics.stage(stagePlace, time.Since(r.opened))
	r.mu.Lock()
	r.running = true
	r.placedAt = time.Now()
	r.mu.Unlock()
	if err := r.send(&scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Proceed{Proceed: &scheddpb.AgentRunProceed{}}}); err != nil {
		r.streamEnded(ctx, err)
		return false
	}
	r.mu.Lock()
	r.proceeded = true
	r.mu.Unlock()
	r.detach() // The replica may have begun to stop meanwhile.
	if r.creditMaxSec > 0 {
		//nolint:contextcheck // credit polling lives as long as the run's stream (runCtx), not this frame's ctx.
		go r.grantCredit(r.runCtx)
	}
	return true
}

func (r *run) result(ctx context.Context, body []byte) {
	var result agentrunproto.Result
	if err := json.Unmarshal(body, &result); err != nil || !result.Status.Valid() {
		r.finish(ctx, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: "invalid_result",
			OutcomeMessage: "schedd returned an unreadable result", LogTail: r.tail.String(), LogTruncated: r.tail.dropped})
		return
	}
	r.refuseResult(&result)
	exit, signal := int(result.ExitCode), int(result.Signal)
	f := agentstore.Finish{State: string(result.Status), OutcomeCode: result.FailureCode, OutcomeMessage: result.FailureMessage,
		ExitCode: &exit, Result: result.Result, LogTail: r.tail.String(), LogTruncated: result.LogTruncated || r.tail.dropped}
	if signal != 0 {
		f.Signal = &signal
	}
	f.Reply = savedReply(result.Result, r.reply.buf, r.reply.dropped)
	stopped := r.checkpoints.finish(workspaceStoreTimeout)
	if f.Workspace = r.keepWorkspace(ctx, result.Workspace); f.Workspace != nil {
		f.Workspace.CheckpointsStopped = cmp.Or(stopped, result.CheckpointsStopped)
	}
	// The run is over, whatever became of its workspace: a replica that stops
	// meanwhile still records that, or the run counts as lost and starts again.
	ctx, cancel := outlive(ctx, resultGrace)
	defer cancel()
	if len(result.Files) > 0 && r.a.outputs != nil {
		files, err := r.a.outputs.Store(ctx, r.claim.AccountID, r.claim.RunID, result.Files)
		if err != nil && result.Status != agentrunproto.StatusSucceeded {
			// The run's own end matters more than what it left behind.
			r.a.log.Warn("agentd: keep partial outputs", "run_id", r.claim.RunID, "err", err)
			r.finish(ctx, f)
			return
		}
		if err != nil {
			r.finish(ctx, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: outcomeOutputsUnavailable,
				OutcomeMessage: err.Error(), ExitCode: &exit, LogTail: r.tail.String(), LogTruncated: f.LogTruncated,
				Workspace: f.Workspace, Reply: f.Reply})
			return
		}
		f.Files = files
	} else {
		for _, file := range result.Files {
			f.Files = append(f.Files, agentstore.OutputFile{Name: file.Name, Size: file.Size, SHA256: file.SHA256})
		}
	}
	r.finish(ctx, f)
}

// streamEnded decides what an early end means. Before placed nothing booted:
// no capacity and transient failures queue the run again, a refusal fails
// it, a cancel before boot cancels it. After placed the run may have
// reached a VM: it restarts only if it has not acted outside that VM
// (ADR-20261224110000), and fails otherwise.
func (r *run) streamEnded(ctx context.Context, err error) {
	r.mu.Lock()
	running, lost, cancelled := r.running, r.lost || r.stopping, r.cancel
	r.mu.Unlock()
	if lost || ctx.Err() != nil {
		return // the lease or the process is gone; the sweeper decides
	}
	if errors.Is(err, io.EOF) {
		err = status.Error(codes.Unavailable, "schedd ended the stream without a result")
	}
	code := status.Code(err)
	switch {
	case cancelled && (code == codes.Aborted || !running):
		r.checkpoints.finish(workspaceStoreTimeout)
		r.finish(ctx, agentstore.Finish{State: agentstore.StateCancelled, OutcomeCode: "cancelled", LogTail: r.tail.String()})
	case running:
		// The seller sees a generic outcome; schedd's cause, which can name a
		// host path or a vmmd refusal, goes to the operator's log.
		r.a.log.Warn("agentd: run stream ended before its result", "run_id", r.claim.RunID, "err", err)
		if r.restart(ctx) {
			return
		}
		r.checkpoints.finish(workspaceStoreTimeout) // those that arrived can still be gone back to
		r.finish(ctx, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: agentstore.LostTransport,
			OutcomeMessage: "the run's stream ended before its result", LogTail: r.tail.String(), LogTruncated: r.tail.dropped})
	case code == codes.FailedPrecondition || code == codes.InvalidArgument:
		r.finish(ctx, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: "rejected", OutcomeMessage: status.Convert(err).Message()})
	default:
		r.a.requeue(ctx, r.claim, err)
	}
}

// restart queues the lost run as its next attempt and reports whether it
// did. A failed write leaves the run to fail, as it would without restarts.
func (r *run) restart(ctx context.Context) bool {
	if !r.a.cfg.RestartLostRuns {
		return false
	}
	r.flushOutput(ctx, true)
	restarted, err := r.a.store.RestartRun(ctx, r.claim.RunID, r.claim.LeaseToken, agentstore.LostTransport, r.a.cfg.maxAttempts())
	if err != nil {
		r.a.log.Warn("agentd: restart", "run_id", r.claim.RunID, "err", err)
		return false
	}
	if restarted {
		r.a.metrics.restarted(agentstore.LostTransport, 1)
		r.a.log.Info("agentd: lost run queued as its next attempt", "run_id", r.claim.RunID, "lost_attempt", r.claim.Attempt)
	}
	return restarted
}

// requeue puts a run back in the queue; it is not claimed again for
// api.AgentRunRequeueDelaySec. A run no node has room for says nothing about
// the next one, which may be smaller or go to another pool, so only another
// cause pauses this replica's claims.
func (a *Agentd) requeue(ctx context.Context, claim agentstore.Claim, cause error) {
	if status.Code(cause) != codes.ResourceExhausted {
		a.holdOff()
	}
	if err := a.store.Requeue(ctx, claim.RunID, claim.LeaseToken); err != nil {
		a.log.Warn("agentd: requeue", "run_id", claim.RunID, "err", err)
		return
	}
	a.metrics.requeued(status.Code(cause).String())
	a.log.Info("agentd: run queued again", "run_id", claim.RunID, "cause", status.Code(cause).String())
}

// finish moves the run to its terminal state and reports whether it did.
func (a *Agentd) finish(ctx context.Context, claim agentstore.Claim, f agentstore.Finish) bool {
	f.DeliveriesOff, f.OutcomeChecks = a.deliverer == nil, a.cfg.OutcomeChecks
	if err := a.store.FinishRun(ctx, claim.AccountID, claim.RunID, claim.LeaseToken, f); err != nil {
		a.log.Warn("agentd: finish", "run_id", claim.RunID, "state", f.State, "err", err)
		return false
	}
	a.metrics.finished(f.State)
	a.log.Info("agentd: run finished", "run_id", claim.RunID, "state", f.State, "outcome", f.OutcomeCode)
	a.advanceConversation(ctx, claim)
	return true
}

// resultGrace and finishGrace are how long a replica that stops still stores
// a finished run's outputs, and records its end. Together they are less than
// the two thirds of Config.LeaseTTL that are left of its lease at least.
const (
	resultGrace = 10 * time.Second
	finishGrace = 5 * time.Second
)

// finish ends the run and, once schedd had placed it, records how long it ran.
func (r *run) finish(ctx context.Context, f agentstore.Finish) {
	ctx, cancel := outlive(ctx, finishGrace)
	defer cancel()
	r.flushOutput(ctx, true)
	f.Usage = r.lateUsage
	r.mu.Lock()
	placedAt := r.placedAt
	r.mu.Unlock()
	if r.a.finish(ctx, r.claim, f) && !placedAt.IsZero() {
		r.a.metrics.ran(time.Since(placedAt))
	}
}

// logTail keeps the last logTailBytes of a run's output.
type logTail struct {
	buf     []byte
	dropped bool
}

func (t *logTail) write(p []byte) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - logTailBytes; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
		t.dropped = true
	}
}

// String is the tail as storable text: valid UTF-8 (the cut may split a
// character), no NUL bytes, and within the column's byte bound.
func (t *logTail) String() string {
	text := strings.ReplaceAll(strings.ToValidUTF8(string(t.buf), ""), "\x00", "")
	for len(text) > logTailBytes {
		_, size := utf8.DecodeRuneInString(text)
		text = text[size:]
	}
	return text
}
