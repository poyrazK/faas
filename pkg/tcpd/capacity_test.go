package tcpd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

// Two supervisors given one Capacity share its node-wide cap: a session on
// one supervisor's port fills it for the other's.
func TestSupervisorsShareACapacity(t *testing.T) {
	capacity, err := NewCapacity(1, 0)
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{}, 2)
	first := startCapacitySupervisor(t, capacity, entered, 0, 40126)
	second := startCapacitySupervisor(t, capacity, entered, 1, 40127)

	held, err := net.Dial("tcp", first)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first session not admitted")
	}
	if n := capacity.InUse(); n != 1 {
		t.Fatalf("in use = %d", n)
	}
	excess, err := net.Dial("tcp", second)
	if err != nil {
		t.Fatal(err)
	}
	defer excess.Close()
	_ = excess.SetReadDeadline(time.Now().Add(2 * time.Second))
	var one [1]byte
	var timeout net.Error
	if _, err := excess.Read(one[:]); err == nil {
		t.Fatal("the other supervisor admitted a session past the shared cap")
	} else if errors.As(err, &timeout) && timeout.Timeout() {
		t.Fatal("excess session remained open")
	}
}

// startCapacitySupervisor serves one listener on port with capacity and
// returns the address it is bound at.
func startCapacitySupervisor(t *testing.T, capacity *Capacity, entered chan<- struct{}, i, port int) string {
	t.Helper()
	row := state.TCPListener{ID: fmt.Sprintf("listener-%d", i), AppID: fmt.Sprintf("app-%d", i), AccountID: fmt.Sprintf("account-%d", i),
		ListenerName: "echo", PublicPort: port, GuestPort: 8080, Protocol: "tcp", Enabled: true}
	route, err := routeFromListener(row)
	if err != nil {
		t.Fatal(err)
	}
	routes := NewRouteTable()
	if err := routes.Upsert(route); err != nil {
		t.Fatal(err)
	}
	bound := make(chan string, 1)
	sup := &Supervisor{
		Source:          supervisorSourceFunc(func(context.Context) ([]state.TCPListener, error) { return []state.TCPListener{row}, nil }),
		Routes:          routes,
		Capacity:        capacity,
		MaxConnections:  100, // ignored: Capacity replaces it
		RefreshInterval: time.Hour,
		Targets:         targetResolverFunc(func(context.Context, Route) (gateway.Target, error) { return gateway.Target{}, nil }),
		Forwarder: forwarderFunc(func(_ context.Context, conn net.Conn, _ gateway.Target) error {
			entered <- struct{}{}
			if _, err := io.WriteString(conn, "accepted"); err != nil {
				return err
			}
			_, err := io.Copy(io.Discard, conn)
			return err
		}),
		Listen: func(_, address string) (net.Listener, error) {
			_, rawPort, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			p, err := strconv.Atoi(rawPort)
			if err != nil {
				return nil, err
			}
			base, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				return nil, err
			}
			bound <- base.Addr().String()
			return &aliasedTCPListener{Listener: base, port: p}, nil
		},
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sup.Serve(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	select {
	case addr := <-bound:
		return addr
	case <-time.After(2 * time.Second):
		t.Fatal("supervisor did not bind")
		return ""
	}
}

func TestNewCapacityRefusesNegatives(t *testing.T) {
	for _, c := range [][2]int{{-1, 0}, {0, -1}} {
		if _, err := NewCapacity(c[0], c[1]); err == nil {
			t.Fatalf("NewCapacity(%d, %d) accepted", c[0], c[1])
		}
	}
}
