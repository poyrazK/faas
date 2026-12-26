// adr: 20261225190100
package agentd_test

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/wire"
)

// stepRunner is schedd's runner behind the real RunAgent server: it prints
// what the test sends, and succeeds once print closes.
type stepRunner struct {
	print   chan string
	started chan struct{}
	ended   chan struct{}
	stopped bool
	// stream names the stream of what is printed; nil: standard output.
	stream func(text string) (stream, chunk string)
}

func (f *stepRunner) Run(ctx context.Context, a sched.AgentRunAdmission, _ agentrunproto.Request, placed func(sched.AgentRunPlacement) error, hooks sched.AgentRunHooks, cancel <-chan struct{}) (agentrunproto.Result, error) {
	defer close(f.ended)
	if err := placed(sched.AgentRunPlacement{Instance: sched.AgentRunInstanceID(a.RunID, a.Attempt), NodeID: "agents-1"}); err != nil {
		return agentrunproto.Result{}, err
	}
	close(f.started)
	for {
		select {
		case text, more := <-f.print:
			if !more {
				return agentrunproto.Result{Status: agentrunproto.StatusSucceeded}, nil
			}
			stream := "stdout"
			if f.stream != nil {
				stream, text = f.stream(text)
			}
			if err := hooks.Output(ctx, stream, []byte(text)); err != nil {
				return agentrunproto.Result{}, err
			}
		case <-cancel:
			f.stopped = true
			return agentrunproto.Result{Status: agentrunproto.StatusCancelled, ExitCode: 143}, nil
		case <-ctx.Done():
			f.stopped = true
			return agentrunproto.Result{}, ctx.Err()
		}
	}
}

// newSchedd serves the real RunAgent on runner.
func newSchedd(t *testing.T, runner *stepRunner) scheddpb.ScheddClient {
	t.Helper()
	srv := grpc.NewServer()
	scheddpb.RegisterScheddServer(srv, scheddgrpc.New(nil, wire.NewOpsMetrics("schedd_handover_test"), nil).WithAgentRunner(runner))
	lis := bufconn.Listen(1 << 20)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(func() { srv.Stop(); _ = lis.Close() })
	conn, err := grpc.NewClient("passthrough://bufnet", grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return lis.Dial() }))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return scheddpb.NewScheddClient(conn)
}

func handoverReplica(store agentd.Store, schedd scheddpb.ScheddClient, owner string) *agentd.Agentd {
	return agentd.New(store, schedd, agentd.Config{Owner: owner, LeaseTTL: 3 * time.Second, RunHandover: true}, nil)
}

// startHandover runs a run on one replica until it printed "one", stops the
// replica, and returns the run's lease token.
func startHandover(t *testing.T, store *agentstore.Store, schedd scheddpb.ScheddClient, runner *stepRunner, printed func(string)) {
	t.Helper()
	startHandoverOn(t, handoverReplica(store, schedd, "agentd-1"), runner, printed)
}

func startHandoverOn(t *testing.T, replica *agentd.Agentd, runner *stepRunner, printed func(string)) {
	t.Helper()
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	done := make(chan error, 1)
	go func() { _, err := replica.ClaimOnce(ctx); done <- err }()
	select {
	case <-runner.started:
	case <-time.After(10 * time.Second):
		t.Fatal("the run did not start")
	}
	runner.print <- "one\n"
	printed("one")
	stop()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the first replica did not stop")
	}
}

// A run outlives the agentd that started it: the next one gets the rest of
// its output and its result, with the log of both.
func TestRunSurvivesAnAgentdRestart(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	runner := &stepRunner{print: make(chan string, 8), started: make(chan struct{}), ended: make(chan struct{})}
	schedd := newSchedd(t, runner)
	id := queueRun(t, store, "codex")
	lease := func() (token string, owned bool) {
		if err := pool.QueryRow(ctx, `SELECT lease_token, lease_owner IS NOT NULL FROM agent_runs WHERE id=$1`, id).Scan(&token, &owned); err != nil {
			t.Fatal(err)
		}
		return token, owned
	}
	var token string
	startHandover(t, store, schedd, runner, func(string) { token, _ = lease() })
	if after, owned := lease(); after != token || owned {
		t.Fatalf("handed over with lease %q (was %q), owned %v", after, token, owned)
	}
	if run := runState(t, store, id); run.State != agentstore.StateRunning {
		t.Fatalf("run between two agentds %+v", run)
	}
	runner.print <- "two\n"
	close(runner.print)

	adopted, err := handoverReplica(store, schedd, "agentd-2").AdoptOnce(ctx)
	if err != nil || !adopted {
		t.Fatalf("adopt %v %v", adopted, err)
	}
	if run := runState(t, store, id); run.State != agentstore.StateSucceeded {
		t.Fatalf("run %+v", run)
	}
	var log string
	if err := pool.QueryRow(ctx, `SELECT log_tail FROM agent_run_outputs WHERE run_id=$1`, id).Scan(&log); err != nil ||
		strings.TrimSpace(log) != "one\ntwo" {
		t.Fatalf("log %q %v", log, err)
	}
	if runner.stopped {
		t.Fatal("the run was stopped")
	}
}

// A cancel asked for while no agentd drives the run reaches it afterwards.
func TestCancelBetweenTwoAgentds(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	runner := &stepRunner{print: make(chan string, 8), started: make(chan struct{}), ended: make(chan struct{})}
	schedd := newSchedd(t, runner)
	id := queueRun(t, store, "codex")
	startHandover(t, store, schedd, runner, func(string) {})
	if _, err := store.CancelRun(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	if adopted, err := handoverReplica(store, schedd, "agentd-2").AdoptOnce(ctx); err != nil || !adopted {
		t.Fatalf("adopt %v %v", adopted, err)
	}
	if run := runState(t, store, id); run.State != agentstore.StateCancelled || !runner.stopped {
		t.Fatalf("run %+v, stopped %v", run, runner.stopped)
	}
}

// When schedd restarted too, the run's machine is gone and the run fails at
// once instead of waiting for its lease.
func TestAdoptedRunIsGone(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	runner := &stepRunner{print: make(chan string, 8), started: make(chan struct{}), ended: make(chan struct{})}
	id := queueRun(t, store, "codex")
	startHandover(t, store, newSchedd(t, runner), runner, func(string) {})
	restarted := newSchedd(t, &stepRunner{print: make(chan string), started: make(chan struct{}), ended: make(chan struct{})})
	if adopted, err := handoverReplica(store, restarted, "agentd-2").AdoptOnce(ctx); err != nil || !adopted {
		t.Fatalf("adopt %v %v", adopted, err)
	}
	if run := runState(t, store, id); run.State != agentstore.StateFailed || run.OutcomeCode != "transport_failed" {
		t.Fatalf("run %+v", run)
	}
}

// A conversation's turn keeps what it said before the hand-over, and the next
// turn starts after it.
func TestConversationTurnSurvivesAnAgentdRestart(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	if _, _, err := store.CreateAgent(ctx, account, "talker", "", agentstore.VersionSpec{
		Harness:        agentstore.Harness{Image: "ghcr.io/acme/agent:1", Run: []string{"codex", "{prompt}"}},
		PromptTemplate: "go", RAMMB: 1024, TimeoutSec: 60}, 10); err != nil {
		t.Fatal(err)
	}
	limits := agentstore.ConversationLimits{Open: 5, Runs: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}}
	conv, _, err := store.StartConversation(ctx, agentstore.NewConversation{AccountID: account, Agent: "talker", Limits: limits,
		Message: &agentstore.NewMessage{Content: "first"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.SendMessage(ctx, account, conv.ID, agentstore.NewMessage{Content: "second"}, limits); err != nil {
		t.Fatal(err)
	}
	runner := &stepRunner{print: make(chan string, 8), started: make(chan struct{}), ended: make(chan struct{})}
	schedd := newSchedd(t, runner)
	startHandover(t, store, schedd, runner, func(string) {})
	runner.print <- "two\n"
	close(runner.print)
	next := handoverReplica(store, schedd, "agentd-2").WithConversations(store, nil)
	if adopted, err := next.AdoptOnce(ctx); err != nil || !adopted {
		t.Fatalf("adopt %v %v", adopted, err)
	}
	messages, err := store.ConversationMessages(ctx, account, conv.ID, 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	var reply string
	var turns int
	for _, m := range messages {
		if m.Role == agentstore.RoleAssistant && m.Content != "" {
			reply = m.Content
		}
		if m.Role == agentstore.RoleUser && m.RunID != "" {
			turns++
		}
	}
	if reply != "one\ntwo" || turns != 2 {
		t.Fatalf("reply %q, %d turns started; messages %+v", reply, turns, messages)
	}
}

// With restarts on, a run whose machine went with schedd starts again as its
// next attempt instead of failing (ADR-20261224110000).
func TestAdoptedRunThatIsGoneStartsAgain(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	runner := &stepRunner{print: make(chan string, 8), started: make(chan struct{}), ended: make(chan struct{})}
	id := queueRun(t, store, "codex")
	startHandover(t, store, newSchedd(t, runner), runner, func(string) {})
	restarted := newSchedd(t, &stepRunner{print: make(chan string), started: make(chan struct{}), ended: make(chan struct{})})
	next := agentd.New(store, restarted, agentd.Config{Owner: "agentd-2", LeaseTTL: 3 * time.Second, RestartLostRuns: true}, nil)
	if adopted, err := next.AdoptOnce(ctx); err != nil || !adopted {
		t.Fatalf("adopt %v %v", adopted, err)
	}
	if run := runState(t, store, id); run.State != agentstore.StateQueued || run.Attempt != 2 {
		t.Fatalf("run %+v", run)
	}
}
