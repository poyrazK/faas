// adr: 1343 amendment 2026-12-29 — a release hands the compute edge over
// while clients are connecting. The old generation closes ports 443 and 80
// and must still answer every client it already accepted.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/wire"
)

func TestEdgeTLSDrainAnswersAClientStillConnecting(t *testing.T) {
	ca := newTestCA(t, "public")
	dir := t.TempDir()
	certFile, keyFile := writePEMPair(t, dir, ca.issue(t, x509.ExtKeyUsageServerAuth, "*.gregale.app"))
	clientCAFile := filepath.Join(dir, "client-ca.pem")
	if err := os.WriteFile(clientCAFile, newTestCA(t, "zone").pem(), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := edgeTLSConfig{addr: "127.0.0.1:0", certFile: certFile, keyFile: keyFile, clientCAFile: clientCAFile, front: edgeFrontNone}
	limits := edgeClientLimits{on: true, refused: prometheus.NewCounterVec(prometheus.CounterOpts{Name: "refused"}, []string{"reason"})}
	ln, err := openEdgeTLSListener(t.Context(), cfg, func(string) bool { return true }, nil, limits, func(net.Addr, error) {})
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})}
	cfg.attach(srv, quietEdgeLog(), prometheus.NewCounter(prometheus.CounterOpts{Name: "failures"}))
	drain := wire.NewHTTPDrain(srv)
	serving := drain.Listener(ln)
	go func() { _ = srv.Serve(serving) }()
	t.Cleanup(func() { _ = srv.Close() })

	conn := dialEdge(t, ln.Addr().String())
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = drain.Shutdown(context.WithoutCancel(t.Context()), srv)
	}()
	waitRefused(t, ln.Addr().String())

	roots := x509.NewCertPool()
	roots.AddCert(ca.cert)
	client := tls.Client(conn, &tls.Config{RootCAs: roots, ServerName: "shop.gregale.app"})
	if err := client.HandshakeContext(t.Context()); err != nil {
		t.Fatalf("the hand-off cut a client off while it connected: %v", err)
	}
	if code := getOver(t, client, "shop.gregale.app"); code != http.StatusNoContent {
		t.Fatalf("status = %d, want the request answered", code)
	}
	<-stopped
}

func TestEdgeHTTPRedirectStopAnswersAnAcceptedClient(t *testing.T) {
	addr := unusedEdgeAddr(t)
	stop, err := startEdgeHTTPRedirect(t.Context(), addr, "gregale.dev", quietEdgeLog())
	if err != nil {
		t.Fatal(err)
	}
	conn := dialEdge(t, addr)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		stop()
	}()
	waitRefused(t, addr)
	if code := getOver(t, conn, "shop.gregale.app"); code != http.StatusPermanentRedirect {
		t.Fatalf("status = %d, want the redirect", code)
	}
	<-stopped
}

// A plain stop does not wait for clients that send nothing: the ports stay
// closed until the process has gone.
func TestEdgeHTTPRedirectStopsAtOnceWithTheDaemon(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	addr := unusedEdgeAddr(t)
	stop, err := startEdgeHTTPRedirect(ctx, addr, "gregale.dev", quietEdgeLog())
	if err != nil {
		t.Fatal(err)
	}
	dialEdge(t, addr)
	cancel()
	start := time.Now()
	stop()
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Fatalf("stopping waited %v for a silent client", took)
	}
}

func unusedEdgeAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().String()
}

// dialEdge connects and gives the server time to accept.
func dialEdge(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	time.Sleep(100 * time.Millisecond)
	return conn
}

// waitRefused waits until addr accepts no new connection.
func waitRefused(t *testing.T, addr string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		c, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			return
		}
		_ = c.Close()
	}
	t.Fatal("the listener still accepts")
}

func getOver(t *testing.T, conn net.Conn, host string) int {
	t.Helper()
	if _, err := io.WriteString(conn, "GET / HTTP/1.1\r\nHost: "+host+"\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("no answer: %v", err)
	}
	_ = resp.Body.Close()
	return resp.StatusCode
}
