//go:build unix

package wire_test

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// adr: 1736 amendment 2026-12-29 — the compute edge's port 443 completes TLS
// handshakes before the HTTP server sees a connection. A hand-off under
// clients that are still connecting must fail none of them: the old
// generation finishes the handshakes it accepted and answers their requests,
// and the port never refuses.
func TestHandoffKeepsConnectingTLSClients(t *testing.T) {
	if testing.Short() {
		t.Skip("spawns helper processes")
	}
	// The edge listens on the wildcard address.
	_, port, err := net.SplitHostPort(freeAddr(t))
	if err != nil {
		t.Fatal(err)
	}
	dialAddr := net.JoinHostPort("127.0.0.1", port)
	old := startHandoffDaemon(t, net.JoinHostPort("0.0.0.0", port), time.Second, handoffTLSEnv+"="+writeTestTLSPair(t))
	oldPID := strconv.Itoa(old.Process.Pid)
	waitFor(t, func() bool { _, err := slowTLSGet(dialAddr, 0); return err == nil })

	var (
		mu       sync.Mutex
		served   = map[string]int{}
		failures []error
		stop     = make(chan struct{})
		wg       sync.WaitGroup
	)
	// 16 clients, each 100 ms into its connection when it sends its hello:
	// at any moment most of them are in a handshake.
	for range 16 {
		wg.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
				}
				pid, err := slowTLSGet(dialAddr, 100*time.Millisecond)
				mu.Lock()
				if err != nil {
					failures = append(failures, err)
				} else {
					served[pid]++
				}
				mu.Unlock()
			}
		})
	}
	time.Sleep(300 * time.Millisecond)
	if err := old.Process.Signal(syscall.SIGUSR2); err != nil {
		t.Fatal(err)
	}
	var newPID string
	waitFor(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for pid := range served {
			if pid != oldPID {
				newPID = pid
			}
		}
		return newPID != ""
	})
	t.Cleanup(func() {
		if pid, err := strconv.Atoi(newPID); err == nil {
			_ = syscall.Kill(pid, syscall.SIGTERM)
		}
	})
	time.Sleep(500 * time.Millisecond)
	close(stop)
	wg.Wait()
	if len(failures) != 0 {
		t.Fatalf("%d connections failed across the hand-off (%v served); first: %v", len(failures), served, failures[0])
	}
}

// slowTLSGet opens a connection, waits before it sends its ClientHello, and
// returns the PID that answered GET /fast.
func slowTLSGet(addr string, wait time.Duration) (string, error) {
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return "", fmt.Errorf("connect: %w", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(15 * time.Second))
	time.Sleep(wait)
	client := tls.Client(conn, &tls.Config{InsecureSkipVerify: true}) //nolint:gosec // the test's own self-signed server
	if err := client.HandshakeContext(context.Background()); err != nil {
		return "", fmt.Errorf("handshake: %w", err)
	}
	if _, err := io.WriteString(client, "GET /fast HTTP/1.1\r\nHost: daemon\r\nConnection: close\r\n\r\n"); err != nil {
		return "", fmt.Errorf("request: %w", err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		return "", fmt.Errorf("response: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("status %d: %w", resp.StatusCode, err)
	}
	return strings.TrimSpace(string(body)), nil
}

// writeTestTLSPair writes a self-signed certificate and its key to one file.
func writeTestTLSPair(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "edge"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "pair.pem")
	pair := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})...)
	if err := os.WriteFile(path, pair, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
