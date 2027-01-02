// adr: 20261027090010, 20261027090014
package scheddgrpc_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sched"
	"github.com/onebox-faas/faas/pkg/scheddgrpc"
	"github.com/onebox-faas/faas/pkg/wire"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"
	"google.golang.org/protobuf/proto"
)

// fakeAgentRunner plays sched.AgentRunner: it places, boots, prints and
// answers, or fails with err before placing.
type fakeAgentRunner struct {
	admission sched.AgentRunAdmission
	err       error
	cancelled bool
	booted    bool
	// usage, when set, is reported after the output; runErr then fails the
	// booted run.
	usage  *sched.AgentRunUsage
	runErr error
}

func (f *fakeAgentRunner) Run(ctx context.Context, a sched.AgentRunAdmission, run agentrunproto.Request, placed func(sched.AgentRunPlacement) error, hooks sched.AgentRunHooks, cancel <-chan struct{}) (agentrunproto.Result, error) {
	f.admission = a
	if f.err != nil {
		return agentrunproto.Result{}, f.err
	}
	if err := placed(sched.AgentRunPlacement{Instance: sched.AgentRunInstanceID(a.RunID, a.Attempt), NodeID: "agents-1"}); err != nil {
		return agentrunproto.Result{}, err
	}
	f.booted = true
	_ = hooks.Booted(ctx, "WAKE_COLD_BOOT", 900)
	_ = hooks.Output(ctx, "stdout", []byte("ran "+run.Command[0]))
	if f.usage != nil {
		_ = hooks.Usage(ctx, *f.usage)
	}
	if f.runErr != nil {
		return agentrunproto.Result{}, f.runErr
	}
	if run.Command[0] == "wait-for-cancel" {
		select {
		case <-cancel:
			f.cancelled = true
			return agentrunproto.Result{Status: agentrunproto.StatusCancelled, ExitCode: 143}, nil
		case <-time.After(5 * time.Second):
		}
	}
	return agentrunproto.Result{Status: agentrunproto.StatusSucceeded}, nil
}

func agentRunScheddClient(t *testing.T, runner scheddgrpc.AgentRunRunner) scheddpb.ScheddClient {
	t.Helper()
	return agentRunScheddClientWith(t, runner, func(*scheddgrpc.Server) {})
}

func agentRunScheddClientWith(t *testing.T, runner scheddgrpc.AgentRunRunner, tune func(*scheddgrpc.Server)) scheddpb.ScheddClient {
	t.Helper()
	srv := grpc.NewServer()
	impl := scheddgrpc.New(&fakeEngine{}, wire.NewOpsMetrics("schedd_agent_test"), nil)
	if runner != nil {
		impl.WithAgentRunner(runner)
	}
	tune(impl)
	impl.Register(srv)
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

func agentRunStartFrame(t *testing.T, command string) *scheddpb.AgentRunRequest {
	t.Helper()
	run, err := json.Marshal(agentrunproto.Request{Version: agentrunproto.Version, RunID: "run-1", Command: []string{command},
		TimeoutSec: 30, MaxLogBytes: 1024, MaxResultBytes: 1024, MaxOutputFiles: 1, MaxOutputBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	return &scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Start{Start: &scheddpb.AgentRunStart{
		RunId: "11111111-2222-3333-4444-555555555555", AccountId: "acct", Plan: "pro", RamMb: 2048, Vcpu: 2, CpuMillicores: 2000, Run: run,
		Relay: &scheddpb.AgentRunRelay{LeaseToken: "66666666-2222-3333-4444-555555555555", TenantId: "77777777-2222-3333-4444-555555555555",
			AgentId: "88888888-2222-3333-4444-555555555555", AgentVersion: 2},
	}}}
}

// drainAgentRun reads events until the stream ends, answering placed with
// proceed as agentd does once it has recorded the run as running.
func drainAgentRun(stream scheddpb.Schedd_RunAgentClient) ([]*scheddpb.AgentRunEvent, error) {
	var events []*scheddpb.AgentRunEvent
	for {
		ev, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return events, nil
		}
		if err != nil {
			return events, err
		}
		if ev.GetPlaced() != nil {
			if err := stream.Send(agentRunProceedFrame); err != nil {
				return events, err
			}
		}
		events = append(events, ev)
	}
}

var agentRunProceedFrame = &scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Proceed{Proceed: &scheddpb.AgentRunProceed{}}}

func TestRunAgentRelaysPlacementBootOutputAndResult(t *testing.T) {
	runner := &fakeAgentRunner{}
	stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(agentRunStartFrame(t, "codex")); err != nil {
		t.Fatal(err)
	}
	events, err := drainAgentRun(stream)
	if err != nil || len(events) != 4 {
		t.Fatalf("events %v %v", events, err)
	}
	if events[0].GetPlaced().GetNodeId() != "agents-1" || events[1].GetBooted().GetBootMs() != 900 ||
		string(events[2].GetOutput().GetChunk()) != "ran codex" || events[3].GetResult() == nil {
		t.Fatalf("event order %v", events)
	}
	if runner.admission.RAMMB != 2048 || runner.admission.Plan != api.PlanPro || runner.admission.VCPU != 2 {
		t.Fatalf("admission %+v", runner.admission)
	}
	if relay := runner.admission.Relay; relay == nil || relay.RunID != "11111111-2222-3333-4444-555555555555" ||
		relay.LeaseToken != "66666666-2222-3333-4444-555555555555" || relay.AgentVersion != 2 {
		t.Fatalf("relay %+v", runner.admission.Relay)
	}
}

// adr: 20261027090012 — the version's model-wait pause opt-in reaches
// admission; an older agentd that does not send it gets no pause.
func TestRunAgentCarriesTheModelWaitPauseOptIn(t *testing.T) {
	for _, optIn := range []bool{false, true} {
		runner := &fakeAgentRunner{}
		stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		start := agentRunStartFrame(t, "codex")
		start.GetStart().PauseDuringModelCalls = optIn
		if err := stream.Send(start); err != nil {
			t.Fatal(err)
		}
		if _, err := drainAgentRun(stream); err != nil {
			t.Fatal(err)
		}
		if runner.admission.PauseDuringModelCalls != optIn {
			t.Fatalf("PauseDuringModelCalls = %v, want %v", runner.admission.PauseDuringModelCalls, optIn)
		}
	}
}

func TestRunAgentCancelFrame(t *testing.T) {
	runner := &fakeAgentRunner{}
	stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(agentRunStartFrame(t, "wait-for-cancel")); err != nil {
		t.Fatal(err)
	}
	if ev, err := stream.Recv(); err != nil || ev.GetPlaced() == nil {
		t.Fatalf("placed %v %v", ev, err)
	}
	if err := stream.Send(agentRunProceedFrame); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ { // booted, output
		if _, err := stream.Recv(); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.Send(&scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Cancel{Cancel: &scheddpb.AgentRunCancel{}}}); err != nil {
		t.Fatal(err)
	}
	events, err := drainAgentRun(stream)
	if err != nil || len(events) != 1 || !runner.cancelled {
		t.Fatalf("events %v %v cancelled %v", events, err, runner.cancelled)
	}
}

// A placed run that agentd cancels before proceed never boots.
func TestRunAgentWaitsForProceed(t *testing.T) {
	runner := &fakeAgentRunner{}
	stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Send(agentRunStartFrame(t, "codex")); err != nil {
		t.Fatal(err)
	}
	if ev, err := stream.Recv(); err != nil || ev.GetPlaced() == nil {
		t.Fatalf("placed %v %v", ev, err)
	}
	if err := stream.Send(&scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Cancel{Cancel: &scheddpb.AgentRunCancel{}}}); err != nil {
		t.Fatal(err)
	}
	events, err := drainAgentRun(stream)
	if status.Code(err) != codes.Aborted || len(events) != 0 || runner.booted {
		t.Fatalf("events %v, %v, booted %v", events, err, runner.booted)
	}
}

func TestRunAgentStatusCodes(t *testing.T) {
	code := func(runner scheddgrpc.AgentRunRunner, frame *scheddpb.AgentRunRequest) codes.Code {
		stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(frame)
		_, err = drainAgentRun(stream)
		return status.Code(err)
	}
	start := agentRunStartFrame(t, "codex")
	badRelay := agentRunStartFrame(t, "codex")
	badRelay.GetStart().Relay.LeaseToken = "not-a-lease"
	for name, tc := range map[string]struct {
		runner scheddgrpc.AgentRunRunner
		frame  *scheddpb.AgentRunRequest
		want   codes.Code
	}{
		"off":         {nil, start, codes.Unimplemented},
		"no capacity": {&fakeAgentRunner{err: api.ErrCapacity("full")}, start, codes.ResourceExhausted},
		"wrapped capacity": {&fakeAgentRunner{err: errors.Join(errors.New("sched: agent run admit"), api.ErrCapacity("full"))},
			start, codes.ResourceExhausted},
		"outside the plan": {&fakeAgentRunner{err: &sched.AgentRunInvalidError{Reason: "RAM"}}, start, codes.FailedPrecondition},
		"vmmd failed":      {&fakeAgentRunner{err: errors.New("vmmd gone")}, start, codes.Unavailable},
		"malformed relay":  {&fakeAgentRunner{}, badRelay, codes.InvalidArgument},
		"cancel first": {&fakeAgentRunner{}, &scheddpb.AgentRunRequest{Frame: &scheddpb.AgentRunRequest_Cancel{Cancel: &scheddpb.AgentRunCancel{}}},
			codes.InvalidArgument},
	} {
		if got := code(tc.runner, tc.frame); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// A checkout and its input drive key travel together, and the key must be
// an input drive's.
func TestRunAgentInputDrive(t *testing.T) {
	frame := func(key string, checkout bool) *scheddpb.AgentRunRequest {
		start := agentRunStartFrame(t, "codex")
		var run agentrunproto.Request
		if err := json.Unmarshal(start.GetStart().GetRun(), &run); err != nil {
			t.Fatal(err)
		}
		if checkout {
			run.Checkout = &agentrunproto.Checkout{SHA256: strings.Repeat("a", 64), Bytes: 10, MaxExtractedBytes: 100, MaxEntries: 10}
		}
		body, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		start.GetStart().Run, start.GetStart().InputKey = body, key
		return start
	}
	good := agentrunproto.InputImageKey("acct", strings.Repeat("b", 64))
	for name, tc := range map[string]struct {
		frame *scheddpb.AgentRunRequest
		want  codes.Code
	}{
		"both":             {frame(good, true), codes.OK},
		"no key":           {frame("", true), codes.InvalidArgument},
		"no checkout":      {frame(good, false), codes.InvalidArgument},
		"another artifact": {frame("base/agent-base.ext4", true), codes.InvalidArgument},
		"climbing key":     {frame(agentrunproto.InputKeyPrefix+"../base.ext4", true), codes.InvalidArgument},
		"another account":  {frame(agentrunproto.InputImageKey("other", strings.Repeat("b", 64)), true), codes.InvalidArgument},
	} {
		runner := &fakeAgentRunner{}
		stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(tc.frame)
		if _, err := drainAgentRun(stream); status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
		if tc.want == codes.OK && runner.admission.InputKey != good {
			t.Errorf("%s: input key %q", name, runner.admission.InputKey)
		}
	}
}

// adr: 20261223120000 §6 — image_key names an image Gregale built, nothing else.
func TestAgentRunImageKey(t *testing.T) {
	const built = "apps/sbt-0123456789ab/11111111-1111-4111-8111-111111111111.ext4"
	for key, want := range map[string]codes.Code{built: codes.OK, "apps/shop/11111111-1111-4111-8111-111111111111.ext4": codes.InvalidArgument,
		"base/agent-base.ext4": codes.InvalidArgument} {
		runner := &fakeAgentRunner{}
		stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		start := agentRunStartFrame(t, "codex")
		start.GetStart().ImageKey = key
		_ = stream.Send(start)
		if _, err := drainAgentRun(stream); status.Code(err) != want {
			t.Errorf("%s: %v, want %v", key, err, want)
		}
		if want == codes.OK && runner.admission.ImageKey != key {
			t.Errorf("admission %+v", runner.admission)
		}
	}
}

// A context and its image keys travel together, and each key must name one
// of the account's context images of its kind.
func TestRunAgentContextDrives(t *testing.T) {
	src := agentrunproto.ContextImageKey("acct", agentrunproto.ContextImageSource, strings.Repeat("b", 64))
	deps := agentrunproto.ContextImageKey("acct", agentrunproto.ContextImageDeps, strings.Repeat("c", 64))
	frame := func(srcKey, depsKey string, c *agentrunproto.Context) *scheddpb.AgentRunRequest {
		start := agentRunStartFrame(t, "codex")
		var run agentrunproto.Request
		if err := json.Unmarshal(start.GetStart().GetRun(), &run); err != nil {
			t.Fatal(err)
		}
		run.Context = c
		body, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		start.GetStart().Run, start.GetStart().ContextSrcKey, start.GetStart().ContextDepsKey = body, srcKey, depsKey
		return start
	}
	pkg := agentrunproto.ContextImageKey("acct", agentrunproto.ContextImagePackages, strings.Repeat("d", 64))
	withPkg := func(pkgKey string, c *agentrunproto.Context) *scheddpb.AgentRunRequest {
		start := frame(src, deps, c)
		start.GetStart().ContextPkgKey = pkgKey
		return start
	}
	for name, tc := range map[string]struct {
		frame *scheddpb.AgentRunRequest
		want  codes.Code
	}{
		"source and deps":       {frame(src, deps, &agentrunproto.Context{Deps: true}), codes.OK},
		"with packages":         {withPkg(pkg, &agentrunproto.Context{Deps: true, Packages: true}), codes.OK},
		"packages not declared": {withPkg(pkg, &agentrunproto.Context{Deps: true}), codes.InvalidArgument},
		"packages, no key":      {withPkg("", &agentrunproto.Context{Deps: true, Packages: true}), codes.InvalidArgument},
		"deps as packages":      {withPkg(deps, &agentrunproto.Context{Deps: true, Packages: true}), codes.InvalidArgument},
		"keys, no context":      {frame(src, deps, nil), codes.InvalidArgument},
		"context, no keys":      {frame("", "", &agentrunproto.Context{}), codes.InvalidArgument},
		"deps not declared":     {frame(src, deps, &agentrunproto.Context{}), codes.InvalidArgument},
		"kinds swapped":         {frame(deps, src, &agentrunproto.Context{Deps: true}), codes.InvalidArgument},
		"another artifact":      {frame("base/agent-base.ext4", "", &agentrunproto.Context{}), codes.InvalidArgument},
		"another account":       {frame(agentrunproto.ContextImageKey("other", agentrunproto.ContextImageSource, strings.Repeat("b", 64)), "", &agentrunproto.Context{}), codes.InvalidArgument},
	} {
		runner := &fakeAgentRunner{}
		stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(tc.frame)
		if _, err := drainAgentRun(stream); status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
		if tc.want == codes.OK && (runner.admission.ContextSrcKey != src || runner.admission.ContextDepsKey != deps) {
			t.Errorf("%s: context keys %q %q", name, runner.admission.ContextSrcKey, runner.admission.ContextDepsKey)
		}
		if tc.want == codes.OK && runner.admission.ContextPkgKey != tc.frame.GetStart().GetContextPkgKey() {
			t.Errorf("%s: package key %q", name, runner.admission.ContextPkgKey)
		}
	}
}

// A setup and its image key travel together, and the key must name one of the
// account's setup images.
func TestRunAgentSetupDrive(t *testing.T) {
	good := agentrunproto.SetupImageKey("acct", strings.Repeat("e", 64))
	frame := func(key string, setup bool) *scheddpb.AgentRunRequest {
		start := agentRunStartFrame(t, "codex")
		var run agentrunproto.Request
		if err := json.Unmarshal(start.GetStart().GetRun(), &run); err != nil {
			t.Fatal(err)
		}
		digest := strings.Repeat("b", 64)
		run.Setup, run.Checkout = setup, &agentrunproto.Checkout{SHA256: digest, Bytes: 1, MaxExtractedBytes: 1, MaxEntries: 1}
		body, err := json.Marshal(run)
		if err != nil {
			t.Fatal(err)
		}
		start.GetStart().Run, start.GetStart().InputKey, start.GetStart().SetupKey = body, agentrunproto.InputImageKey("acct", digest), key
		return start
	}
	for name, tc := range map[string]struct {
		frame *scheddpb.AgentRunRequest
		want  codes.Code
	}{
		"setup":           {frame(good, true), codes.OK},
		"no setup":        {frame("", false), codes.OK},
		"key, no setup":   {frame(good, false), codes.InvalidArgument},
		"setup, no key":   {frame("", true), codes.InvalidArgument},
		"another account": {frame(agentrunproto.SetupImageKey("other", strings.Repeat("e", 64)), true), codes.InvalidArgument},
	} {
		runner := &fakeAgentRunner{}
		stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		_ = stream.Send(tc.frame)
		if _, err := drainAgentRun(stream); status.Code(err) != tc.want {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
		if tc.want == codes.OK && runner.admission.SetupKey != tc.frame.GetStart().GetSetupKey() {
			t.Errorf("%s: setup key %q", name, runner.admission.SetupKey)
		}
	}
}

// The usage frame reaches agentd before the result, and before the status
// of a run that failed after it booted (ADR-20261027090011).
func TestRunAgentForwardsUsage(t *testing.T) {
	usage := &sched.AgentRunUsage{Method: 1, Samples: 3, ExpectedSamples: 3, MeasuredMillis: 3000, PausedMillis: 1000,
		PrivateMBMillis: 900_000, UnpausedPrivateMBMillis: 600_000, BillableMBMillis: 616_000, PeakPrivateMB: 300}
	want := &scheddpb.AgentRunUsage{Method: 1, Samples: 3, ExpectedSamples: 3, MeasuredMs: 3000, PausedMs: 1000,
		PrivateMbMs: 900_000, UnpausedPrivateMbMs: 600_000, BillableMbMs: 616_000, PeakPrivateMb: 300}
	for _, tc := range []struct {
		name   string
		runErr error
	}{{name: "succeeded"}, {name: "failed after boot", runErr: errors.New("vmmd went away")}} {
		t.Run(tc.name, func(t *testing.T) {
			stream, err := agentRunScheddClient(t, &fakeAgentRunner{usage: usage, runErr: tc.runErr}).RunAgent(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if err := stream.Send(agentRunStartFrame(t, "codex")); err != nil {
				t.Fatal(err)
			}
			events, err := drainAgentRun(stream)
			if (tc.runErr != nil) != (status.Code(err) == codes.Unavailable) {
				t.Fatalf("stream ended with %v", err)
			}
			if len(events) < 4 || !proto.Equal(events[3].GetUsage(), want) {
				t.Fatalf("events %v", events)
			}
			if tc.runErr == nil && (len(events) != 5 || events[4].GetResult() == nil) {
				t.Fatalf("the result does not follow the usage: %v", events)
			}
		})
	}
}

// ADR-20261027090016 amendment 3: only the newest, largest credit waits to
// be forwarded.
func TestLatestCreditKeepsTheLargest(t *testing.T) {
	ch := make(chan time.Duration, 1)
	scheddgrpc.LatestCredit(ch, 2*time.Second)
	scheddgrpc.LatestCredit(ch, 5*time.Second)
	scheddgrpc.LatestCredit(ch, 3*time.Second)
	if got := <-ch; got != 5*time.Second {
		t.Fatalf("forwarded %v, want 5s", got)
	}
	select {
	case got := <-ch:
		t.Fatalf("a second credit %v was queued", got)
	default:
	}
}

// adr: 20261226200000 §6 — a run's network and its sealed secrets reach the
// admission unread.
func TestRunAgentCarriesItsNetwork(t *testing.T) {
	runner := &fakeAgentRunner{}
	stream, err := agentRunScheddClient(t, runner).RunAgent(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	start := agentRunStartFrame(t, "codex")
	start.GetStart().Egress = &scheddpb.AgentRunEgress{Allow: []string{"api.example.com"}, CredentialsSealed: []byte("sealed"), CredentialSet: "set-1"}
	_ = stream.Send(start)
	if _, err := drainAgentRun(stream); err != nil {
		t.Fatal(err)
	}
	if e := runner.admission.Egress; e == nil || len(e.Allow) != 1 || string(e.CredentialsSealed) != "sealed" || e.CredentialSet != "set-1" {
		t.Fatalf("admission %+v", runner.admission)
	}
}
