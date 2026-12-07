package neon

// Each owner-session round trip to Neon costs ~19 ms from the platform
// (2026-11-29, bhs-1 to us-east-2), and a database link issues its login on
// an environment branch's critical path. These budgets keep Ensure from
// drifting back toward one round trip per statement (44 for a new runtime
// login before 2026-11-29, 20 before the pipelined path of 2026-12-01). A
// migration or runtime login takes three after connecting (read, write and
// check, commit) plus the closing Terminate; a read-only login keeps the
// statement-by-statement path.

import (
	"context"
	"net"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/managedpostgres"
)

type writeCountingConn struct {
	net.Conn
	writes *atomic.Int64
}

func (c writeCountingConn) Write(b []byte) (int, error) {
	c.writes.Add(1)
	return c.Conn.Write(b)
}

func TestOwnerDSNRunsStatementsWithoutPrepare(t *testing.T) {
	dsn, err := ownerDSN(managedpostgres.CredentialMaterial{Username: ownerLogin, Password: "secret", Database: "app", TLSMode: "require",
		Endpoints: []managedpostgres.Endpoint{{Role: managedpostgres.EndpointDirect, Host: "ep-test.us-east-2.aws.neon.tech", Port: 5432}}})
	if err != nil {
		t.Fatal(err)
	}
	config, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if config.DefaultQueryExecMode != pgx.QueryExecModeExec {
		t.Fatalf("owner session mode = %v, want exec", config.DefaultQueryExecMode)
	}
	if _, sent := config.RuntimeParams["default_query_exec_mode"]; sent {
		t.Fatal("exec mode would be sent to the server as a startup parameter")
	}
	if config.RuntimeParams["search_path"] != ownerSearchPath {
		t.Fatalf("search_path = %q", config.RuntimeParams["search_path"])
	}
}

func TestEnsureRoundTripBudget(t *testing.T) {
	f := newCredentialFixture(t)
	ctx := context.Background()
	var writes atomic.Int64
	var connectWrites int64
	f.manager = &sqlCredentialRoles{connect: func(ctx context.Context, _ string) (*pgx.Conn, error) {
		config := f.config.Copy()
		dial := config.DialFunc
		config.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
			conn, err := dial(ctx, network, addr)
			if err != nil {
				return nil, err
			}
			return writeCountingConn{Conn: conn, writes: &writes}, nil
		}
		conn, err := pgx.ConnectConfig(ctx, config)
		connectWrites = writes.Load()
		return conn, err
	}}
	for _, tc := range []struct {
		name   string
		role   credentialRole
		budget int64
	}{
		{"new migration login", f.migration, 4},
		{"new runtime login", f.runtime, 4},
		{"existing runtime login", f.runtime, 4},
		{"new read-only login", f.readonly, 23},
	} {
		writes.Store(0)
		if err := f.manager.Ensure(ctx, f.material, tc.role); err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if got := writes.Load() - connectWrites; got > tc.budget {
			t.Errorf("%s: %d round trips after connect, budget %d", tc.name, got, tc.budget)
		}
	}
}
