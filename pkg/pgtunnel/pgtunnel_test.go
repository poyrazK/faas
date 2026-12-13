package pgtunnel_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/onebox-faas/faas/pkg/pgtunnel"
)

// tunnel wires a Client to Serve over in-memory pipes, as the CLI and
// guest-init are wired over a task session.
func tunnel(t *testing.T, connect pgtunnel.Connect) *pgtunnel.Client {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	toGuestR, toGuestW := io.Pipe()
	toCLIR, toCLIW := io.Pipe()
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = pgtunnel.Serve(ctx, toGuestR, toCLIW, connect)
		_ = toCLIW.Close()
	}()
	client := pgtunnel.NewClient(ctx, toGuestW, toCLIR)
	t.Cleanup(func() {
		cancel()
		_ = toGuestW.Close()
		_ = toGuestR.Close()
		<-served
		_ = client.Close()
	})
	return client
}

// clientConfig connects through the tunnel with a user, database and
// password the tunnel must ignore.
func clientConfig(t *testing.T, client *pgtunnel.Client) *pgx.ConnConfig {
	t.Helper()
	cfg, err := pgx.ParseConfig("postgres://ignored-user:ignored-password@tunnel/ignored-db?sslmode=disable&application_name=gregale-test")
	if err != nil {
		t.Fatal(err)
	}
	cfg.DialFunc = client.Dial
	cfg.LookupFunc = func(context.Context, string) ([]string, error) { return []string{"127.0.0.1"}, nil }
	return cfg
}

// fakeServer is a PostgreSQL server that trusts every login, reports two
// parameters a client needs and answers each simple query with one row holding the query.
func fakeServer(t *testing.T) (addr string, apps chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	apps = make(chan string, 4)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveFake(conn, apps)
		}
	}()
	return ln.Addr().String(), apps
}

func serveFake(conn net.Conn, apps chan<- string) {
	defer func() { _ = conn.Close() }()
	b := pgproto3.NewBackend(conn, conn)
	msg, err := b.ReceiveStartupMessage()
	if err != nil {
		return
	}
	if _, ok := msg.(*pgproto3.SSLRequest); ok {
		_, _ = conn.Write([]byte{'N'})
		if msg, err = b.ReceiveStartupMessage(); err != nil {
			return
		}
	}
	startup, ok := msg.(*pgproto3.StartupMessage)
	if !ok {
		return
	}
	apps <- startup.Parameters["application_name"]
	b.Send(&pgproto3.AuthenticationOk{})
	b.Send(&pgproto3.ParameterStatus{Name: "server_version", Value: "16.0-fake"})
	b.Send(&pgproto3.ParameterStatus{Name: "client_encoding", Value: "UTF8"})
	b.Send(&pgproto3.ParameterStatus{Name: "standard_conforming_strings", Value: "on"})
	b.Send(&pgproto3.BackendKeyData{ProcessID: 42, SecretKey: []byte{1, 2, 3, 4}})
	b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
	if b.Flush() != nil {
		return
	}
	for {
		msg, err := b.Receive()
		if err != nil {
			return
		}
		switch m := msg.(type) {
		case *pgproto3.Query:
			b.Send(&pgproto3.RowDescription{Fields: []pgproto3.FieldDescription{{Name: []byte("q"), DataTypeOID: 25, DataTypeSize: -1, TypeModifier: -1}}})
			b.Send(&pgproto3.DataRow{Values: [][]byte{[]byte(m.String)}})
			b.Send(&pgproto3.CommandComplete{CommandTag: []byte("SELECT 1")})
			b.Send(&pgproto3.ReadyForQuery{TxStatus: 'I'})
			if b.Flush() != nil {
				return
			}
		case *pgproto3.Terminate:
			return
		}
	}
}

func connectTo(addr string) pgtunnel.Connect {
	return func(ctx context.Context, applicationName string) (*pgconn.PgConn, error) {
		cfg, err := pgconn.ParseConfig("postgres://tunnel-user@" + addr + "/real-db?sslmode=disable")
		if err != nil {
			return nil, err
		}
		if applicationName != "" {
			cfg.RuntimeParams["application_name"] = applicationName
		}
		return pgconn.ConnectConfig(ctx, cfg)
	}
}

func TestRelayAuthenticatesForTheClient(t *testing.T) {
	addr, apps := fakeServer(t)
	client := tunnel(t, connectTo(addr))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Two connections over one session, as `data-api move` may open.
	for i := range 2 {
		conn, err := pgx.ConnectConfig(ctx, clientConfig(t, client))
		if err != nil {
			t.Fatalf("connect %d: %v", i, err)
		}
		if got := conn.PgConn().ParameterStatus("server_version"); got != "16.0-fake" {
			t.Fatalf("server_version = %q", got)
		}
		if pid := conn.PgConn().PID(); pid != 42 {
			t.Fatalf("pid = %d", pid)
		}
		var q string
		if err := conn.QueryRow(ctx, "hello", pgx.QueryExecModeSimpleProtocol).Scan(&q); err != nil || q != "hello" {
			t.Fatalf("query = %q, %v", q, err)
		}
		if app := <-apps; app != "gregale-test" {
			t.Fatalf("application_name upstream = %q", app)
		}
		_ = conn.Close(ctx)
	}
}

func TestRelayRefusesWithoutEchoingTheUpstreamError(t *testing.T) {
	client := tunnel(t, func(context.Context, string) (*pgconn.PgConn, error) {
		return nil, errors.New("dial tcp secret-host.internal: password for user owner_role is wrong")
	})
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := pgx.ConnectConfig(ctx, clientConfig(t, client))
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "08006" || strings.Contains(err.Error(), "secret-host") || strings.Contains(err.Error(), "owner_role") {
		t.Fatalf("err = %v", err)
	}
}

func TestRelayDeclinesTLS(t *testing.T) {
	addr, _ := fakeServer(t)
	client := tunnel(t, connectTo(addr))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg, err := pgx.ParseConfig("postgres://u@tunnel/db?sslmode=prefer")
	if err != nil {
		t.Fatal(err)
	}
	cfg.DialFunc = client.Dial
	cfg.LookupFunc = func(context.Context, string) ([]string, error) { return []string{"127.0.0.1"}, nil }
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("sslmode=prefer through the tunnel: %v", err)
	}
	_ = conn.Close(ctx)
}

// TestRelayAgainstPostgres runs the tunnel against a real server with
// password authentication: FAAS_PGTUNNEL_TEST_URL is a postgres:// URL with
// a password.
func TestRelayAgainstPostgres(t *testing.T) {
	url := os.Getenv("FAAS_PGTUNNEL_TEST_URL")
	if url == "" {
		t.Skip("set FAAS_PGTUNNEL_TEST_URL to a postgres:// URL with a password")
	}
	client := tunnel(t, func(ctx context.Context, app string) (*pgconn.PgConn, error) {
		cfg, err := pgconn.ParseConfig(url)
		if err != nil {
			return nil, err
		}
		cfg.RuntimeParams["application_name"] = app
		return pgconn.ConnectConfig(ctx, cfg)
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.ConnectConfig(ctx, clientConfig(t, client))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(ctx) }()
	var app string
	var n int
	if err := conn.QueryRow(ctx, "SELECT current_setting('application_name'), $1::int + 1", 41).Scan(&app, &n); err != nil || app != "gregale-test" || n != 42 {
		t.Fatalf("app=%q n=%d err=%v", app, n, err)
	}
	if _, err := conn.Exec(ctx, "CREATE TEMP TABLE t(v text)"); err != nil {
		t.Fatal(err)
	}
	rows := [][]any{{"a"}, {"b"}, {"c"}}
	copied, err := conn.CopyFrom(ctx, pgx.Identifier{"t"}, []string{"v"}, pgx.CopyFromRows(rows))
	if err != nil || copied != 3 {
		t.Fatalf("copy = %d, %v", copied, err)
	}
	var count int
	if err := conn.QueryRow(ctx, "SELECT count(*) FROM t").Scan(&count); err != nil || count != 3 {
		t.Fatalf("count = %d, %v", count, err)
	}
}
