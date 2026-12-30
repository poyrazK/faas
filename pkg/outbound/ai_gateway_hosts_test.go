package outbound

// adr: 20261223121730 — the two measurements that block general availability
// of AI evaluation: what a gateway host lost mid-stream costs, and what the
// gateway adds under load. Both run real gateway processes on one Postgres.

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/aitasks"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/relaywire"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

const (
	gatewayHostEnv    = "FAAS_AI_GATEWAY_HOST"
	gatewayHostListen = "gateway-host listening "
	gatewayHostPool   = 2 // outboundd's production pool (pkg/db)
	// gatewayHostCaller names another caller than the fixture's app, as
	// "account/app".
	gatewayHostCaller = "X-Test-Gateway-Caller"
)

// gatewayHost is what one gateway process needs to serve the fixture's app.
type gatewayHost struct {
	Database   string        `json:"database"`
	SearchPath string        `json:"search_path"`
	Identity   [3]string     `json:"identity"` // account, app, instance
	ProviderCA string        `json:"provider_ca"`
	RenewMin   time.Duration `json:"renew_min"`
	Listen     string        `json:"listen"`
	// ProviderAddress, when set, is where calls to every origin go.
	ProviderAddress string `json:"provider_address"`
}

// TestAIGatewayHostProcess is not a test: startGatewayHost runs this binary
// again with gatewayHostEnv set, and this serves until it is killed or its
// stdin closes with the parent.
func TestAIGatewayHostProcess(t *testing.T) {
	raw := os.Getenv(gatewayHostEnv)
	if raw == "" {
		t.Skip("helper process of the gateway host tests")
	}
	var host gatewayHost
	if err := json.Unmarshal([]byte(raw), &host); err != nil {
		t.Fatal(err)
	}
	aiLeaseRenewMin = host.RenewMin
	config, err := pgxpool.ParseConfig(os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	config.ConnConfig.Database, config.MaxConns = host.Database, gatewayHostPool
	if host.SearchPath != "" {
		config.ConnConfig.RuntimeParams["search_path"] = host.SearchPath
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM([]byte(host.ProviderCA))
	transport := &http.Transport{MaxIdleConnsPerHost: 256, TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}}
	if host.ProviderAddress != "" {
		// The provider answers for every origin; example.com is the name in
		// httptest's certificate.
		transport.TLSClientConfig.ServerName = "example.com"
		transport.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, host.ProviderAddress)
		}
	}
	client := &http.Client{Transport: transport}
	handler := newPreviewHandler(t, pool, client, nil, nil)
	if handler.Prompts, err = NewPostgresPromptResolver(pool); err != nil {
		t.Fatal(err)
	}
	if handler.Routes, err = NewPostgresRouteResolver(pool); err != nil {
		t.Fatal(err)
	}
	on := platformflags.Definition{Enabled: true, Default: true}
	handler.AIGatewayFlags = platformflags.NewSet(map[string]platformflags.Definition{
		platformflags.AIGateway: on, platformflags.AIGatewayTaskCanaries: on, platformflags.AIGatewayFreeAgents: on})
	identity := WorkloadIdentity{AccountID: host.Identity[0], AppID: host.Identity[1], InstanceID: host.Identity[2],
		Environment: workloadidentity.DefaultEnvironment}
	listener, err := net.Listen("tcp", host.Listen)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}()
	fmt.Printf("%shttp://%s\n", gatewayHostListen, listener.Addr())
	t.Fatal(http.Serve(listener, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { //nolint:gosec // loopback test server.
		caller := identity
		if account, app, ok := strings.Cut(r.Header.Get(gatewayHostCaller), "/"); ok {
			caller.AccountID, caller.AppID = account, app
			r.Header.Del(gatewayHostCaller)
		}
		handler.ServeHTTP(w, r.WithContext(withRelayIdentity(r.Context(), caller)))
	})))
}

// startGatewayHost runs one gateway process and returns its address and a
// func that kills it as a lost machine would: no drain, no settlement.
func (f *aiPreviewFixture) startGatewayHost(instance string, renewMin time.Duration) (string, func()) {
	f.t.Helper()
	return f.startGatewayHostAt("127.0.0.1:0", instance, renewMin)
}

func (f *aiPreviewFixture) startGatewayHostAt(listen, instance string, renewMin time.Duration) (string, func()) {
	f.t.Helper()
	config := f.pool.Config().ConnConfig
	raw, err := json.Marshal(gatewayHost{Database: config.Database, SearchPath: config.RuntimeParams["search_path"],
		Identity:   [3]string{f.account.ID, f.app.ID, instance},
		ProviderCA: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: f.upstream.Certificate().Raw})), RenewMin: renewMin, Listen: listen,
		ProviderAddress: f.providerAddress})
	if err != nil {
		f.t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestAIGatewayHostProcess$", "-test.v") //nolint:gosec // this test binary.
	cmd.Env = append(os.Environ(), gatewayHostEnv+"="+string(raw))
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		f.t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		f.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		f.t.Fatal(err)
	}
	f.hostPID = cmd.Process.Pid
	var once sync.Once
	kill := func() {
		once.Do(func() {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			_ = stdin.Close()
		})
	}
	f.t.Cleanup(kill)
	lines := bufio.NewScanner(stdout)
	for lines.Scan() {
		if address, ok := strings.CutPrefix(lines.Text(), gatewayHostListen); ok {
			go func() { _, _ = io.Copy(io.Discard, stdout) }()
			return address, kill
		}
	}
	f.t.Fatal("the gateway host did not start")
	return "", nil
}

// seedCanary gives the fixture's app a running task canary of a prompt on
// two routes of its integration, and returns the canary and the instance
// that may call it.
func (f *aiPreviewFixture) seedCanary() (canary, instance string) {
	f.t.Helper()
	ctx := f.t.Context()
	run := func(sql string, args ...any) {
		f.t.Helper()
		if _, err := f.pool.Exec(ctx, sql, args...); err != nil {
			f.t.Fatal(err)
		}
	}
	config := aitasks.Config{TaskType: "support", Control: uuid.NewString(), Candidate: uuid.NewString(),
		MinCompletion: 80, MinQuality: 80, MaxP95MS: 60_000, DeadlineMinutes: 5}
	for id, model := range map[string]string{config.Control: "gpt-4o-mini", config.Candidate: "gpt-4o"} {
		run(`INSERT INTO outbound_ai_routes(id,account_id,name,format) VALUES($1,$2,$3,'openai')`, id, f.account.ID, "r-"+id[:8])
		run(`INSERT INTO outbound_ai_route_targets(route_id,position,integration_id,model) VALUES($1,1,$2,$3)`, id, f.offer.ID, model)
	}
	deployment, prompt, node := uuid.NewString(), uuid.NewString(), uuid.NewString()
	instance = uuid.NewString()
	run(`INSERT INTO deployments(id,app_id,kind,status,scope,traffic_percent,image_digest) VALUES($1,$2,'image','live','default',100,'sha256:test')`, deployment, f.app.ID)
	run(`INSERT INTO compute_nodes(id,name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb) VALUES($1,$2,'unix:///run/test.sock',2,1024,10,512)`, node, "node-"+node[:8])
	run(`INSERT INTO instances(id,app_id,deployment_id,state,ram_mb,node_id) VALUES($1,$2,$3,'cold_booting',128,$4)`, instance, f.app.ID, deployment, node)
	run(`INSERT INTO outbound_ai_prompts(id,account_id,name,latest_version,live_version) VALUES($1,$2,'support',1,1)`, prompt, f.account.ID)
	run(`INSERT INTO outbound_ai_prompt_versions(prompt_id,version,route_id,messages,params) VALUES($1,1,$2,'[{"role":"user","content":"{{question}}"}]','{"max_tokens":64}')`, prompt, config.Control)
	rollout, err := aitasks.New(f.pool).Launch(ctx, f.account.ID, f.app.ID,
		aitasks.RolloutConfig{Config: config, Deployment: deployment, PromptID: prompt, Version: 1, Window: 60, Success: "resolved"})
	if err != nil {
		f.t.Fatal(err)
	}
	return rollout.ID, instance
}

// gatewayCall is one streamed call: when its first byte and its end came,
// and whether the client saw a complete answer.
type gatewayCall struct {
	status    int
	firstByte time.Duration
	total     time.Duration
	complete  bool
	body      string
	err       error
}

// streamCall sends body and reads the answer; started, when set, is called
// once the first byte arrived.
func streamCall(ctx context.Context, client *http.Client, method, url, body string, started func()) gatewayCall {
	begin := time.Now()
	request, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		return gatewayCall{err: err}
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return gatewayCall{err: err, total: time.Since(begin)}
	}
	defer func() { _ = response.Body.Close() }()
	reader := bufio.NewReader(response.Body)
	_, _ = reader.Peek(1)
	call := gatewayCall{status: response.StatusCode, firstByte: time.Since(begin)}
	if started != nil {
		started()
	}
	raw, err := io.ReadAll(reader)
	call.total, call.body, call.err = time.Since(begin), string(raw), err
	call.complete = err == nil && strings.Contains(call.body, "data: [DONE]")
	return call
}

const (
	hostLossStreams = 4
	hostLossLease   = 3 * time.Second // production: the request timeout, at least 15 s
	hostLossBody    = `{"model":"gpt-4o","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"%s"}]}`
)

// holdingProvider streams soakProvider's answer, but a request that says
// "hold" stops after its first event until the caller goes away.
func holdingProvider(finished *atomic.Int64) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), "hold") {
			soakProvider(w, r)
			finished.Add(1)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"model\":\"gpt-4o\",\"choices\":[{\"delta\":{\"content\":\"tok \"}}]}\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(time.Minute):
		}
	}
}

// loseHostMidStream opens hostLossStreams calls on url, kills the host once
// every one of them is streaming, and returns what the callers saw.
func loseHostMidStream(t *testing.T, kill func(), call func(i int, started func()) gatewayCall) []gatewayCall {
	t.Helper()
	streaming := make(chan struct{}, hostLossStreams)
	calls := make([]gatewayCall, hostLossStreams)
	var wg sync.WaitGroup
	for i := range calls {
		wg.Go(func() { calls[i] = call(i, func() { streaming <- struct{}{} }) })
	}
	for range calls {
		select {
		case <-streaming:
		case <-time.After(30 * time.Second):
			t.Fatal("the streams did not start")
		}
	}
	kill()
	wg.Wait()
	for i, got := range calls {
		if got.status != http.StatusOK || got.body == "" {
			t.Errorf("stream %d had not started: %+v", i, got)
		}
		if got.complete || got.err == nil {
			t.Errorf("stream %d ended as if it were complete: %+v", i, got)
		}
	}
	return calls
}

func (f *aiPreviewFixture) settledCalls() (requests, tokens int64) {
	f.t.Helper()
	usage, err := f.store.GetOutboundAIUsage(f.t.Context(), f.account.ID, f.offer.ID, "")
	if err != nil {
		f.t.Fatal(err)
	}
	for _, item := range usage.Items {
		requests += item.Requests
	}
	return requests, usage.DailyTokenCount
}

// TestAIGatewayHostLoss kills a gateway host with calls mid-stream and
// continues on a second host that shares only Postgres.
func TestAIGatewayHostLoss(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL unset; the gateway hosts need it")
	}
	var finished atomic.Int64
	f := newAIPreviewFixture(t, holdingProvider(&finished), state.OutboundAIPolicy{})
	if err := f.store.SetOutboundRequestPolicy(t.Context(), f.account.ID, f.offer.ID, api.OutboundRequestPolicy{
		RatePerSecond: 100, Burst: 100, MaxInFlight: hostLossStreams, RequestTimeoutMS: int(hostLossLease / time.Millisecond)}); err != nil {
		t.Fatal(err)
	}
	canary, instance := f.seedCanary()
	client := &http.Client{}
	setLostCallGrace(t, 500*time.Millisecond)
	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	// settleLost sweeps as outboundd does until the lost calls are settled.
	settleLost := func(t *testing.T) {
		t.Helper()
		worker, settled := &AILostCallWorker{Backend: backend}, int64(0)
		for deadline := time.Now().Add(3 * hostLossLease); settled < hostLossStreams && time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			got, _, err := worker.Sweep(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			settled += got
		}
		time.Sleep(aiLostCallGrace)
		if again, _, err := worker.Sweep(t.Context()); err != nil || settled != hostLossStreams || again != 0 {
			t.Fatalf("settled %d lost calls, then %d more, %v; want %d once", settled, again, err, hostLossStreams)
		}
	}

	t.Run("plain calls", func(t *testing.T) {
		lost, kill := f.startGatewayHost(instance, hostLossLease)
		other, _ := f.startGatewayHost(instance, hostLossLease)
		path := Prefix + f.offer.ID + "/v1/chat/completions"
		loseHostMidStream(t, kill, func(_ int, started func()) gatewayCall {
			return streamCall(t.Context(), client, http.MethodPost, lost+path, fmt.Sprintf(hostLossBody, "hold"), started)
		})
		died := time.Now()
		var reserved int64
		if err := f.pool.QueryRow(t.Context(), `SELECT COALESCE(sum(ai_reserved_tokens),0) FROM outbound_admission_leases WHERE integration_id=$1`,
			f.offer.ID).Scan(&reserved); err != nil {
			t.Fatal(err)
		}
		refused := 0
		for {
			got := streamCall(t.Context(), client, http.MethodPost, other+path, fmt.Sprintf(hostLossBody, "retry"), nil)
			if got.complete {
				break
			}
			if got.status != http.StatusTooManyRequests {
				t.Fatalf("the other host answered %+v", got)
			}
			if refused++; time.Since(died) > 3*hostLossLease {
				t.Fatal("the lost host's calls still hold every slot")
			}
			time.Sleep(50 * time.Millisecond)
		}
		recovered := time.Since(died)
		requests, tokens := f.settledCalls()
		t.Logf("host lost with %d streams: the other host served after %s (%d refusals at a full in-flight limit; lease %s)",
			hostLossStreams, recovered.Round(time.Millisecond), refused, hostLossLease)
		if reserved == 0 || requests != 1 {
			t.Fatalf("before the sweep: %d tokens reserved, %d requests settled", reserved, requests)
		}
		settleLost(t)
		if gotRequests, got := f.settledCalls(); gotRequests != 1+hostLossStreams || got != tokens+reserved {
			t.Errorf("settled %d requests, %d tokens; want the retry's %d and the lost calls' reserved %d", gotRequests, got, tokens, reserved)
		}
	})

	t.Run("canary calls", func(t *testing.T) {
		lost, kill := f.startGatewayHost(instance, hostLossLease)
		other, _ := f.startGatewayHost(instance, hostLossLease)
		tasks := make([]string, hostLossStreams)
		for i := range tasks {
			tasks[i] = taskRolloutPrefix + canary + "/tasks/" + uuid.NewString()
			if got := streamCall(t.Context(), client, http.MethodPut, lost+tasks[i], "", nil); got.status != http.StatusOK {
				t.Fatalf("enroll: %+v", got)
			}
		}
		// Most tasks land outside the measured arms; these must count.
		if _, err := f.pool.Exec(t.Context(), `UPDATE outbound_ai_rollout_tasks SET arm='candidate' WHERE rollout_id=$1`, canary); err != nil {
			t.Fatal(err)
		}
		arm := func(host, task string) string {
			var assignment struct{ Arm string }
			got := streamCall(t.Context(), client, http.MethodPut, host+task, "", nil)
			if err := json.Unmarshal([]byte(got.body), &assignment); err != nil || assignment.Arm == "" {
				t.Fatalf("assignment: %+v %v", got, err)
			}
			return assignment.Arm
		}
		before := make([]string, len(tasks))
		for i, task := range tasks {
			before[i] = arm(lost, task)
		}
		loseHostMidStream(t, kill, func(i int, started func()) gatewayCall {
			return streamCall(t.Context(), client, http.MethodPost, lost+tasks[i]+"/call", `{"stream":true,"variables":{"question":"hold"}}`, started)
		})
		time.Sleep(hostLossLease)
		for i, task := range tasks {
			if after := arm(other, task); after != before[i] {
				t.Errorf("task %d moved from %s to %s with its host", i, before[i], after)
			}
			if got := streamCall(t.Context(), client, http.MethodPost, other+task+"/call", `{"stream":true,"variables":{"question":"retry"}}`, nil); !got.complete {
				t.Errorf("task %d did not continue on the other host: %+v", i, got)
			}
		}
		settleLost(t)
		review, err := aitasks.New(f.pool).Review(t.Context(), aitasks.Scope{ID: canary, Account: f.account.ID, App: f.app.ID, Instance: instance})
		if err != nil {
			t.Fatal(err)
		}
		var lostCalls, charged int
		if err := f.pool.QueryRow(t.Context(), `SELECT count(DISTINCT c.id), count(b.lease_id) FROM outbound_ai_rollout_calls c
			LEFT JOIN outbound_ai_rollout_charges b ON b.call_id=c.id AND b.uncertain WHERE c.rollout_id=$1 AND c.status=-1`, canary).Scan(&lostCalls, &charged); err != nil {
			t.Fatal(err)
		}
		if review.OpenCalls != 0 || lostCalls != hostLossStreams || charged != hostLossStreams || review.Rollout.State != "running" {
			t.Errorf("%d open calls, %d closed as lost with %d charges, canary %s", review.OpenCalls, lostCalls, charged, review.Rollout.State)
		}
		// Every measured task lost its host, too many to leave out.
		if review.LostCandidate != hostLossStreams || review.LostControl != 0 {
			t.Errorf("the review shows %d control and %d candidate tasks as lost", review.LostControl, review.LostCandidate)
		}
		if reasons := review.Report.Recommendation.Reasons; slices.Contains(reasons, "unsettled_calls") || !slices.Contains(reasons, "incomplete_spend") {
			t.Errorf("review reasons %v", reasons)
		}
	})
}

// TestAIGatewayFailover loses gateways under callers that reach them as a
// compute node does, through relaywire.Dialer: no call may fail.
func TestAIGatewayFailover(t *testing.T) {
	if os.Getenv("DATABASE_URL") == "" {
		t.Skip("DATABASE_URL unset; the gateway hosts need it")
	}
	const calls = 8
	var finished atomic.Int64
	f := newAIPreviewFixture(t, holdingProvider(&finished), state.OutboundAIPolicy{})
	if err := f.store.SetOutboundRequestPolicy(t.Context(), f.account.ID, f.offer.ID, api.OutboundRequestPolicy{
		RatePerSecond: 100, Burst: 100, MaxInFlight: 2 * calls, RequestTimeoutMS: 30_000}); err != nil {
		t.Fatal(err)
	}
	_, instance := f.seedCanary()
	relay := func(t *testing.T, addresses ...string) *http.Client {
		t.Helper()
		var gateways []relaywire.Gateway
		for _, address := range addresses {
			address = strings.TrimPrefix(address, "http://")
			gateways = append(gateways, relaywire.Gateway{Name: address, Dial: func(ctx context.Context) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "tcp", address)
			}})
		}
		dialer, err := relaywire.NewDialer(gateways, nil)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Client{Transport: &http.Transport{DisableKeepAlives: true,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) { return dialer.Dial(ctx) }}}
	}
	// callAll makes calls at once, runs during while they are out, and
	// returns the slowest.
	callAll := func(t *testing.T, client *http.Client, during func()) time.Duration {
		t.Helper()
		got := make([]gatewayCall, calls)
		var wg sync.WaitGroup
		for i := range got {
			wg.Go(func() {
				got[i] = streamCall(t.Context(), client, http.MethodPost, "http://gateway"+Prefix+f.offer.ID+"/v1/chat/completions",
					fmt.Sprintf(hostLossBody, "go"), nil)
			})
		}
		during()
		wg.Wait()
		var slowest time.Duration
		for i, call := range got {
			if !call.complete {
				t.Errorf("call %d failed: %+v", i, call)
			}
			slowest = max(slowest, call.total)
		}
		return slowest
	}

	t.Run("a second gateway takes over", func(t *testing.T) {
		first, kill := f.startGatewayHost(instance, aiLeaseRenewMin)
		second, _ := f.startGatewayHost(instance, aiLeaseRenewMin)
		client := relay(t, first, second)
		callAll(t, client, func() {})
		kill()
		slowest := callAll(t, client, func() {})
		t.Logf("%d calls after the first gateway died: slowest %s", calls, slowest.Round(time.Millisecond))
	})
	t.Run("the only gateway restarts", func(t *testing.T) {
		only, kill := f.startGatewayHost(instance, aiLeaseRenewMin)
		client := relay(t, only)
		kill()
		slowest := callAll(t, client, func() {
			time.Sleep(2 * time.Second) // the unit's RestartSec
			f.startGatewayHostAt(strings.TrimPrefix(only, "http://"), instance, aiLeaseRenewMin)
		})
		t.Logf("%d calls while the only gateway restarted: slowest %s", calls, slowest.Round(time.Millisecond))
	})
	if requests, _ := f.settledCalls(); requests != 3*calls || finished.Load() != 3*calls {
		t.Errorf("settled %d calls, provider served %d; want %d of each", requests, finished.Load(), 3*calls)
	}
}

// loadPhase is one way to make a call under load.
type loadPhase struct {
	name string
	call func(ctx context.Context, worker int) gatewayCall
}

// TestAIGatewayLoad measures what two gateway hosts on one Postgres add to a
// streamed call. The phases take turns, so a slow moment of the machine does
// not land on one of them. FAAS_AI_LOAD_SECONDS is the length of one turn.
func TestAIGatewayLoad(t *testing.T) {
	if os.Getenv("FAAS_AI_LOAD") != "1" {
		t.Skip("set FAAS_AI_LOAD=1 to measure the AI gateway under load")
	}
	turn := time.Duration(soakEnvInt("FAAS_AI_LOAD_SECONDS", 5)) * time.Second
	rounds := soakEnvInt("FAAS_AI_LOAD_ROUNDS", 3)
	workers := soakEnvInt("FAAS_AI_LOAD_WORKERS", 32)
	var finished atomic.Int64
	f := newAIPreviewFixture(t, holdingProvider(&finished), state.OutboundAIPolicy{RequestLogEnabled: true})
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `UPDATE accounts SET plan='scale' WHERE id=$1`, f.account.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.store.SetOutboundRequestPolicy(ctx, f.account.ID, f.offer.ID,
		api.OutboundRequestPolicy{RatePerSecond: 500, Burst: 2000, MaxInFlight: 1000, RequestTimeoutMS: 30_000}); err != nil {
		t.Fatal(err)
	}
	canary, instance := f.seedCanary()
	hosts := make([]string, 2)
	for i := range hosts {
		hosts[i], _ = f.startGatewayHost(instance, aiLeaseRenewMin)
	}
	direct := f.upstream.Client()
	direct.Transport.(*http.Transport).MaxIdleConnsPerHost = workers
	client := &http.Client{Transport: &http.Transport{MaxIdleConnsPerHost: workers}}
	body := fmt.Sprintf(hostLossBody, "load")
	phases := []loadPhase{
		{"direct", func(ctx context.Context, _ int) gatewayCall {
			return streamCall(ctx, direct, http.MethodPost, f.upstream.URL+"/v1/chat/completions", body, nil)
		}},
		{"gateway", func(ctx context.Context, worker int) gatewayCall {
			return streamCall(ctx, client, http.MethodPost, hosts[worker%len(hosts)]+Prefix+f.offer.ID+"/v1/chat/completions", body, nil)
		}},
		{"canary", func(ctx context.Context, worker int) gatewayCall {
			task := taskRolloutPrefix + canary + "/tasks/" + uuid.NewString()
			begin := time.Now()
			if got := streamCall(ctx, client, http.MethodPut, hosts[worker%len(hosts)]+task, "", nil); got.status != http.StatusOK {
				return got
			}
			enrolled := time.Since(begin)
			// The call and the outcome go to the other host.
			next := hosts[(worker+1)%len(hosts)]
			got := streamCall(ctx, client, http.MethodPost, next+task+"/call", `{"stream":true,"variables":{"question":"load"}}`, nil)
			got.firstByte += enrolled
			if got.complete {
				outcome := `{"event_id":"` + uuid.NewString() + `","status":"completed","quality_passed":true}`
				if sent := streamCall(ctx, client, http.MethodPut, next+task+"/outcome", outcome, nil); sent.status != http.StatusNoContent {
					return sent
				}
			}
			got.total = time.Since(begin)
			return got
		}},
	}
	results := make([][]gatewayCall, len(phases))
	for range rounds {
		for i, phase := range phases {
			results[i] = append(results[i], runLoadTurn(ctx, workers, turn, phase.call)...)
		}
	}
	served := finished.Load()
	var gatewayCalls int64
	base := summarizeLoad(t, phases[0].name, results[0], gatewayCall{}, turn*time.Duration(rounds))
	for i := 1; i < len(phases); i++ {
		summarizeLoad(t, phases[i].name, results[i], base, turn*time.Duration(rounds))
		gatewayCalls += int64(len(results[i]))
	}
	requests, tokens := f.settledCalls()
	if want := served - int64(len(results[0])); requests != want || tokens != want*(soakInputTokens+soakOutputTokens) || requests != gatewayCalls {
		t.Errorf("settlement drifted: %d gateway calls, the provider served %d, settled %d requests and %d tokens", gatewayCalls, want, requests, tokens)
	}
	var charged, doubled, open int64
	if err := f.pool.QueryRow(ctx, `SELECT count(*), count(*)-count(DISTINCT call_id) FROM outbound_ai_rollout_charges b
		JOIN outbound_ai_rollout_calls c ON c.id=b.call_id WHERE c.rollout_id=$1`, canary).Scan(&charged, &doubled); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM outbound_ai_rollout_calls WHERE rollout_id=$1 AND finished_at IS NULL`, canary).Scan(&open); err != nil {
		t.Fatal(err)
	}
	if charged != int64(len(results[2])) || doubled != 0 || open != 0 {
		t.Errorf("canary spend drifted: %d calls, %d charges, %d charged twice, %d left open", len(results[2]), charged, doubled, open)
	}
}

// runLoadTurn has workers make calls for one turn.
func runLoadTurn(ctx context.Context, workers int, turn time.Duration, call func(context.Context, int) gatewayCall) []gatewayCall {
	deadline := time.Now().Add(turn)
	perWorker := make([][]gatewayCall, workers)
	var wg sync.WaitGroup
	for worker := range workers {
		wg.Go(func() {
			for time.Now().Before(deadline) {
				perWorker[worker] = append(perWorker[worker], call(ctx, worker))
			}
		})
	}
	wg.Wait()
	return slices.Concat(perWorker...)
}

// summarizeLoad logs a phase against base and returns its medians.
func summarizeLoad(t *testing.T, name string, calls []gatewayCall, base gatewayCall, ran time.Duration) gatewayCall {
	t.Helper()
	first, total := make([]time.Duration, 0, len(calls)), make([]time.Duration, 0, len(calls))
	failed := 0
	for _, call := range calls {
		if !call.complete {
			if failed++; failed <= 3 {
				t.Errorf("%s call failed: status %d, %v, %.300q", name, call.status, call.err, call.body)
			}
			continue
		}
		first, total = append(first, call.firstByte), append(total, call.total)
	}
	if len(total) == 0 {
		t.Fatalf("%s: no call finished", name)
	}
	slices.Sort(first)
	slices.Sort(total)
	at := func(sorted []time.Duration, p float64) time.Duration {
		return sorted[min(len(sorted)-1, int(p*float64(len(sorted))))].Round(100 * time.Microsecond)
	}
	t.Logf("%-8s %5d calls (%.0f/s), %d failed; first byte p50 %s p95 %s p99 %s; whole call p50 %s p95 %s p99 %s", name, len(calls),
		float64(len(calls))/ran.Seconds(), failed, at(first, .5), at(first, .95), at(first, .99), at(total, .5), at(total, .95), at(total, .99))
	if base.total > 0 {
		t.Logf("%-8s adds over the direct median: first byte p50 %s p95 %s p99 %s; whole call p50 %s p95 %s p99 %s", name,
			at(first, .5)-base.firstByte, at(first, .95)-base.firstByte, at(first, .99)-base.firstByte,
			at(total, .5)-base.total, at(total, .95)-base.total, at(total, .99)-base.total)
	}
	return gatewayCall{firstByte: at(first, .5), total: at(total, .5)}
}
