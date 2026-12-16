// Package pgtunnel relays PostgreSQL connections with a credential the
// client never sees (ADR-20261201151132 amendment 1, migration tunnels).
//
// The tunnel side reads a client's startup packet, connects and
// authenticates to the database itself, then answers the client as if it had
// authenticated (AuthenticationOk, the server's parameters, its key data and
// ReadyForQuery) and copies bytes both ways. The client's user, database and
// password are ignored; only application_name is passed on.
package pgtunnel

import (
	"context"
	"errors"
	"io"
	"net"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"

	"github.com/onebox-faas/faas/pkg/apptaskmux"
)

// Connect opens an authenticated, idle upstream connection. applicationName
// is the client's application_name, or "".
type Connect func(ctx context.Context, applicationName string) (*pgconn.PgConn, error)

// startupTimeout bounds how long a client may take to send its startup
// packet.
const startupTimeout = 30 * time.Second

// Serve serves apptaskmux streams from in and out until in ends, relaying
// each stream to its own upstream connection.
func Serve(ctx context.Context, in io.Reader, out io.Writer, connect Connect) error {
	return apptaskmux.Serve(ctx, in, out, func(ctx context.Context) (net.Conn, error) {
		local, remote := net.Pipe()
		go Relay(ctx, remote, connect)
		return local, nil
	})
}

// Relay answers one client connection. It closes client when it returns.
func Relay(ctx context.Context, client net.Conn, connect Connect) {
	defer func() { _ = client.Close() }()
	backend := pgproto3.NewBackend(client, client)
	_ = client.SetReadDeadline(time.Now().Add(startupTimeout))
	startup, err := readStartup(client, backend)
	if err != nil || startup == nil {
		return
	}
	_ = client.SetReadDeadline(time.Time{})
	upstream, err := connect(ctx, startup.Parameters["application_name"])
	if err != nil {
		// Never the upstream error: it can name the host or the user.
		refuse(backend, "08006", "the tunnel could not connect to the database")
		return
	}
	if err := upstream.SyncConn(ctx); err != nil {
		_ = upstream.Close(context.WithoutCancel(ctx))
		refuse(backend, "08006", "the tunnel could not connect to the database")
		return
	}
	hijacked, err := upstream.Hijack()
	if err != nil {
		_ = upstream.Close(context.WithoutCancel(ctx))
		refuse(backend, "08006", "the tunnel could not connect to the database")
		return
	}
	server := hijacked.Conn
	defer func() { _ = server.Close() }()
	greet(backend, hijacked)
	if err := backend.Flush(); err != nil {
		return
	}
	pipe(ctx, client, server)
}

// readStartup reads the startup packet, declining SSL and GSS encryption:
// the session is the tunnel's transport. A cancel request, or anything
// else, ends the connection with a nil message.
func readStartup(client net.Conn, backend *pgproto3.Backend) (*pgproto3.StartupMessage, error) {
	for range 3 {
		msg, err := backend.ReceiveStartupMessage()
		if err != nil {
			return nil, err
		}
		switch m := msg.(type) {
		case *pgproto3.SSLRequest, *pgproto3.GSSEncRequest:
			if _, err := client.Write([]byte{'N'}); err != nil {
				return nil, err
			}
		case *pgproto3.StartupMessage:
			return m, nil
		default:
			return nil, nil
		}
	}
	return nil, errors.New("pgtunnel: too many encryption requests")
}

// greet tells the client it is authenticated and ready, with the upstream
// server's parameters and key data.
func greet(backend *pgproto3.Backend, hijacked *pgconn.HijackedConn) {
	backend.Send(&pgproto3.AuthenticationOk{})
	names := make([]string, 0, len(hijacked.ParameterStatuses))
	for name := range hijacked.ParameterStatuses {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		backend.Send(&pgproto3.ParameterStatus{Name: name, Value: hijacked.ParameterStatuses[name]})
	}
	backend.Send(&pgproto3.BackendKeyData{ProcessID: hijacked.PID, SecretKey: hijacked.SecretKey})
	status := hijacked.TxStatus
	if status == 0 {
		status = 'I'
	}
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: status})
}

func refuse(backend *pgproto3.Backend, code, message string) {
	backend.Send(&pgproto3.ErrorResponse{Severity: "FATAL", SeverityUnlocalized: "FATAL", Code: code, Message: message})
	_ = backend.Flush()
}

// pipe copies both ways until either side ends or ctx is done.
func pipe(ctx context.Context, client, server net.Conn) {
	var once sync.Once
	stop := func() {
		once.Do(func() {
			_ = client.Close()
			_ = server.Close()
		})
	}
	defer context.AfterFunc(ctx, stop)()
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(server, client); stop(); done <- struct{}{} }()
	go func() { _, _ = io.Copy(client, server); stop(); done <- struct{}{} }()
	<-done
	<-done
}
