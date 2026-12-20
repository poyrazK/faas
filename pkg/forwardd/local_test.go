package forwardd_test

// adr: 20261017 connection survival, §6 (forwardd admits only the gateways)

import (
	"net"
	"testing"

	"github.com/onebox-faas/faas/pkg/forwardd"
)

// forwardd's unix socket admits only the gateways' uid: being in the
// socket's group is not enough.
func TestLocalSocketAdmitsOnlyTheGatewayUID(t *testing.T) {
	for _, tt := range []struct {
		name  string
		peer  int
		admit bool
	}{
		{"gateway", 1000, true},
		{"another faas group member", 1001, false},
		{"root", 0, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			creds := forwardd.LocalCreds(1000, func(net.Conn) (int, error) { return tt.peer, nil })
			a, b := net.Pipe()
			defer func() { _ = a.Close(); _ = b.Close() }()
			_, info, err := creds.ServerHandshake(a)
			if tt.admit != (err == nil) {
				t.Fatalf("admitted = %v (%v), want %v", err == nil, err, tt.admit)
			}
			if tt.admit {
				if p, ok := info.(forwardd.LocalPeer); !ok || p.UID != tt.peer {
					t.Fatalf("auth info %#v", info)
				}
			}
		})
	}
}
