package main

// `gregale sandbox session port-forward` (ADR-20261027090013 item 17): a
// local TCP port whose connections each open a TCP tunnel, a WebSocket on
// the data plane authorized by the session token, to a port inside the
// session. A paused session resumes on the first connection.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	sandboxPortForwardUsage = "usage: gregale sandbox session port-forward <id> <port> [--local-port N] [--address ADDR]"
	// sandboxTokenRefreshBefore re-reads the session for a fresh token this
	// long before the one held expires.
	sandboxTokenRefreshBefore = time.Minute
	sandboxTunnelHandshake    = 45 * time.Second
	sandboxTunnelReadBytes    = 64 << 10
)

func cmdSandboxSessionPortForward(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("sandbox session port-forward", flag.ContinueOnError)
	localPort := fs.Int("local-port", 0, "local port to listen on (default: the session port, or any free one when taken)")
	address := fs.String("address", "127.0.0.1", "local address to listen on")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 {
		PrintUsage(os.Stderr, sandboxPortForwardUsage, "sandbox-sessions")
		return 1
	}
	port, err := strconv.Atoi(positional[1])
	if err != nil || port < 1 || port > 65535 || *localPort < 0 || *localPort > 65535 {
		PrintUsage(os.Stderr, sandboxPortForwardUsage, "sandbox-sessions")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	f := &sandboxForward{client: client, id: positional[0], port: port}
	// Check the session and take a token before listening.
	if _, err := f.token(ctx); err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	ln, err := listenForward(*address, *localPort, port)
	if err != nil {
		return printErr("Could not listen locally", err)
	}
	PrintOK(osStdout, "Forwarding %s to port %d of sandbox session %s (Ctrl-C to stop)", ln.Addr(), port, f.id)
	if err := f.serve(ctx, ln); err != nil && !errors.Is(err, context.Canceled) {
		return printErr("Port forward stopped", err)
	}
	return 0
}

// listenForward listens on the asked local port; with none asked, on the
// session's own port, or any free one when that is taken.
func listenForward(address string, local, remote int) (net.Listener, error) {
	if local != 0 {
		return net.Listen("tcp", net.JoinHostPort(address, strconv.Itoa(local)))
	}
	if ln, err := net.Listen("tcp", net.JoinHostPort(address, strconv.Itoa(remote))); err == nil {
		return ln, nil
	}
	return net.Listen("tcp", net.JoinHostPort(address, "0"))
}

// sandboxForward opens one tunnel per accepted connection, sharing a session
// token it refreshes before expiry and adopts from the gateway's answers.
type sandboxForward struct {
	client *api.Client
	id     string
	port   int

	mu      sync.Mutex
	tok     string
	expires time.Time
}

// token answers a session token valid for at least a minute more.
func (f *sandboxForward) token(ctx context.Context) (string, error) {
	f.mu.Lock()
	tok, expires := f.tok, f.expires
	f.mu.Unlock()
	if tok != "" && time.Until(expires) > sandboxTokenRefreshBefore {
		return tok, nil
	}
	sb, err := f.client.GetSandbox(ctx, f.id)
	if err != nil {
		return "", err
	}
	if sb.Token == "" {
		return "", fmt.Errorf("the session is %s and takes no connections", sb.State)
	}
	exp := time.Now().Add(5 * time.Minute)
	if sb.TokenExpiresAt != nil {
		exp = *sb.TokenExpiresAt
	}
	f.adopt(sb.Token, exp)
	return sb.Token, nil
}

func (f *sandboxForward) adopt(tok string, expires time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.tok, f.expires = tok, expires
}

// serve accepts until ctx ends.
func (f *sandboxForward) serve(ctx context.Context, ln net.Listener) error {
	go func() {
		<-ctx.Done()
		_ = ln.Close()
	}()
	for {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		go func() {
			if err := f.forward(ctx, conn); err != nil {
				_, _ = fmt.Fprintf(os.Stderr, "sandbox port-forward: %v\n", err)
			}
		}()
	}
}

// forward splices one local connection to a tunnel.
func (f *sandboxForward) forward(ctx context.Context, local net.Conn) error {
	defer func() { _ = local.Close() }()
	ws, err := f.dial(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = ws.Close() }()
	return spliceTunnel(ws, local)
}

// sandboxTunnelResumeRetries bounds how often dial retries a session that
// is still resuming after the gateway's SandboxResumeWaitSec.
const sandboxTunnelResumeRetries = 4

// dial opens the tunnel, re-reading the session once when the token no
// longer reaches it, and retrying after Retry-After while the session is
// still resuming.
func (f *sandboxForward) dial(ctx context.Context) (*websocket.Conn, error) {
	base, err := url.Parse(f.client.BaseURL())
	if err != nil {
		return nil, fmt.Errorf("invalid API URL: %w", err)
	}
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + "/v1/sandboxes/" + url.PathEscape(f.id) + "/tcp/" + strconv.Itoa(f.port)
	target.Scheme = map[string]string{"https": "wss", "http": "ws"}[base.Scheme]
	dialer := websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: sandboxTunnelHandshake,
		Subprotocols: []string{api.SandboxTCPSubprotocol}}
	resumeRetries := 0
	for attempt := 0; ; attempt++ {
		tok, err := f.token(ctx)
		if err != nil {
			return nil, err
		}
		headers := http.Header{"Authorization": []string{"Bearer " + tok}, "User-Agent": []string{cliUserAgent()}}
		ws, resp, err := dialer.DialContext(ctx, target.String(), headers)
		if resp != nil {
			if fresh := resp.Header.Get(api.SandboxTokenHeader); fresh != "" {
				exp, perr := time.Parse(time.RFC3339, resp.Header.Get(api.SandboxTokenExpiresHeader))
				if perr != nil {
					exp = time.Now().Add(5 * time.Minute)
				}
				f.adopt(fresh, exp)
			}
		}
		if err == nil {
			return ws, nil
		}
		if attempt == 0 && resp != nil && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusConflict) {
			// A stale token: retry with the fresh one the refusal carried,
			// or read the session again when it carried none.
			_ = resp.Body.Close()
			if resp.Header.Get(api.SandboxTokenHeader) == "" {
				f.adopt("", time.Time{})
			}
			continue
		}
		if wait, ok := stillResuming(resp); ok && resumeRetries < sandboxTunnelResumeRetries {
			resumeRetries++
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
			continue
		}
		return nil, attachDialError(err, resp)
	}
}

// stillResuming reports a 503 sandbox_not_ready answer, a session that did
// not finish resuming within the gateway's wait, and how long to wait
// before the next try. The body stays readable for attachDialError.
func stillResuming(resp *http.Response) (time.Duration, bool) {
	if resp == nil || resp.StatusCode != http.StatusServiceUnavailable {
		return 0, false
	}
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(bytes.NewReader(raw))
	var problem struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(raw, &problem)
	if problem.Code != api.CodeSandboxNotReady {
		return 0, false
	}
	secs, err := strconv.Atoi(resp.Header.Get("Retry-After"))
	if err != nil || secs < 0 {
		secs = 1
	}
	return time.Duration(min(secs, 10)) * time.Second, true
}

// spliceTunnel relays a local connection and a tunnel: local bytes as binary
// messages, the local side's end as an empty message, and the tunnel's
// messages back until it closes. A local connection that breaks (a reset)
// closes the tunnel, so it does not hold one of the session's tunnels until
// the guest port gives up.
func spliceTunnel(ws *websocket.Conn, local net.Conn) error {
	var wmu sync.Mutex
	var localBroken atomic.Bool
	upErr := make(chan error, 1)
	go func() {
		buf := make([]byte, sandboxTunnelReadBytes)
		for {
			n, err := local.Read(buf)
			if n > 0 {
				wmu.Lock()
				werr := ws.WriteMessage(websocket.BinaryMessage, buf[:n])
				wmu.Unlock()
				if werr != nil {
					_ = ws.Close()
					upErr <- werr
					return
				}
			}
			if err != nil {
				if errors.Is(err, io.EOF) {
					wmu.Lock()
					_ = ws.WriteMessage(websocket.BinaryMessage, nil)
					wmu.Unlock()
				} else {
					localBroken.Store(true)
					wmu.Lock()
					_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""),
						time.Now().Add(5*time.Second))
					wmu.Unlock()
					_ = ws.Close()
				}
				upErr <- nil
				return
			}
		}
	}()
	for {
		_, msg, err := ws.ReadMessage()
		if err != nil && localBroken.Load() {
			return nil
		}
		if err != nil {
			var ce *websocket.CloseError
			if errors.As(err, &ce) {
				if ce.Code == api.SandboxTCPClosePortClosed {
					return errors.New("nothing listens on that port in the session")
				}
				if ce.Code == websocket.CloseNormalClosure {
					return nil
				}
			}
			return err
		}
		if _, err := local.Write(msg); err != nil {
			return nil //nolint:nilerr // The local client hung up: its connection ends quietly, the tunnel with it.
		}
	}
}
