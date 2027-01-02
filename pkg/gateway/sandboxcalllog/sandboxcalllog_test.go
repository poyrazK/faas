// adr: 20270101075000 — what a gateway counts of sandbox sessions' private
// calls: each side's bytes, open connections as they go, refusals one by one.
package sandboxcalllog

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

var (
	caller = Party{SandboxID: "a", Direction: api.SandboxPrivateOut, Kind: api.SandboxPrivateKindSandbox, PeerID: "b", Peer: "db", Port: 5432}
	called = Party{SandboxID: "b", Direction: api.SandboxPrivateIn, Kind: api.SandboxPrivateKindSandbox, PeerID: "a", Port: 5432}
	toApp  = Party{SandboxID: "a", Direction: api.SandboxPrivateOut, Kind: api.SandboxPrivateKindApp, PeerID: "app", Peer: "billing", Port: 80}
)

type clock struct{ t time.Time }

func recorder() (*Recorder, *clock) {
	c := &clock{t: time.Date(2027, 1, 1, 10, 0, 0, 0, time.UTC)}
	return &Recorder{Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return c.t }}, c
}

// counts are a report's groups by session, direction and result.
func counts(r agentstore.SandboxPrivateCallReport) map[string]agentstore.SandboxPrivateCallCounts {
	out := map[string]agentstore.SandboxPrivateCallCounts{}
	for _, g := range r.Groups {
		out[g.SandboxID+" "+g.Direction+" "+g.Result] = g.SandboxPrivateCallCounts
	}
	return out
}

func pipe(t *testing.T) (client, server net.Conn) {
	t.Helper()
	client, server = net.Pipe()
	t.Cleanup(func() { _, _ = client.Close(), server.Close() })
	return client, server
}

func exchange(t *testing.T, client net.Conn, c net.Conn, send, answer string) {
	t.Helper()
	go func() { _, _ = io.WriteString(client, send) }()
	if _, err := io.ReadFull(c, make([]byte, len(send))); err != nil {
		t.Fatal(err)
	}
	// The write goes last: it is counted once it returns.
	go func() { _, _ = io.ReadFull(client, make([]byte, len(answer))) }()
	if _, err := io.WriteString(c, answer); err != nil {
		t.Fatal(err)
	}
}

func TestAnOpenConnectionIsCountedAsItGoes(t *testing.T) {
	r, now := recorder()
	client, server := pipe(t)
	c := r.Conn(server)
	c.Serve(caller, called)
	if got := r.take(); len(got.Groups) != 0 {
		t.Fatalf("a connection that may still fail was counted: %+v", got.Groups)
	}
	exchange(t, client, c, "hello", "hi")
	got := counts(r.take())
	if got["a out allowed"] != (agentstore.SandboxPrivateCallCounts{Calls: 1, BytesUp: 5, BytesDown: 2}) ||
		got["b in allowed"] != (agentstore.SandboxPrivateCallCounts{Calls: 1, BytesUp: 2, BytesDown: 5}) {
		t.Fatalf("first report %+v", got)
	}
	now.t = now.t.Add(time.Minute)
	exchange(t, client, c, "abc", "d")
	c.End(true) // it reached its target, so how it ends is not a failure
	c.End(false)
	if got := counts(r.take()); len(got) != 2 || got["a out allowed"] != (agentstore.SandboxPrivateCallCounts{BytesUp: 3, BytesDown: 1}) {
		t.Fatalf("second report %+v", got)
	}
	if got := r.take(); len(got.Groups) != 0 || len(r.open) != 0 {
		t.Fatalf("after the end: %+v, %d open", got.Groups, len(r.open))
	}
}

// One that stays silent is counted once it can no longer be connecting.
func TestASilentConnectionIsCounted(t *testing.T) {
	r, now := recorder()
	_, server := pipe(t)
	r.Conn(server).Serve(caller)
	now.t = now.t.Add(settled)
	if got := counts(r.take()); got["a out allowed"].Calls != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestServeTellsFailedFromRefused(t *testing.T) {
	r, _ := recorder()
	for _, err := range []error{nil, io.ErrUnexpectedEOF, sandboxtcp.ErrSessionConns, sandboxstream.ErrNoSession} {
		_, server := pipe(t)
		if got := r.Serve(server, func(net.Conn) error { return err }, caller, called); !errors.Is(got, err) {
			t.Fatalf("Serve = %v, want %v", got, err)
		}
	}
	report := r.take()
	got := counts(report)
	if len(got) != 4 || got["a out allowed"].Calls != 1 || got["a out failed"].Calls != 1 || got["b in failed"].Calls != 1 {
		t.Fatalf("groups %+v", got)
	}
	reasons := map[string]int{}
	for _, e := range report.Refusals {
		reasons[e.Reason]++
	}
	if len(reasons) != 2 || reasons[api.SandboxPrivateConnectionLimit] != 2 || reasons[api.SandboxPrivateNotRunning] != 2 || len(r.open) != 0 {
		t.Fatalf("refusals %+v, %d open", report.Refusals, len(r.open))
	}
}

func TestRequests(t *testing.T) {
	r, _ := recorder()
	for _, handler := range []http.HandlerFunc{
		func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") },
		func(http.ResponseWriter, *http.Request) {},
		func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusEarlyHints)
			w.WriteHeader(http.StatusNotFound)
		},
		func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "", http.StatusBadGateway) },
		func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
	} {
		func() {
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			w, done := r.Response(httptest.NewRecorder(), req, toApp)
			if _, ok := w.(http.Hijacker); ok {
				t.Error("a response that cannot be taken over says it can")
			}
			returned := false
			defer func() { _ = recover() }()
			defer func() { done(returned) }()
			handler(w, req)
			returned = true
		}()
	}
	want := agentstore.SandboxPrivateCallCounts{Calls: 5, Responses2xx: 2, Responses4xx: 1, Responses5xx: 1}
	if got := counts(r.take()); got["a out allowed"] != want {
		t.Fatalf("%+v, want %+v", got, want)
	}
}

// A gRPC call's outcome is in its trailers, and a caller that left has none.
func TestTheOutcomeOfACall(t *testing.T) {
	grpc := func(status string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/grpc")
			w.WriteHeader(http.StatusOK)
			if status != "" {
				w.Header().Set(http.TrailerPrefix+"Grpc-Status", status)
			}
		}
	}
	nothing := func(http.ResponseWriter, *http.Request) {}
	type c = agentstore.SandboxPrivateCallCounts
	for name, tc := range map[string]struct {
		contentType string
		left        bool
		handler     http.HandlerFunc
		want        c
	}{
		"grpc ok":             {"application/grpc", false, grpc("0"), c{Calls: 1, Responses2xx: 1}},
		"grpc unavailable":    {"application/grpc", false, grpc("14"), c{Calls: 1, Responses5xx: 1}},
		"grpc not found":      {"application/grpc", false, grpc("5"), c{Calls: 1, Responses4xx: 1}},
		"grpc, caller left":   {"application/grpc", true, grpc(""), c{Calls: 1}},
		"caller left first":   {"", true, nothing, c{Calls: 1}},
		"answered, then left": {"", true, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }, c{Calls: 1, Responses4xx: 1}},
	} {
		r, _ := recorder()
		ctx, cancel := context.WithCancel(t.Context())
		req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/", nil)
		req.Header.Set("Content-Type", tc.contentType)
		if tc.left {
			cancel()
		}
		w, done := r.Response(httptest.NewRecorder(), req, toApp)
		tc.handler(w, req)
		done(true)
		cancel()
		if got := counts(r.take()); got["a out allowed"] != tc.want {
			t.Errorf("%s: %+v, want %+v", name, got, tc.want)
		}
	}
}

// A call counts in the minute it began, and its bytes when they were carried.
func TestACallCountsWhenItBegan(t *testing.T) {
	r, now := recorder()
	began := now.t
	client, server := pipe(t)
	conn := r.Conn(server)
	conn.Serve(caller)
	_, done := r.Response(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), toApp)
	now.t = now.t.Add(time.Minute)
	exchange(t, client, conn, "hello", "hi")
	done(true)
	conn.End(false)
	for _, g := range r.take().Groups {
		if (g.Calls > 0) != g.Minute.Equal(began) || (g.BytesUp > 0) == g.Minute.Equal(began) {
			t.Errorf("%+v", g)
		}
	}
}

// Past the cap an app still finds the refusals of its calls by its id.
func TestRefusalsCountedTogetherKeepACheckedPeer(t *testing.T) {
	r, _ := recorder()
	for i := range api.SandboxPrivateRefusalsPerReport {
		p := caller
		p.Port = i + 1
		r.Refuse(api.SandboxPrivateNotRunning, p)
	}
	r.Refuse(api.SandboxPrivateAppRefuses, toApp)
	groups := r.take().Groups
	if len(groups) != 1 || groups[0].PeerID != "app" || groups[0].Peer != "billing" || groups[0].Port != 0 {
		t.Fatalf("%+v", groups)
	}
}

// A hosted agent run takes the same path and has no session to record for.
func TestACallerWithoutASessionIsNotRecorded(t *testing.T) {
	r, _ := recorder()
	run := toApp
	run.SandboxID = ""
	_, server := pipe(t)
	conn := r.Conn(server)
	conn.Carry(run)
	r.Request(run, r.now(), http.StatusOK)
	r.Refuse(api.SandboxPrivateAppRefuses, run)
	conn.End(false)
	if got := r.take(); len(got.Groups) != 0 || len(got.Refusals) != 0 || len(r.open) != 0 {
		t.Fatalf("%+v", got)
	}
}

// An upgrade writes its own answer on the connection it takes over.
func TestAnUpgradeIsCounted(t *testing.T) {
	r, _ := recorder()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w, done := r.Response(w, req, toApp)
		defer done(true)
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		_, _ = io.WriteString(conn, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: x\r\n\r\n")
		_ = conn.Close()
	}))
	defer srv.Close()
	res, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	srv.Close()
	if got := counts(r.take()); got["a out allowed"] != (agentstore.SandboxPrivateCallCounts{Calls: 1, Responses2xx: 1}) {
		t.Fatalf("%+v", got)
	}
}

func TestWhatOneSessionAddsIsBounded(t *testing.T) {
	r, _ := recorder()
	const more = 300
	for i := range more {
		p := caller
		p.Port = i + 1
		r.Request(p, r.now(), http.StatusOK)
		r.Refuse(api.SandboxPrivateNotGranted, Party{SandboxID: "a", Direction: api.SandboxPrivateOut, Kind: api.SandboxPrivateKindApp, Peer: fmt.Sprint("app-", i)})
		r.Refuse(api.SandboxPrivateNotGranted, Party{SandboxID: "a", Direction: api.SandboxPrivateOut, Kind: api.SandboxPrivateKindApp, Peer: "app-0"})
	}
	report := r.take()
	if len(report.Groups) > api.SandboxPrivateCallGroupsPerReport+2 || len(report.Refusals) != api.SandboxPrivateRefusalsPerReport {
		t.Fatalf("%d groups, %d refusals", len(report.Groups), len(report.Refusals))
	}
	var calls, refused int64
	for _, g := range report.Groups {
		if g.Result == api.SandboxTrafficRefused {
			refused += g.Calls
			continue
		}
		if calls += g.Calls; g.PeerID != "b" {
			t.Errorf("a group lost its peer: %+v", g)
		}
	}
	for _, e := range report.Refusals {
		refused += e.Attempts
	}
	if calls != more || refused != 2*more {
		t.Fatalf("%d calls and %d refusals counted", calls, refused)
	}
}

func TestReportsGoInParts(t *testing.T) {
	r, _ := recorder()
	rows, writes := 0, 0
	r.Write = func(ctx context.Context, part agentstore.SandboxPrivateCallReport, _ time.Time) error {
		if len(part.Groups) > reportRows || ctx.Err() != nil {
			t.Errorf("%d groups in one write, %v", len(part.Groups), ctx.Err())
		}
		writes, rows = writes+1, rows+len(part.Groups)
		return nil
	}
	for i := range reportRows + 1 {
		p := caller
		p.SandboxID = fmt.Sprint("s", i)
		r.Request(p, r.now(), http.StatusOK)
	}
	ended, cancel := context.WithCancel(t.Context())
	cancel()
	r.Flush(ended)
	if rows != reportRows+1 || writes != 2 {
		t.Fatalf("%d rows in %d writes", rows, writes)
	}
	r.Flush(ended)
	if writes != 2 {
		t.Fatal("an empty report was written")
	}
}

func TestWithoutARecorderCallsStillWork(t *testing.T) {
	var r *Recorder
	_, server := pipe(t)
	if err := r.Serve(server, func(net.Conn) error { return nil }, caller); err != nil {
		t.Fatal(err)
	}
	r.Conn(server).Carry(toApp)
	r.Refuse(api.SandboxPrivatePort, caller)
	w, done := r.Response(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil), toApp)
	w.WriteHeader(http.StatusOK)
	done(true)
	r.Flush(t.Context())
}
