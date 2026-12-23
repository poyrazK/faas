package postgresprobe

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
)

const recoveryProofPath = "/recovery-proof"

// readRecoveryRows is the fixed data check for the disposable HTTP fixture.
// Passing the connection config explicitly also lets the database-node test
// use pgproxyd's real TLS endpoint with its test-only DNS resolver.
func readRecoveryRows(ctx context.Context, config *pgx.ConnConfig) (string, error) {
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return "", err
	}
	defer func() { _ = conn.Close(ctx) }()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var rows string
	err = tx.QueryRow(ctx, `select coalesce(string_agg(id::text, ',' order by id), '') from public.restore_evidence having not pg_is_in_recovery()`).Scan(&rows)
	return rows, err
}

// VerifyRecoveryHTTP starts the disposable app on a private Unix socket and
// checks its actual response. The caller supplies the independently seeded rows
// expected at the restore point. Neither SQL failures nor response bodies
// travel into the evidence.
func VerifyRecoveryHTTP(ctx context.Context, socketDir string, config *pgx.ConnConfig, expectedRows string) error {
	if config == nil || expectedRows == "" || len(expectedRows) > 1024 {
		return errors.New("invalid recovery fixture configuration")
	}
	ctx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	socket := filepath.Join(socketDir, "recovery.sock")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		return errors.New("could not start the private recovery fixture")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+recoveryProofPath, func(w http.ResponseWriter, r *http.Request) {
		rows, err := readRecoveryRows(r.Context(), config)
		w.Header().Set("Cache-Control", "no-store")
		if err != nil {
			http.Error(w, "recovery query failed", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, rows)
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second}
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		_ = server.Serve(listener)
	}()
	defer func() {
		_ = server.Close()
		// Serve may not have registered its listener if the request was
		// cancelled immediately after startup.
		_ = listener.Close()
		<-stopped
	}()
	dialer := net.Dialer{}
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "unix", socket)
	}}
	defer transport.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://recovery.invalid"+recoveryProofPath, nil)
	if err != nil {
		return errors.New("could not make the recovery proof request")
	}
	// A single round trip disallows redirects and any alternate route.
	resp, err := transport.RoundTrip(req)
	if err != nil {
		return errors.New("private recovery fixture did not respond")
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("private recovery fixture returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(len(expectedRows)+1)))
	if err != nil || !bytes.Equal(body, []byte(expectedRows)) {
		return errors.New("private recovery fixture returned different rows than expected at the restore point")
	}
	return nil
}
