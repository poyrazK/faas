// adr: 20261225190100
package scheddgrpc_test

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	handoverRun   = "11111111-2222-3333-4444-555555555555"
	handoverToken = "66666666-2222-3333-4444-555555555555"
)

// stepRunner prints what the test sends on print, and ends when it closes.
type stepRunner struct {
	print chan string
	// ended closes when the run ends; stopped tells how.
	ended   chan struct{}
	stopped bool
}

func newStepRunner() *stepRunner {
	return &stepRunner{print: make(chan string, 16), ended: make(chan struct{})}
}

func (f *stepRunner) Run(ctx context.Context, a sched.AgentRunAdmission, _ agentrunproto.Request, placed func(sched.AgentRunPlacement) error, hooks sched.AgentRunHooks, cancel <-chan struct{}) (agentrunproto.Result, error) {
	defer close(f.ended)
	if err := placed(sched.AgentRunPlacement{Instance: sched.AgentRunInstanceID(a.RunID, a.Attempt), NodeID: "agents-1"}); err != nil {
		return agentrunproto.Result{}, err
	}
	for {
		select {
		case text, more := <-f.print:
			if !more {
				return agentrunproto.Result{Status: agentrunproto.StatusSucceeded}, nil
			}
			if err := hooks.Output(ctx, "stdout", []byte(text)); err != nil {
				return agentrunproto.Result{}, err
			}
		case <-cancel:
			f.stopped = true
			return agentrunproto.Result{Status: agentrunproto.StatusCancelled}, nil
		case <-ctx.Done():
			f.stopped = true
			return agentrunproto.Result{}, ctx.Err()
		}
	}
}

func (f *stepRunner) wantStopped(t *testing.T) {
	t.Helper()
	select {
	case <-f.ended:
		if !f.stopped {
			t.Fatal("the run ended by itself")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the run was not stopped")
	}
}

func recvAgentRun(t *testing.T, stream scheddpb.Schedd_RunAgentClient) *scheddpb.AgentRunEvent {
	t.Helper()
	ev, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

func wantAgentRunOutput(t *testing.T, stream scheddpb.Schedd_RunAgentClient, want string) {
	t.Helper()
	if ev := recvAgentRun(t, stream); string(ev.GetOutput().GetChunk()) != want {
		t.Fatalf("event %v, want output %q", ev, want)
	}
}

func sendAgentRun(t *testing.T, stream scheddpb.Schedd_RunAgentClient, frame *scheddpb.AgentRunRequest) {
	t.Helper()
	if err := stream.Send(frame); err != nil {
		t.Fatal(err)
	}
}

// startStepRun returns the stream of a booted run that printed "one".
func startStepRun(t *testing.T, client scheddpb.ScheddClient, runner *stepRunner) (scheddpb.Schedd_RunAgentClient, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := client.RunAgent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sendAgentRun(t, stream, agentRunStartFrame(t, "codex"))
	if recvAgentRun(t, stream).GetPlaced() == nil {
		t.Fatal("not placed")
	}
	sendAgentRun(t, stream, agentRunProceedFrame)
	runner.print <- "one"
	wantAgentRunOutput(t, stream, "one")
	return stream, cancel
}

func detachFrame() *scheddpb.AgentRunRequest {
	return &scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Detach{Detach: &scheddpb.AgentRunDetach{}}}
}

func handOverFrame(state []byte) *scheddpb.AgentRunRequest {
	return &scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_HandOver{HandOver: &scheddpb.AgentRunHandOver{State: state}}}
}

func handOverStepRun(t *testing.T, stream scheddpb.Schedd_RunAgentClient, state string) {
	t.Helper()
	sendAgentRun(t, stream, detachFrame())
	if ev := recvAgentRun(t, stream); ev.GetDetached() == nil {
		t.Fatalf("event %v, want detached", ev)
	}
	sendAgentRun(t, stream, handOverFrame([]byte(state)))
	if _, err := stream.Recv(); !errors.Is(err, io.EOF) {
		t.Fatalf("stream ended with %v, want a clean end", err)
	}
}

func attachStepRun(t *testing.T, client scheddpb.ScheddClient, token string) scheddpb.Schedd_RunAgentClient {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	stream, err := client.RunAgent(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sendAgentRun(t, stream, &scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Attach{Attach: &scheddpb.AgentRunAttach{
		RunId: handoverRun, LeaseToken: token}}})
	return stream
}

// A run handed over keeps running and loses no output; only an agentd that
// knows its lease token gets it, once.
func TestAgentRunHandOver(t *testing.T) {
	runner := newStepRunner()
	client := agentRunScheddClient(t, runner)
	first, _ := startStepRun(t, client, runner)
	handOverStepRun(t, first, "note 1")
	runner.print <- "two"
	runner.print <- "three"

	if _, err := attachStepRun(t, client, "another token").Recv(); status.Code(err) != codes.NotFound {
		t.Fatalf("a wrong token attached: %v", err)
	}
	second := attachStepRun(t, client, handoverToken)
	if ev := recvAgentRun(t, second); string(ev.GetAttached().GetState()) != "note 1" {
		t.Fatalf("event %v, want the state", ev)
	}
	wantAgentRunOutput(t, second, "two")
	wantAgentRunOutput(t, second, "three")
	if _, err := attachStepRun(t, client, handoverToken).Recv(); status.Code(err) != codes.NotFound {
		t.Fatalf("an attached run was attached again: %v", err)
	}

	// The run may change agentd again, and end while none is attached.
	handOverStepRun(t, second, "note 2")
	close(runner.print)
	<-runner.ended
	third := attachStepRun(t, client, handoverToken)
	if ev := recvAgentRun(t, third); string(ev.GetAttached().GetState()) != "note 2" {
		t.Fatalf("event %v, want the state", ev)
	}
	if ev := recvAgentRun(t, third); ev.GetResult() == nil {
		t.Fatalf("event %v, want the result", ev)
	}
	if _, err := third.Recv(); !errors.Is(err, io.EOF) || runner.stopped {
		t.Fatalf("end %v, stopped %v", err, runner.stopped)
	}
}

// A run that is not handed over, or that nobody takes, stops.
func TestAgentRunStopsWithoutAHandOver(t *testing.T) {
	t.Run("the stream breaks", func(t *testing.T) {
		runner := newStepRunner()
		_, cancel := startStepRun(t, agentRunScheddClient(t, runner), runner)
		cancel()
		runner.wantStopped(t)
	})
	t.Run("the stream breaks after detach", func(t *testing.T) {
		runner := newStepRunner()
		stream, cancel := startStepRun(t, agentRunScheddClient(t, runner), runner)
		sendAgentRun(t, stream, detachFrame())
		if recvAgentRun(t, stream).GetDetached() == nil {
			t.Fatal("not detached")
		}
		cancel()
		runner.wantStopped(t)
	})
	t.Run("the attached stream breaks", func(t *testing.T) {
		runner := newStepRunner()
		client := agentRunScheddClient(t, runner)
		stream, _ := startStepRun(t, client, runner)
		handOverStepRun(t, stream, "note")
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		second, err := client.RunAgent(ctx)
		if err != nil {
			t.Fatal(err)
		}
		sendAgentRun(t, second, &scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Attach{Attach: &scheddpb.AgentRunAttach{
			RunId: handoverRun, LeaseToken: handoverToken}}})
		if recvAgentRun(t, second).GetAttached() == nil {
			t.Fatal("not attached")
		}
		cancel()
		runner.wantStopped(t)
	})
	t.Run("nobody attaches", func(t *testing.T) {
		runner := newStepRunner()
		client := agentRunScheddClientWith(t, runner, func(s *scheddgrpc.Server) { s.SetAgentRunHandoverGrace(20 * time.Millisecond) })
		stream, _ := startStepRun(t, client, runner)
		handOverStepRun(t, stream, "note")
		runner.wantStopped(t)
		if _, err := attachStepRun(t, client, handoverToken).Recv(); status.Code(err) != codes.NotFound {
			t.Fatalf("a stopped run was attached: %v", err)
		}
	})
	t.Run("the state is too large", func(t *testing.T) {
		runner := newStepRunner()
		stream, cancel := startStepRun(t, agentRunScheddClient(t, runner), runner)
		sendAgentRun(t, stream, detachFrame())
		if recvAgentRun(t, stream).GetDetached() == nil {
			t.Fatal("not detached")
		}
		sendAgentRun(t, stream, handOverFrame(make([]byte, api.AgentRunHandoverStateMaxBytes+1)))
		cancel()
		runner.wantStopped(t)
	})
}

// Before proceed agentd queues the run again itself, and a workspace cannot
// be split over two streams: both ignore detach.
func TestAgentRunIgnoresDetach(t *testing.T) {
	runner := newStepRunner()
	stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sendAgentRun(t, stream, agentRunStartFrame(t, "codex"))
	if recvAgentRun(t, stream).GetPlaced() == nil {
		t.Fatal("not placed")
	}
	sendAgentRun(t, stream, detachFrame())
	sendAgentRun(t, stream, agentRunProceedFrame)
	runner.print <- "one"
	wantAgentRunOutput(t, stream, "one")
	close(runner.print)
	if ev := recvAgentRun(t, stream); ev.GetResult() == nil {
		t.Fatalf("event %v, want the result", ev)
	}

	saving := &workspaceRunner{}
	stream, err = agentRunScheddClient(t, saving).RunAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	sendAgentRun(t, stream, agentRunStartFrame(t, "codex"))
	if recvAgentRun(t, stream).GetPlaced() == nil {
		t.Fatal("not placed")
	}
	sendAgentRun(t, stream, agentRunProceedFrame)
	wantAgentRunOutput(t, stream, "half")
	sendAgentRun(t, stream, detachFrame())
	// The extend frame after it is read only once detach was handled.
	sendAgentRun(t, stream, &scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Extend{Extend: &scheddpb.AgentRunExtend{CreditMs: 1}}})
	wantAgentRunOutput(t, stream, "rest")
	if ev := recvAgentRun(t, stream); ev.GetResult() == nil {
		t.Fatalf("event %v, want the result", ev)
	}
}

// workspaceRunner sends half a workspace, waits for a credit, and sends the
// rest.
type workspaceRunner struct{}

func (f *workspaceRunner) Run(ctx context.Context, a sched.AgentRunAdmission, _ agentrunproto.Request, placed func(sched.AgentRunPlacement) error, hooks sched.AgentRunHooks, _ <-chan struct{}) (agentrunproto.Result, error) {
	if err := placed(sched.AgentRunPlacement{Instance: sched.AgentRunInstanceID(a.RunID, a.Attempt), NodeID: "agents-1"}); err != nil {
		return agentrunproto.Result{}, err
	}
	_ = hooks.Output(ctx, agentrunproto.StreamWorkspace, []byte("half"))
	select {
	case <-hooks.Extend:
	case <-ctx.Done():
		return agentrunproto.Result{}, ctx.Err()
	}
	_ = hooks.Output(ctx, agentrunproto.StreamWorkspace, []byte("rest"))
	return agentrunproto.Result{Status: agentrunproto.StatusSucceeded}, nil
}
