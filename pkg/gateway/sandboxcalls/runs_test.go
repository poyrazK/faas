package sandboxcalls_test

// adr: 20261230130000 §3, §4 — what a hosted agent run may call, decided and
// recorded before each call.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"log/slog"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	"github.com/onebox-faas/faas/pkg/sandboxprivate"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// runStore is one live run's access.
type runStore struct {
	mu     sync.Mutex
	access agentstore.RunPrivateAccess
	ended  bool
	marks  []string
}

func (s *runStore) RunPrivateAccess(_ context.Context, d agentstore.RunPrivateDial) (agentstore.RunPrivateAccess, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ended || d.RunID != callerID || d.AccountID != accountID || d.NodeID != "node-a" || d.Instance != "vm-1" {
		return agentstore.RunPrivateAccess{}, agentstore.ErrNotFound
	}
	out := s.access
	if d.App != "" && d.App != "gone" {
		out.AppID = d.App + "-id"
	}
	return out, nil
}

func (s *runStore) MarkRunPrivateAccess(_ context.Context, _ agentstore.RunPrivateDial, acts bool, source string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.marks = append(s.marks, fmt.Sprintf("acts=%v source=%s", acts, source))
	s.access.Acted = s.access.Acted || acts
	if s.access.Taint == "" {
		s.access.Taint = source
	}
	return nil
}

func (s *runStore) TicketRunConnectorDial(context.Context, agentstore.RunPrivateDial, []byte) error {
	return errors.New("not used here")
}

func (s *runStore) change(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

func newRunStore() *runStore {
	return &runStore{access: agentstore.RunPrivateAccess{AgentName: "triage", Private: &api.AgentPrivateAccess{
		Apps: []api.AgentPrivateApp{{App: "orders", Trusted: true}, {App: "reviews"}, {App: "reports", ReadOnly: true, Trusted: true}, {App: "gone"}, {App: "closed"}},
		Connectors: []api.AgentPrivateConnector{{Connector: "office", Services: []string{"replica"}, ReadOnly: true, Trusted: true},
			{Connector: "lab", Services: []string{"printer"}, Trusted: true}},
	}}}
}

// serveRuns is serve for a run's connections.
func serveRuns(t *testing.T, store *runStore, change func(*sandboxcalls.Server)) func(name string, port int) net.Conn {
	t.Helper()
	srv := &sandboxcalls.Server{
		Runs: store,
		App: func(_ context.Context, q sandboxcalls.AppQuery) (sandboxcalls.AppCall, error) {
			if q.AgentRunID != callerID || q.SandboxID != "" || q.AccountID != accountID || q.TenantID != "" {
				t.Errorf("query = %+v", q)
			}
			if q.AppID == "closed-id" {
				return sandboxcalls.AppCall{}, sandboxcalls.ErrAppRefuses
			}
			return sandboxcalls.AppCall{Target: gateway.ServiceTarget{AppID: q.AppID}}, nil
		},
		Call: func(w http.ResponseWriter, r *http.Request, caller gateway.SandboxServiceCaller, call sandboxcalls.AppCall) {
			body, err := io.ReadAll(r.Body)
			if err != nil || r.Context().Err() != nil {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			_, _ = fmt.Fprintf(w, "%s %s %s %s %d", r.Method, caller.AgentRunID, caller.AgentName, call.Target.AppID, len(body))
		},
		RunService: func(_ context.Context, c net.Conn, d agentstore.RunPrivateDial) error {
			_, err := io.WriteString(c, "hello from "+d.Service+" "+d.RunID)
			return err
		},
		PeerUID: func(net.Conn) (int, error) { return 0, nil },
		Log:     slog.New(slog.DiscardHandler),
	}
	if change != nil {
		change(srv)
	}
	path := filepath.Join(t.TempDir(), "s")
	if len(path) > 100 {
		t.Skipf("socket path too long: %s", path)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t.Cleanup(func() { cancel(); <-done })
	return func(name string, port int) net.Conn {
		c, err := net.Dial("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		if err := sandboxprivate.WriteHeader(c, sandboxprivate.Header{AgentRunID: callerID, AccountID: accountID, NodeID: "node-a", Instance: "vm-1", Name: name, Port: port}); err != nil {
			t.Fatal(err)
		}
		return c
	}
}

func send(t *testing.T, c net.Conn, request string) (int, string) {
	t.Helper()
	if _, err := io.WriteString(c, request); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	body, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(body)
}

func request(method, rest string) string {
	return method + " / HTTP/1.1\r\nHost: orders.internal\r\n" + rest + "\r\n"
}

func TestRunAppCalls(t *testing.T) {
	const upgrade = "Connection: Upgrade\r\nUpgrade: websocket\r\n"
	for _, tc := range []struct {
		name, host, method, headers string
		taint                       string
		status                      int
		want                        string
		marks                       []string
	}{
		{name: "read of a trusted app", host: "orders", method: "GET", status: 200, want: "GET " + callerID + " triage orders-id 0"},
		{name: "change", host: "orders", method: "POST", headers: "Content-Length: 0\r\n", status: 200, want: "POST", marks: []string{"acts=true source="}},
		{name: "read of an app outsiders write to", host: "reviews", method: "GET", status: 200, want: "GET", marks: []string{"acts=false source=reviews.internal"}},
		{name: "read-only app takes a read", host: "reports", method: "HEAD", status: 200},
		{name: "read-only app refuses a change", host: "reports", method: "DELETE", status: 403, want: "reports.internal is read-only for this agent version"},
		{name: "read-only app refuses an upgrade", host: "reports", method: "GET", headers: upgrade, status: 403, want: "read-only"},
		{name: "read after outside content", host: "orders", method: "GET", taint: "web_fetch", status: 200, want: "GET"},
		{name: "change after outside content", host: "orders", method: "POST", headers: "Content-Length: 0\r\n", taint: "web_fetch", status: 403, want: "has read outside content (web_fetch)"},
		{name: "upgrade after outside content", host: "orders", method: "GET", headers: upgrade, taint: "input", status: 403, want: "outside content"},
		{name: "not named", host: "billing", method: "GET", status: 403, want: "was not given access to billing.internal"},
		{name: "no such app", host: "gone", method: "GET", status: 403, want: "this account has no app gone"},
		{name: "the app does not accept agents", host: "closed", method: "POST", headers: "Content-Length: 0\r\n", status: 403, want: "add it to the app's agent_caller_environments"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newRunStore()
			store.access.Taint = tc.taint
			c := serveRuns(t, store, nil)(tc.host+".internal", 80)
			if tc.method == "HEAD" {
				if _, err := io.WriteString(c, request(tc.method, "Connection: close\r\n")); err != nil {
					t.Fatal(err)
				}
				if line, _ := bufio.NewReader(c).ReadString('\n'); !strings.Contains(line, "200") {
					t.Fatalf("got %q", line)
				}
				return
			}
			status, body := send(t, c, request(tc.method, tc.headers))
			if status != tc.status || !strings.Contains(body, tc.want) {
				t.Errorf("got %d %q", status, body)
			}
			if tc.status != 200 && !strings.Contains(body, api.CodeAgentPrivateDenied) {
				t.Errorf("no stable code: %q", body)
			}
			if !slices.Equal(store.marks, tc.marks) {
				t.Errorf("marks %v, want %v", store.marks, tc.marks)
			}
		})
	}
}

// A kept connection follows what the run read since its last request.
func TestRunAppCallsFollowTheRun(t *testing.T) {
	store := newRunStore()
	dial := serveRuns(t, store, nil)
	orders := dial("orders.internal", 80)
	post := request("POST", "Content-Length: 2\r\n") + "hi"
	if status, body := send(t, orders, post); status != 200 {
		t.Fatalf("before: %d %s", status, body)
	}
	if status, _ := send(t, dial("reviews.internal", 80), request("GET", "")); status != 200 {
		t.Fatal(status)
	}
	if status, body := send(t, orders, post); status != 403 || !strings.Contains(body, "reviews.internal") {
		t.Fatalf("after outside content: %d %s", status, body)
	}
	if status, _ := send(t, orders, request("GET", "")); status != 200 {
		t.Fatalf("a read after outside content: %d", status)
	}
	store.change(func() { store.ended = true })
	if status, body := send(t, orders, request("GET", "")); status != 403 || !strings.Contains(body, "is not running") {
		t.Fatalf("after the run: %d %s", status, body)
	}
}

// A request opened before the outside content cannot carry it: its body ends.
func TestRunOpenBodyEndsOnceTainted(t *testing.T) {
	store := newRunStore()
	reading, ended := make(chan struct{}), make(chan struct{})
	dial := serveRuns(t, store, func(s *sandboxcalls.Server) {
		s.Recheck = 5 * time.Millisecond
		s.Call = func(_ http.ResponseWriter, r *http.Request, _ gateway.SandboxServiceCaller, _ sandboxcalls.AppCall) {
			close(reading)
			<-r.Context().Done()
			close(ended)
		}
	})
	c := dial("orders.internal", 80)
	if _, err := io.WriteString(c, request("POST", "Content-Length: 1000\r\n")); err != nil {
		t.Fatal(err)
	}
	<-reading
	select {
	case <-ended:
		t.Fatal("ended with nothing read")
	case <-time.After(50 * time.Millisecond):
	}
	store.change(func() { store.access.Taint = "web_fetch" })
	select {
	case <-ended:
	case <-time.After(5 * time.Second):
		t.Fatal("the request went on")
	}
}

func TestRunConnectors(t *testing.T) {
	const replica, printer = "replica.office.connector.internal", "printer.lab.connector.internal"
	for _, tc := range []struct{ name, host, taint, want string }{
		{"read-only service", replica, "", "hello from replica " + callerID},
		{"read-only service after outside content", replica, "web_fetch", "hello from replica " + callerID},
		{"service that can change", printer, "", "hello from printer " + callerID},
		{"service that can change, after outside content", printer, "web_fetch", ""},
		{"not named", "wiki.office.connector.internal", "", ""},
		{"another session", "db.sandbox.internal", "", ""},
	} {
		store := newRunStore()
		store.access.Taint = tc.taint
		if got, _ := io.ReadAll(serveRuns(t, store, nil)(tc.host, 5432)); string(got) != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestRunOpenConnectorEnds(t *testing.T) {
	for name, end := range map[string]func(*runStore){
		"outside content": func(s *runStore) { s.access.Taint = "web_fetch" },
		"the run's end":   func(s *runStore) { s.ended = true },
	} {
		store := newRunStore()
		open := make(chan struct{})
		dial := serveRuns(t, store, func(s *sandboxcalls.Server) {
			s.Recheck = 5 * time.Millisecond
			s.RunService = func(ctx context.Context, _ net.Conn, _ agentstore.RunPrivateDial) error {
				close(open)
				<-ctx.Done()
				return nil
			}
		})
		c := dial("printer.lab.connector.internal", 9100)
		<-open
		store.change(func() { end(store) })
		if _, err := io.ReadAll(c); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRunCallsWhereNotServed(t *testing.T) {
	dial := serveRuns(t, nil, func(s *sandboxcalls.Server) { s.Runs, s.RunService = nil, nil })
	if status, body := send(t, dial("orders.internal", 80), request("GET", "")); status != 403 || !strings.Contains(body, "not on") {
		t.Errorf("got %d %s", status, body)
	}
	if got, _ := io.ReadAll(dial("replica.office.connector.internal", 5432)); len(got) != 0 {
		t.Errorf("a service answered %q", got)
	}
}
