package sandboxdata

// adr: 20261027090013 item 17 — the TCP tunnel: a WebSocket on the data
// plane, authorized by the session token, carries one raw TCP connection to
// a guest port over port_connect, so a client reaches Postgres, Redis, a
// language server or SSH inside a session without a public port. A paused
// session resumes first, as for any call.

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxstream"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/sandboxtoken"
)

const (
	// tcpWriteTimeout bounds one WebSocket write.
	tcpWriteTimeout = 10 * time.Second
	// tcpReadBytes is one read from the guest port, within a frame.
	tcpReadBytes = sandboxproto.ChunkBytes
)

// tcpConns counts each session's open tunnels against
// SandboxTCPConnsPerSession.
type tcpConns struct {
	mu sync.Mutex
	n  map[string]int
}

func (t *tcpConns) acquire(id string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.n == nil {
		t.n = map[string]int{}
	}
	if t.n[id] >= api.SandboxTCPConnsPerSession {
		return false
	}
	t.n[id]++
	return true
}

func (t *tcpConns) release(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.n[id]--; t.n[id] <= 0 {
		delete(t.n, id)
	}
}

// tcpTunnel handles GET /v1/sandboxes/{id}/tcp/{port}: a WebSocket of
// subprotocol api.SandboxTCPSubprotocol (api.SandboxTCPSubprotocol's doc
// has the framing).
func (h *Handler) tcpTunnel(w http.ResponseWriter, r *http.Request) {
	c, ok := h.claims(w, r)
	if !ok {
		return
	}
	port, err := strconv.Atoi(r.PathValue("port"))
	if err == nil {
		err = sandboxproto.ValidPreviewPort(port)
	}
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if !websocket.IsWebSocketUpgrade(r) {
		api.WriteProblem(w, api.ErrValidation("the TCP tunnel is a WebSocket of subprotocol "+api.SandboxTCPSubprotocol))
		return
	}
	// A cheap call first finds the VM, resuming a paused session, so a
	// refusal is an HTTP answer and not a closed WebSocket.
	if prob := h.reach(r.Context(), c); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if st := callStateFrom(r.Context()); st != nil && st.claims != nil {
		c = *st.claims
	}
	conn, prob := h.dialPort(r.Context(), c, port)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	defer func() { _ = conn.Close() }()
	ws, ok := upgradeTunnel(w, r)
	if !ok {
		return
	}
	defer func() { _ = ws.Close() }()
	splice(ws, conn, h.tcpTiming.withDefaults())
}

// upgradeTunnel upgrades the request to the tunnel's WebSocket. The upgrade
// writes its own response, so the fresh token of a resume is copied onto
// it. A client without the subprotocol is closed with a protocol error.
func upgradeTunnel(w http.ResponseWriter, r *http.Request) (*websocket.Conn, bool) {
	upgrader := websocket.Upgrader{Subprotocols: []string{api.SandboxTCPSubprotocol}, ReadBufferSize: tcpReadBytes, WriteBufferSize: tcpReadBytes}
	header := http.Header{}
	// The upgrade answers on the hijacked connection, so the security
	// snapshot Handler.admit stamped must travel in it explicitly.
	for _, k := range []string{api.SandboxTokenHeader, api.SandboxTokenExpiresHeader, gateway.TrafficSecurityHeader} {
		if v := w.Header().Get(k); v != "" {
			header.Set(k, v)
		}
	}
	ws, err := upgrader.Upgrade(w, r, header)
	if err != nil {
		return nil, false
	}
	if ws.Subprotocol() != api.SandboxTCPSubprotocol {
		_ = ws.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.CloseProtocolError, "subprotocol "+api.SandboxTCPSubprotocol+" required"), time.Now().Add(tcpWriteTimeout))
		_ = ws.Close()
		return nil, false
	}
	return ws, true
}

// dialPort opens a port_connect call within the session's tunnel cap.
func (h *Handler) dialPort(ctx context.Context, c sandboxtoken.Claims, port int) (*sandboxstream.Conn, *api.Problem) {
	if !h.tcp.acquire(c.SandboxID) {
		return nil, api.NewProblem(http.StatusServiceUnavailable, api.CodeAgentLimit, "Sandbox TCP connection cap reached",
			"the session holds SandboxTCPConnsPerSession tunnels; close one first").
			WithLimit(int64(api.SandboxTCPConnsPerSession), int64(api.SandboxTCPConnsPerSession)).WithDocs(api.PlansDocsURL)
	}
	release := func() { h.tcp.release(c.SandboxID) }
	dialCtx, cancel := context.WithTimeout(ctx, nodeDialTimeout)
	client, closer, ok := h.Nodes.ClientFor(dialCtx, c.NodeID)
	cancel()
	if !ok {
		release()
		return nil, api.NewProblem(http.StatusServiceUnavailable, api.CodeInternal, "Node unreachable", "the node running this session is not reachable")
	}
	conn, err := sandboxstream.Dial(ctx, client, c.InstanceID, c.SandboxID, port, func() { _ = closer.Close(); release() })
	if err != nil {
		_ = closer.Close()
		release()
		return nil, callProblem(err)
	}
	return conn, nil
}

// tcpTiming paces a tunnel. ping keeps an idle tunnel's intermediaries
// (Cloudflare drops a WebSocket quiet for 100 s) from closing it; peer is
// how long the client may stay silent, pongs included, before the tunnel is
// taken for dead and its slot freed; closeReply bounds the wait for the
// client's answer to the gateway's close. The zero value is the defaults;
// tests shorten them per handler.
type tcpTiming struct {
	ping, peer, closeReply time.Duration
}

func (t tcpTiming) withDefaults() tcpTiming {
	if t.ping <= 0 {
		t.ping = 30 * time.Second
	}
	if t.peer <= 0 {
		t.peer = 3 * t.ping
	}
	if t.closeReply <= 0 {
		t.closeReply = 5 * time.Second
	}
	return t
}

// splice relays the WebSocket and the guest port until both directions are
// done or either side fails. A client silent past timing.peer, a failed
// ping, or a client that does not answer the gateway's close within
// timing.closeReply ends the tunnel, so a dead client never holds the
// session's slot.
func splice(ws *websocket.Conn, conn *sandboxstream.Conn, timing tcpTiming) {
	var wmu sync.Mutex
	write := func(kind int, data []byte) error {
		wmu.Lock()
		defer wmu.Unlock()
		_ = ws.SetWriteDeadline(time.Now().Add(tcpWriteTimeout))
		return ws.WriteMessage(kind, data)
	}
	var closing atomic.Bool
	alive := func() {
		if !closing.Load() {
			_ = ws.SetReadDeadline(time.Now().Add(timing.peer))
		}
	}
	alive()
	ws.SetPongHandler(func(string) error { alive(); return nil })
	closeWith := func(code int, reason string) {
		closing.Store(true)
		wmu.Lock()
		defer wmu.Unlock()
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(code, reason), time.Now().Add(tcpWriteTimeout))
		_ = ws.SetReadDeadline(time.Now().Add(timing.closeReply))
	}
	done := make(chan struct{})
	// Guest to client. The port's end closes the WebSocket.
	go func() {
		defer close(done)
		buf := make([]byte, tcpReadBytes)
		for {
			n, err := conn.Read(buf)
			if n > 0 {
				if write(websocket.BinaryMessage, buf[:n]) != nil {
					// The client stopped reading: end the read loop and
					// the port now, not at the peer deadline, so the
					// tunnel's slot and guest connection are freed.
					_ = ws.Close()
					_ = conn.Close()
					return
				}
			}
			if err != nil {
				switch {
				case errors.Is(err, sandboxstream.ErrPortClosed):
					closeWith(api.SandboxTCPClosePortClosed, "nothing listens on the port")
				case errors.Is(err, sandboxstream.ErrGuest):
					closeWith(websocket.CloseInternalServerErr, "the session refused the connection")
				default:
					closeWith(websocket.CloseNormalClosure, "")
				}
				return
			}
		}
	}()
	// Keepalive.
	go func() {
		t := time.NewTicker(timing.ping)
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				wmu.Lock()
				err := ws.WriteControl(websocket.PingMessage, nil, time.Now().Add(tcpWriteTimeout))
				wmu.Unlock()
				if err != nil {
					// The client is gone: end the read loop and the port.
					_ = ws.Close()
					_ = conn.Close()
					return
				}
			}
		}
	}()
	// Client to guest. An empty binary message half-closes the port.
	ws.SetReadLimit(int64(api.SandboxTCPMaxMessageBytes))
	for {
		kind, msg, err := ws.ReadMessage()
		if err != nil {
			_ = conn.Close()
			break
		}
		alive()
		if kind != websocket.BinaryMessage {
			closeWith(websocket.CloseUnsupportedData, "binary messages only")
			_ = conn.Close()
			break
		}
		if len(msg) == 0 {
			_ = conn.CloseWrite()
			continue
		}
		if _, err := conn.Write(msg); err != nil {
			if errors.Is(err, sandboxstream.ErrPortClosed) {
				closeWith(api.SandboxTCPClosePortClosed, "nothing listens on the port")
			}
			_ = conn.Close()
			break
		}
	}
	<-done
}
