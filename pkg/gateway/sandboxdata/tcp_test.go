package sandboxdata_test

// adr: 20261027090013 item 17 — the TCP tunnel splices a WebSocket to a guest
// port: bytes each way, an empty message half-closes, a closed port closes
// the WebSocket with SandboxTCPClosePortClosed, and refusals are HTTP
// answers before the upgrade.

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
)

func dialTunnel(t *testing.T, srv *httptest.Server, token, port string) (*websocket.Conn, *http.Response, error) {
	t.Helper()
	d := websocket.Dialer{Subprotocols: []string{api.SandboxTCPSubprotocol}, HandshakeTimeout: 5 * time.Second}
	h := http.Header{}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	ws, resp, err := d.Dial("ws"+strings.TrimPrefix(srv.URL, "http")+"/v1/sandboxes/sbx-1/tcp/"+port, h)
	if ws != nil {
		t.Cleanup(func() { _ = ws.Close() })
	}
	return ws, resp, err
}

func TestTCPTunnelSplicesAGuestPort(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.mux)
	t.Cleanup(srv.Close)
	ws, _, err := dialTunnel(t, srv, f.token(t, placed()), "7")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	if ws.Subprotocol() != api.SandboxTCPSubprotocol {
		t.Fatalf("subprotocol %q", ws.Subprotocol())
	}
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := ws.WriteMessage(websocket.BinaryMessage, []byte("ping\n")); err != nil {
		t.Fatal(err)
	}
	if kind, msg, err := ws.ReadMessage(); err != nil || kind != websocket.BinaryMessage || string(msg) != "ping\n" {
		t.Fatalf("echo = %d %q %v", kind, msg, err)
	}
	// Half-close: the guest port reads EOF, ends, and the tunnel closes.
	if err := ws.WriteMessage(websocket.BinaryMessage, nil); err != nil {
		t.Fatal(err)
	}
	_, _, err = ws.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != websocket.CloseNormalClosure {
		t.Fatalf("after half-close: %v", err)
	}
	reqs := f.vmmd.requests()
	if len(reqs) != 2 || reqs[0].Op != "file_stat" || reqs[1].Op != "port_connect" || reqs[1].Port != 7 {
		t.Fatalf("guest requests %+v", reqs)
	}
}

// An image without the workspace directory still tunnels: the probe's
// error answer proves the VM is there.
func TestTCPTunnelWithoutAWorkspace(t *testing.T) {
	f := newFixture(t)
	f.vmmd.noWorkspace = true
	srv := httptest.NewServer(f.mux)
	t.Cleanup(srv.Close)
	ws, resp, err := dialTunnel(t, srv, f.token(t, placed()), "7")
	if err != nil {
		t.Fatalf("dial: %v (%+v)", err, resp)
	}
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	if err := ws.WriteMessage(websocket.BinaryMessage, []byte("hi")); err != nil {
		t.Fatal(err)
	}
	if _, msg, err := ws.ReadMessage(); err != nil || string(msg) != "hi" {
		t.Fatalf("echo = %q %v", msg, err)
	}
}

func TestTCPTunnelToAClosedPort(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.mux)
	t.Cleanup(srv.Close)
	ws, _, err := dialTunnel(t, srv, f.token(t, placed()), "5432")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	_ = ws.WriteMessage(websocket.BinaryMessage, []byte("x"))
	_, _, err = ws.ReadMessage()
	var ce *websocket.CloseError
	if !errors.As(err, &ce) || ce.Code != api.SandboxTCPClosePortClosed {
		t.Fatalf("a closed port: %v", err)
	}
}

func TestTCPTunnelRefusals(t *testing.T) {
	f := newFixture(t)
	srv := httptest.NewServer(f.mux)
	t.Cleanup(srv.Close)
	tok := f.token(t, placed())
	for name, tc := range map[string]struct {
		token, port string
		status      int
	}{
		"no token":        {"", "7", http.StatusNotFound},
		"a forged token":  {"sbx2.forged", "7", http.StatusNotFound},
		"port 0":          {tok, "0", http.StatusBadRequest},
		"not a port":      {tok, "ssh", http.StatusBadRequest},
		"a reserved port": {tok, "2773", http.StatusBadRequest},
	} {
		_, resp, err := dialTunnel(t, srv, tc.token, tc.port)
		if err == nil || resp == nil || resp.StatusCode != tc.status {
			code := 0
			if resp != nil {
				code = resp.StatusCode
			}
			t.Errorf("%s = %d %v, want %d", name, code, err, tc.status)
		}
	}
	// A plain GET is not a tunnel.
	if rec := f.do(t, http.MethodGet, "/v1/sandboxes/sbx-1/tcp/7", tok, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("a plain GET = %d", rec.Code)
	}
	// A session gone from its node answers before any upgrade.
	gone := placed()
	gone.InstanceID = "vm-gone"
	if _, resp, err := dialTunnel(t, srv, f.token(t, gone), "7"); err == nil || resp == nil || resp.StatusCode != http.StatusNotFound {
		t.Fatalf("a gone session: %v %+v", err, resp)
	}
}

// A client that stops answering (a laptop asleep) is dropped after the peer
// timeout instead of holding the tunnel and the session's slot.
func TestTCPTunnelDropsASilentClient(t *testing.T) {
	f := newFixture(t, func(h *sandboxdata.Handler) {
		sandboxdata.SetTCPTimingForTest(h, 50*time.Millisecond, 300*time.Millisecond, 100*time.Millisecond)
	})
	srv := httptest.NewServer(f.mux)
	t.Cleanup(srv.Close)
	ws, _, err := dialTunnel(t, srv, f.token(t, placed()), "7")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	// Not reading means not answering the gateway's pings.
	time.Sleep(time.Second)
	_ = ws.SetReadDeadline(time.Now().Add(5 * time.Second))
	for {
		_, _, err = ws.ReadMessage()
		if err != nil {
			break
		}
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		t.Fatal("the gateway kept a silent client's tunnel open")
	}
}
