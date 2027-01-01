package agentd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A run outlives the agentd that drives it (ADR-20261225190100): a replica
// that stops leaves its running runs with schedd, which keeps their VMs, and
// the next replica attaches to them under the same lease token.

const (
	// adoptInterval is how often a replica looks for runs handed over.
	adoptInterval = 2 * time.Second
	// attachRetry is the wait between two attempts to attach.
	attachRetry = 500 * time.Millisecond
	// handBackTimeout bounds giving back a run this replica could not
	// attach before it stopped too.
	handBackTimeout = 5 * time.Second
)

// handoverStore is the store surface a hand-over needs; *agentstore.Store
// implements it.
type handoverStore interface {
	HandOverRun(ctx context.Context, runID, token string, ttl time.Duration) error
	AdoptRun(ctx context.Context, owner string, ttl time.Duration) (run agentstore.HandedRun, found bool, err error)
}

var _ handoverStore = (*agentstore.Store)(nil)

var errNotAttached = errors.New("agentd: the run's stream is not attached yet")

func (a *Agentd) handoverStore() handoverStore {
	hs, _ := a.store.(handoverStore)
	return hs
}

// handsOver reports whether this replica hands its runs over when it stops.
func (a *Agentd) handsOver() bool { return a.cfg.RunHandover && a.handoverStore() != nil }

// liveContext bounds a run once its stream opens: ctx, or for a replica that
// hands over, api.AgentRunHandoverDrainSec past ctx's end.
func (a *Agentd) liveContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if !a.handsOver() {
		return ctx, func() {}
	}
	return outlive(ctx, api.AgentRunHandoverDrainSec*time.Second)
}

// outlive returns a context that ends grace after ctx does.
func outlive(ctx context.Context, grace time.Duration) (context.Context, context.CancelFunc) {
	live, cancel := context.WithCancel(context.WithoutCancel(ctx))
	unwatch := context.AfterFunc(ctx, func() {
		timer := time.NewTimer(grace)
		defer timer.Stop()
		select {
		case <-timer.C:
			cancel()
		case <-live.Done():
		}
	})
	return live, func() { unwatch(); cancel() }
}

// handoverState is what a replica knows about a run and the next one needs.
// schedd holds it and does not read it. A field may be added; an older
// replica ignores it.
type handoverState struct {
	RAMMB         int               `json:"ram_mb"`
	Attempt       int               `json:"attempt"`
	CreditMaxSec  int               `json:"credit_max_sec,omitempty"`
	PlacedAt      time.Time         `json:"placed_at"`
	RecordContent bool              `json:"record_content,omitempty"`
	KeepWorkspace bool              `json:"keep_workspace,omitempty"`
	HasContext    bool              `json:"has_context,omitempty"`
	ResultSchema  json.RawMessage   `json:"result_schema,omitempty"`
	Log           []byte            `json:"log,omitempty"`
	LogDropped    bool              `json:"log_dropped,omitempty"`
	OutputBytes   int64             `json:"output_bytes,omitempty"`
	OutputText    []byte            `json:"output_text,omitempty"`
	OutputCut     bool              `json:"output_cut,omitempty"`
	OutputNotedAt time.Time         `json:"output_noted_at"`
	LateUsage     *agentstore.Usage `json:"late_usage,omitempty"`
	// ConversationID is the conversation the run is a turn of, and Reply its
	// standard output so far (ADR-20261224213000 §4).
	ConversationID string `json:"conversation_id,omitempty"`
	Reply          []byte `json:"reply,omitempty"`
	ReplyDropped   bool   `json:"reply_dropped,omitempty"`
	// CheckpointsStopped is why no further checkpoint may be stored: one is
	// missing (ADR-20261224211500).
	CheckpointsStopped string `json:"checkpoints_stopped,omitempty"`
	// Checkout is what the run's saved files may start from (amendment 3).
	Checkout *agentstore.CheckoutArchive `json:"checkout,omitempty"`
}

func (r *run) state() handoverState {
	r.mu.Lock()
	defer r.mu.Unlock()
	return handoverState{RAMMB: r.ramMB, Attempt: r.claim.Attempt, CreditMaxSec: r.creditMaxSec, PlacedAt: r.placedAt,
		RecordContent: r.claim.RecordContent, KeepWorkspace: r.claim.KeepWorkspace, HasContext: r.claim.Context != nil,
		ResultSchema: r.claim.ResultSchema, Log: r.tail.buf, LogDropped: r.tail.dropped, OutputBytes: r.output.bytes,
		OutputText: r.output.text, OutputCut: r.output.cut, OutputNotedAt: r.output.notedAt, LateUsage: r.lateUsage,
		ConversationID: r.claim.ConversationID, Reply: r.reply.buf, ReplyDropped: r.reply.dropped,
		CheckpointsStopped: r.checkpoints.reason(), Checkout: r.checkout}
}

func (r *run) restore(s handoverState) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ramMB, r.creditMaxSec, r.placedAt = s.RAMMB, s.CreditMaxSec, s.PlacedAt
	r.claim.RecordContent, r.claim.KeepWorkspace, r.claim.ResultSchema = s.RecordContent, s.KeepWorkspace, s.ResultSchema
	if s.HasContext {
		r.claim.Context = &agentstore.RunContext{}
	}
	r.tail = logTail{buf: s.Log, dropped: s.LogDropped}
	r.output = outputNote{bytes: s.OutputBytes, text: s.OutputText, cut: s.OutputCut, notedAt: s.OutputNotedAt}
	r.lateUsage = s.LateUsage
	r.claim.ConversationID, r.claim.Attempt = s.ConversationID, s.Attempt
	r.reply = tailBuffer{max: replyOutputBytes, buf: s.Reply, dropped: s.ReplyDropped}
	r.checkpoints.stopped, r.checkout = s.CheckpointsStopped, s.Checkout
}

// shutdown starts a run's hand-over because the replica stops. A run schedd
// has not placed yet is left as it is: the sweeper queues it again.
func (r *run) shutdown() {
	r.mu.Lock()
	r.stopping = true
	running := r.running
	r.mu.Unlock()
	if !running {
		r.stopRun()
		return
	}
	r.detach()
}

// detach asks schedd to pause the run's events, once the replica stops and
// schedd was told to boot the run. A schedd that does not know the frame
// ignores it, and the run ends with the replica.
func (r *run) detach() {
	r.mu.Lock()
	now := r.stopping && r.proceeded && !r.detached
	r.detached = r.detached || now
	r.mu.Unlock()
	if now {
		_ = r.send(&scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Detach{Detach: &scheddpb.AgentRunDetach{}}})
	}
}

// handOver leaves the paused run with schedd, then in the store for the next
// replica. If any step fails the run ends as when its replica is lost.
func (r *run) handOver(ctx context.Context) {
	if err := r.tryHandOver(ctx); err != nil {
		r.a.log.Warn("agentd: hand over run", "run_id", r.claim.RunID, "err", err)
		return
	}
	r.a.metrics.handover(handoverLeft)
	r.a.log.Info("agentd: run handed over", "run_id", r.claim.RunID)
}

func (r *run) tryHandOver(ctx context.Context) error {
	r.checkpoints.leave()
	body, err := json.Marshal(r.state())
	if err != nil {
		return fmt.Errorf("encode state: %w", err)
	}
	if err := r.send(&scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_HandOver{HandOver: &scheddpb.AgentRunHandOver{State: body}}}); err != nil {
		return fmt.Errorf("leave run with schedd: %w", err)
	}
	// schedd ends the stream without an error once it holds the run.
	if _, err := r.stream.Recv(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("schedd did not take the run: %w", err)
	}
	// A renewal after the hand-over would shorten the time it has.
	r.stopLease()
	<-r.leaseDone
	return r.a.handoverStore().HandOverRun(ctx, r.claim.RunID, r.claim.LeaseToken, api.AgentRunHandoverSec*time.Second)
}

// adopt takes over runs other replicas handed over, until ctx ends. It also
// does with RunHandover off, so turning that off loses no run.
func (a *Agentd) adopt(ctx context.Context, wg *sync.WaitGroup) {
	hs := a.handoverStore()
	if hs == nil {
		return
	}
	for {
		handed, found, err := hs.AdoptRun(ctx, a.cfg.Owner, a.cfg.LeaseTTL)
		if err != nil && ctx.Err() == nil {
			a.log.Warn("agentd: adopt runs", "err", err)
		}
		if found {
			wg.Add(1)
			go func() {
				defer wg.Done()
				a.resume(ctx, handed)
			}()
			continue
		}
		if !sleep(ctx, adoptInterval) {
			return
		}
	}
}

// AdoptOnce takes over one run handed over and drives it to the end. It
// reports whether there was one.
func (a *Agentd) AdoptOnce(ctx context.Context) (bool, error) {
	hs := a.handoverStore()
	if hs == nil {
		return false, nil
	}
	handed, found, err := hs.AdoptRun(ctx, a.cfg.Owner, a.cfg.LeaseTTL)
	if err != nil || !found {
		return false, err
	}
	a.resume(ctx, handed)
	return true, nil
}

// resume drives an adopted run. It takes no claim slot: it was already
// running, and waiting for a slot would lose it.
func (a *Agentd) resume(ctx context.Context, handed agentstore.HandedRun) {
	defer a.cancels.watch(handed.RunID)()
	live, end := a.liveContext(ctx)
	defer end()
	runCtx, stop := context.WithCancel(live)
	defer stop()
	r := &run{a: a, claim: agentstore.Claim{RunID: handed.RunID, AccountID: handed.AccountID, LeaseToken: handed.LeaseToken},
		stopRun: stop, runCtx: runCtx, running: true, proceeded: true}
	r.checkpoints.run = r
	r.startLease(runCtx)
	if err := r.attach(ctx); err != nil {
		r.notAttached(ctx, err)
		return
	}
	a.metrics.handover(handoverAdopted)
	a.log.Info("agentd: run adopted", "run_id", handed.RunID)
	if a.handsOver() {
		//nolint:contextcheck // shutdown runs because ctx ended; the run's own context bounds it.
		defer context.AfterFunc(ctx, r.shutdown)()
	}
	if r.creditMaxSec > 0 {
		//nolint:contextcheck // credit polling lives as long as the run's stream (runCtx).
		go r.grantCredit(runCtx)
	}
	//nolint:contextcheck // live is ctx, or outlives it for a hand-over.
	r.receive(live)
}

// attach opens the run's stream again. schedd may be restarting too, so an
// unavailable one is tried again until schedd would have stopped the run.
func (r *run) attach(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, api.AgentRunHandoverSec*time.Second)
	defer cancel()
	for {
		//nolint:contextcheck // the stream lives as long as the run (runCtx), not this attempt.
		err := r.tryAttach()
		if err == nil || status.Code(err) != codes.Unavailable {
			return err
		}
		if !sleep(ctx, attachRetry) {
			return errors.Join(ctx.Err(), err)
		}
	}
}

func (r *run) tryAttach() error {
	stream, err := r.a.schedd.RunAgent(r.runCtx, grpc.MaxCallRecvMsgSize(recvMaxBytes))
	if err != nil {
		return err
	}
	if err := stream.Send(&scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Attach{Attach: &scheddpb.AgentRunAttach{
		RunId: r.claim.RunID, LeaseToken: r.claim.LeaseToken}}}); err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	event, err := stream.Recv()
	if err != nil {
		return err
	}
	if event.GetAttached() == nil {
		return status.Error(codes.Internal, "schedd did not answer attach")
	}
	var state handoverState
	if err := json.Unmarshal(event.GetAttached().GetState(), &state); err != nil {
		return status.Errorf(codes.Internal, "read the run's state: %v", err)
	}
	r.restore(state)
	r.sendMu.Lock()
	r.stream = stream
	r.sendMu.Unlock()
	r.mu.Lock()
	cancelled := r.cancel
	r.mu.Unlock()
	if cancelled { // Requested before there was a stream to send it on.
		r.sendCancel()
	}
	return nil
}

// notAttached gives the run back when this replica stops too. When schedd no
// longer has it, the run starts again or fails, as when its machine is lost
// (ADR-20261224110000).
func (r *run) notAttached(ctx context.Context, err error) {
	r.stopLease()
	<-r.leaseDone
	r.mu.Lock()
	lost := r.lost
	r.mu.Unlock()
	if lost {
		return
	}
	if ctx.Err() != nil {
		back, cancel := context.WithTimeout(context.WithoutCancel(ctx), handBackTimeout)
		defer cancel()
		if err := r.a.handoverStore().HandOverRun(back, r.claim.RunID, r.claim.LeaseToken, api.AgentRunHandoverSec*time.Second); err != nil {
			r.a.log.Warn("agentd: give back run", "run_id", r.claim.RunID, "err", err)
		}
		return
	}
	r.a.metrics.handover(handoverLost)
	r.a.log.Warn("agentd: run handed over is gone", "run_id", r.claim.RunID, "err", err)
	if r.restart(ctx) {
		return
	}
	r.finish(ctx, agentstore.Finish{State: agentstore.StateFailed, OutcomeCode: agentstore.LostTransport,
		OutcomeMessage: "the run's machine was lost while Gregale restarted"})
}
