package sandboxcalls_test

// adr: 20261226073706 §3 — a connector's name reaches Service with the caller
// vmmd attested; a refusal closes the connection.

import (
	"context"
	"io"
	"net"
	"testing"

	"github.com/onebox-faas/faas/pkg/gateway/sandboxcalls"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestServiceConnection(t *testing.T) {
	dial, _, _ := serve(t, func(s *sandboxcalls.Server) {
		s.Service = func(_ context.Context, c net.Conn, d agentstore.SandboxPrivateDial, checked func()) error {
			checked()
			if d.SandboxID != callerID || d.AccountID != accountID || d.NodeID != "node-a" || d.Instance != "vm-1" || d.Connector != "office" || d.App != "" || d.Peer != "" {
				t.Errorf("dial = %+v", d)
			}
			if d.Service != "orders-db" {
				return agentstore.ErrNotFound
			}
			_, err := io.WriteString(c, "hello from "+d.Service)
			return err
		}
	})
	for name, want := range map[string]string{"orders-db.office.connector.internal": "hello from orders-db", "wiki.office.connector.internal": ""} {
		if got, _ := io.ReadAll(dial(name, 5432)); string(got) != want {
			t.Errorf("%s answered %q, want %q", name, got, want)
		}
	}
}

func TestServiceConnectionWhereNotServed(t *testing.T) {
	dial, _, _ := serve(t, nil)
	if got, _ := io.ReadAll(dial("orders-db.office.connector.internal", 5432)); len(got) != 0 {
		t.Fatalf("answered %q", got)
	}
}
