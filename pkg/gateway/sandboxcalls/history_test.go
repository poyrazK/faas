package sandboxcalls_test

// adr: 20270101075000 — every private call is recorded for its session, with
// what it reached or why it was refused.

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalllog"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxtcp"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// history serves one connection to each name and returns what was recorded.
func history(t *testing.T, change func(*sandboxcalls.Server), call func(dial func(name string, port int) net.Conn)) []string {
	t.Helper()
	var got []string
	rec := &sandboxcalllog.Recorder{Log: slog.New(slog.DiscardHandler), Write: func(_ context.Context, r agentstore.SandboxPrivateCallReport, _ time.Time) error {
		for _, g := range r.Groups {
			bytes := g.BytesUp > 0 || g.BytesDown > 0
			got = append(got, fmt.Sprintf("%s %s %s %s|%s|%s:%d %s %d/%d/%d bytes=%t", g.SandboxID[:min(4, len(g.SandboxID))], g.Direction, g.Kind, g.PeerID, g.Peer, g.Environment, g.Port,
				g.Result, g.Calls, g.Responses2xx, g.Responses5xx, bytes))
		}
		for _, e := range r.Refusals {
			got = append(got, fmt.Sprintf("%s %s %s %s|%s|%s:%d %s x%d", e.SandboxID[:min(4, len(e.SandboxID))], e.Direction, e.Kind, e.PeerID, e.Peer, e.Environment, e.Port, e.Reason, e.Attempts))
		}
		return nil
	}}
	dial, stop, done := serve(t, func(s *sandboxcalls.Server) {
		s.Calls = rec
		if change != nil {
			change(s)
		}
	})
	call(dial)
	stop()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	rec.Flush(t.Context())
	slices.Sort(got)
	return got
}

func TestHistoryOfAppCalls(t *testing.T) {
	got := history(t, func(s *sandboxcalls.Server) {
		serveCall := s.Call
		s.Call = func(w http.ResponseWriter, r *http.Request, caller gateway.SandboxServiceCaller, call sandboxcalls.AppCall) {
			if r.Header.Get("X-Mine") != "" {
				w.WriteHeader(http.StatusBadGateway)
				return
			}
			serveCall(w, r, caller, call)
		}
		app := s.App
		s.App = func(ctx context.Context, q sandboxcalls.AppQuery) (sandboxcalls.AppCall, error) {
			if q.Environment == "gone" {
				return sandboxcalls.AppCall{}, sandboxcalls.ErrAppUnavailable
			}
			return app(ctx, q)
		}
	}, func(dial func(string, int) net.Conn) {
		c := dial("billing.staging.internal", 80)
		get(t, c, "")                //nolint:bodyclose // get reads and closes it
		get(t, c, "X-Mine: yes\r\n") //nolint:bodyclose // get reads and closes it
		_ = c.Close()
		for _, name := range []string{"other.internal", "closed.internal", "billing.gone.internal"} {
			c := dial(name, 80)
			get(t, c, "") //nolint:bodyclose // get reads and closes it
			_ = c.Close()
		}
		_, _ = io.ReadAll(dial("billing.internal", 5432))
	})
	want := []string{
		"6f3c out app billing-id|billing|gone:80 unavailable x1",
		"6f3c out app billing-id|billing|staging:80 allowed 2/1/1 bytes=true",
		"6f3c out app closed-id|closed|default:80 app_refuses x1",
		"6f3c out app |billing|default:5432 port x1",
		"6f3c out app |other|default:80 not_granted x1",
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestHistoryOfConnections(t *testing.T) {
	got := history(t, func(s *sandboxcalls.Server) {
		peer := s.Peer
		s.Peer = func(ctx context.Context, c net.Conn, target gateway.Target) error {
			switch target.Port {
			case 1:
				return sandboxtcp.ErrSessionConns
			case 2:
				return io.ErrUnexpectedEOF
			case 3:
				return sandboxstream.ErrNoSession
			}
			return peer(ctx, c, target)
		}
		s.Service = func(_ context.Context, c net.Conn, d agentstore.SandboxPrivateDial, checked func()) error {
			checked()
			switch d.Service {
			case "wiki":
				return agentstore.ErrNotFound
			case "off":
				return fmt.Errorf("relay: %w", sandboxconnector.ErrNotConnected)
			case "busy":
				return sandboxconnector.ErrBusy
			case "down":
				return fmt.Errorf("%w: refused", sandboxconnector.ErrUnreachable)
			case "unchecked":
				return context.DeadlineExceeded
			}
			_, err := io.WriteString(c, "hello")
			return err
		}
	}, func(dial func(string, int) net.Conn) {
		for _, to := range []struct {
			name string
			port int
		}{{"db.sandbox.internal", 5432}, {"db.sandbox.internal", 1}, {"db.sandbox.internal", 2}, {"db.sandbox.internal", 3}, {"asleep.sandbox.internal", 80}, {"nobody.sandbox.internal", 80},
			{"orders.office.connector.internal", 5432}, {"wiki.office.connector.internal", 80}, {"off.office.connector.internal", 80}, {"busy.office.connector.internal", 80},
			{"down.office.connector.internal", 80}, {"unchecked.office.connector.internal", 80}} {
			_, _ = io.ReadAll(dial(to.name, to.port))
		}
	})
	want := []string{
		"6f3c out sandbox peer|db|:5432 allowed 1/0/0 bytes=true",
		"peer in sandbox " + callerID + "||:5432 allowed 1/0/0 bytes=true",
		"6f3c out sandbox peer|db|:1 connection_limit x1",
		"peer in sandbox " + callerID + "||:1 connection_limit x1",
		"6f3c out sandbox peer|db|:2 failed 1/0/0 bytes=false",
		"peer in sandbox " + callerID + "||:2 failed 1/0/0 bytes=false",
		"6f3c out sandbox peer|db|:3 not_running x1",
		"peer in sandbox " + callerID + "||:3 not_running x1",
		"6f3c out connector |down.office|:80 failed 1/0/0 bytes=false",
		"6f3c out connector |unchecked.office|:80 unavailable x1",
		"6f3c out sandbox peer|asleep|:80 not_running x1",
		"peer in sandbox " + callerID + "||:80 not_running x1",
		"6f3c out sandbox |nobody|:80 not_granted x1",
		"6f3c out connector |orders.office|:5432 allowed 1/0/0 bytes=true",
		"6f3c out connector |wiki.office|:80 not_granted x1",
		"6f3c out connector |off.office|:80 not_connected x1",
		"6f3c out connector |busy.office|:80 connection_limit x1",
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}
