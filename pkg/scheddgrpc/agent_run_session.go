package scheddgrpc

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// agentRunSession is one agent run in flight. It outlives the stream it
// started on when agentd hands it over (ADR-20261225190100): its events wait
// until the next agentd attaches. A stream that breaks without a hand-over
// ends the run.
type agentRunSession struct {
	runID, leaseToken string
	// ctx is the runner's; stop ends it.
	ctx  context.Context
	stop context.CancelFunc

	proceedOnce, cancelOnce sync.Once
	proceed, cancel         chan struct{}
	// extend holds the latest credit agentd sent (ADR-20261027090016
	// amendment 3); an older credit not yet forwarded is replaced.
	extend chan time.Duration

	// done closes once the runner returned result and err.
	done   chan struct{}
	result agentrunproto.Result
	err    error

	// mu orders the events sent with pausing, handing over and attaching.
	mu sync.Mutex
	// out is the attached stream; nil while the run is paused, and resumed
	// then closes when one attaches.
	out     *agentRunStream
	resumed chan struct{}
	// ending is set once the run's workspace or end is on its way, which
	// cannot be split over two streams.
	ending bool
	// state is what the agentd that left wants the next one to know.
	state []byte
}

// agentRunStream is one agentd stream of a session. The session's mu guards
// its fields.
type agentRunStream struct {
	scheddpb.Schedd_RunAgentServer
	paused, released bool
	// handedOver closes when released is set: the stream ends, the run
	// goes on.
	handedOver chan struct{}
}

func newAgentRunSession(stream scheddpb.Schedd_RunAgentServer, runID, leaseToken string) (*agentRunSession, *agentRunStream) {
	out := newAgentRunStream(stream)
	ctx, stop := context.WithCancel(context.WithoutCancel(stream.Context()))
	return &agentRunSession{runID: runID, leaseToken: leaseToken, ctx: ctx, stop: stop, proceed: make(chan struct{}),
		cancel: make(chan struct{}), extend: make(chan time.Duration, 1), done: make(chan struct{}), out: out}, out
}

func newAgentRunStream(stream scheddpb.Schedd_RunAgentServer) *agentRunStream {
	return &agentRunStream{Schedd_RunAgentServer: stream, handedOver: make(chan struct{})}
}

func (s *agentRunSession) cancelRun() { s.cancelOnce.Do(func() { close(s.cancel) }) }

// emit sends one event, waiting while the run is paused: the guest's output
// then waits too, so none is lost.
func (s *agentRunSession) emit(ev *scheddpb.AgentRunEvent) error {
	for {
		s.mu.Lock()
		if s.out != nil {
			s.ending = s.ending || ev.GetOutput().GetStream() == agentrunproto.StreamWorkspace
			err := s.out.Send(ev)
			s.mu.Unlock()
			return err
		}
		resumed := s.resumed
		s.mu.Unlock()
		select {
		case <-resumed:
		case <-s.ctx.Done():
			return s.ctx.Err()
		}
	}
}

// serve sends the run's end on out, or returns early when the run is handed
// over. A broken stream stops the run.
func (s *agentRunSession) serve(out *agentRunStream) error {
	select {
	case <-out.handedOver:
		return nil
	case <-out.Context().Done():
		return s.broken(out)
	case <-s.done:
	}
	s.mu.Lock()
	if out.paused {
		// The next agentd gets the end.
		s.mu.Unlock()
		select {
		case <-out.handedOver:
			return nil
		case <-out.Context().Done():
			return s.broken(out)
		}
	}
	defer s.mu.Unlock()
	defer s.stop()
	s.ending = true
	if s.err != nil {
		return agentRunStatus(s.err)
	}
	body, err := json.Marshal(s.result)
	if err != nil {
		return status.Error(codes.Internal, "schedd could not encode the agent run result")
	}
	return out.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Result{Result: &scheddpb.AgentRunResult{Result: body}}})
}

// broken ends a run whose stream broke, unless it was handed over first.
func (s *agentRunSession) broken(out *agentRunStream) error {
	s.mu.Lock()
	released := out.released
	s.mu.Unlock()
	if released {
		return nil
	}
	s.cancelRun()
	s.stop()
	<-s.done
	if s.err != nil {
		return agentRunStatus(s.err)
	}
	return status.FromContextError(out.Context().Err()).Err()
}

// pause answers a detach. It is ignored before proceed, when agentd still
// queues the run again itself, and once the run is ending.
func (s *agentRunSession) pause(out *agentRunStream) {
	select {
	case <-s.proceed:
	default:
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ending || s.out != out {
		return
	}
	if err := out.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Detached{Detached: &scheddpb.AgentRunDetached{}}}); err != nil {
		return // The stream broke; serve stops the run.
	}
	s.out, s.resumed, out.paused = nil, make(chan struct{}), true
}

// attach answers with the state handed over and sends the run's events on
// out from now on.
func (s *agentRunSession) attach(out *agentRunStream) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := out.Send(&scheddpb.AgentRunEvent{Frame: &scheddpb.AgentRunEvent_Attached{Attached: &scheddpb.AgentRunAttached{State: s.state}}}); err != nil {
		return err
	}
	s.out, s.state = out, nil
	close(s.resumed)
	return nil
}

// watch reads agentd's frames after the first: proceed lets the placed run
// boot; cancel cancels; extend carries the run's credit on to vmmd; detach
// and hand_over pass the run on. A clean half-close is none of them.
func (s *agentRunSession) watch(out *agentRunStream, held *heldAgentRuns) {
	for {
		frame, err := out.Recv()
		if err != nil {
			s.mu.Lock()
			released := out.released
			s.mu.Unlock()
			if !errors.Is(err, io.EOF) && !released {
				s.cancelRun()
			}
			return
		}
		switch {
		case frame.GetProceed() != nil:
			s.proceedOnce.Do(func() { close(s.proceed) })
		case frame.GetCancel() != nil:
			s.cancelRun()
		case frame.GetExtend() != nil:
			latestCredit(s.extend, time.Duration(frame.GetExtend().GetCreditMs())*time.Millisecond)
		case frame.GetDetach() != nil:
			s.pause(out)
		case frame.GetHandOver() != nil:
			s.handOver(out, frame.GetHandOver().GetState(), held)
		}
	}
}

// handOver keeps a paused run for the next agentd. State over its limit is
// refused by doing nothing: agentd gives up, and the run ends with its
// stream as if there were no hand-over.
func (s *agentRunSession) handOver(out *agentRunStream, state []byte, held *heldAgentRuns) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !out.paused || out.released || len(state) > api.AgentRunHandoverStateMaxBytes {
		return
	}
	s.state, out.released = state, true
	held.put(s)
	close(out.handedOver)
}

// heldAgentRuns are the runs handed over and not attached yet.
type heldAgentRuns struct {
	mu   sync.Mutex
	runs map[string]heldAgentRun
	// grace is how long a run waits; zero: api.AgentRunHandoverSec.
	grace time.Duration
}

type heldAgentRun struct {
	session *agentRunSession
	timer   *time.Timer
}

// put holds the session until an agentd takes it or its grace ends, which
// stops it.
func (h *heldAgentRuns) put(s *agentRunSession) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.runs == nil {
		h.runs = map[string]heldAgentRun{}
	}
	grace := h.grace
	if grace <= 0 {
		grace = api.AgentRunHandoverSec * time.Second
	}
	h.runs[s.runID] = heldAgentRun{session: s, timer: time.AfterFunc(grace, func() {
		if h.drop(s) {
			s.cancelRun()
			s.stop()
		}
	})}
}

// drop forgets s and reports whether it was still held.
func (h *heldAgentRuns) drop(s *agentRunSession) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.runs[s.runID].session != s {
		return false
	}
	delete(h.runs, s.runID)
	return true
}

// take returns the held run, once, to an agentd that knows its lease token.
func (h *heldAgentRuns) take(runID, leaseToken string) *agentRunSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	held, ok := h.runs[runID]
	if !ok || leaseToken == "" || subtle.ConstantTimeCompare([]byte(held.session.leaseToken), []byte(leaseToken)) != 1 {
		return nil
	}
	held.timer.Stop()
	delete(h.runs, runID)
	return held.session
}
