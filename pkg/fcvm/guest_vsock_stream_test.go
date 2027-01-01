// adr: 051
package fcvm

import (
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/crashcapturewire"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestGuestVsockPlatformReceiversUsePerInstanceUnixSockets(t *testing.T) {
	// macOS has a 104-byte Unix-socket path limit and t.TempDir is long.
	base, err := os.MkdirTemp("/tmp", "gv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	v := NewJailerVMM(base, time.Second)
	lease := Lease{Instance: "receiver-contract", UID: os.Getuid(), GID: os.Getgid()}
	if _, err := v.mkChroot(lease.Instance); err != nil {
		t.Fatal(err)
	}

	type receipt struct {
		port     uint32
		instance string
		body     string
	}
	receipts := make(chan receipt, 3)
	var observerMu sync.Mutex
	available := map[uint32]bool{}
	v.WithGuestVsockTransportObserver(func(port uint32, kind string, err error) {
		observerMu.Lock()
		available[port] = err == nil && kind == ""
		observerMu.Unlock()
	})
	for _, port := range []uint32{VsockGuestEventHostPort, VsockWorkloadIdentityHostPort, VsockRuntimeConfigHostPort} {
		port := port
		if err := v.RegisterGuestVsockStreamHandler(port, func(instance string, conn net.Conn) (string, error) {
			body, err := io.ReadAll(conn)
			if err != nil {
				return "read", err
			}
			receipts <- receipt{port: port, instance: instance, body: string(body)}
			return "", nil
		}); err != nil {
			t.Fatalf("register port %d: %v", port, err)
		}
	}
	if err := v.prepareRegisteredGuestVsockListeners(lease); err != nil {
		t.Fatalf("prepare receivers: %v", err)
	}
	defer v.closeGuestVsockListeners(lease.Instance)

	for _, port := range []uint32{VsockGuestEventHostPort, VsockWorkloadIdentityHostPort, VsockRuntimeConfigHostPort} {
		path := v.guestVsockUDSSock(lease.Instance, port)
		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat port %d UDS: %v", port, err)
		}
		if info.Mode()&os.ModeSocket == 0 {
			t.Fatalf("port %d endpoint mode = %v, want Unix socket", port, info.Mode())
		}
		conn, err := net.Dial("unix", path)
		if err != nil {
			t.Fatalf("dial port %d UDS: %v", port, err)
		}
		if _, err := io.WriteString(conn, "frame"); err != nil {
			t.Fatalf("write port %d UDS: %v", port, err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
	}

	seen := map[uint32]bool{}
	for range 3 {
		select {
		case got := <-receipts:
			if got.instance != lease.Instance || got.body != "frame" {
				t.Fatalf("receipt = %+v", got)
			}
			seen[got.port] = true
		case <-time.After(time.Second):
			t.Fatal("timed out waiting for guest receiver")
		}
	}
	for _, port := range []uint32{VsockGuestEventHostPort, VsockWorkloadIdentityHostPort, VsockRuntimeConfigHostPort} {
		if !seen[port] {
			t.Errorf("port %d did not receive a stream", port)
		}
		observerMu.Lock()
		up := available[port]
		observerMu.Unlock()
		if !up {
			t.Errorf("port %d was not reported available", port)
		}
	}
}

func TestGuestVsockReceiverRegistrationRejectsDuplicatePort(t *testing.T) {
	v := NewJailerVMM(t.TempDir(), time.Second)
	handler := func(string, net.Conn) (string, error) { return "", nil }
	if err := v.RegisterGuestVsockStreamHandler(VsockGuestEventHostPort, handler); err != nil {
		t.Fatal(err)
	}
	if err := v.RegisterGuestVsockStreamHandler(VsockGuestEventHostPort, handler); err == nil {
		t.Fatal("duplicate registration succeeded")
	}
}

// A session gets its own host ports only; what apps use, and any port added
// for them later, stays closed to it.
func TestGuestVsockListenersPerVMKind(t *testing.T) {
	base, err := os.MkdirTemp("/tmp", "gv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	v := NewJailerVMM(base, time.Second)
	const addedLater = 1999
	apps := []uint32{VsockStatelessAdvisoryHostPort, VsockGuestEventHostPort, VsockWorkloadIdentityHostPort, VsockRuntimeConfigHostPort,
		VsockOutboundRelayHostPort, crashcapturewire.Port, api.ProfileVsockPort, api.TraceVsockPort, addedLater}
	for _, port := range apps {
		if err := v.RegisterGuestVsockStreamHandler(port, func(string, net.Conn) (string, error) { return "", nil }); err != nil {
			t.Fatal(err)
		}
	}
	const leaseAddedLater = 2000
	for _, port := range []uint32{sandboxproto.CLIHostPort, sandboxproto.PrivateHostPort, sandboxproto.BucketHostPort, sandboxproto.DockerMirrorHostPort, leaseAddedLater} {
		if err := v.registerGuestVsockLeaseHandler(port, 0, func(Lease, net.Conn) (string, error) { return "", nil }); err != nil {
			t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		lease Lease
		want  []uint32
		mcp   bool
	}{
		"app":       {Lease{}, append(slices.Clone(apps), leaseAddedLater), false},
		"agent run": {Lease{agentRun: true}, append(slices.Clone(apps), leaseAddedLater, sandboxproto.PrivateHostPort), false},
		"session":   {Lease{sandboxCLI: newSandboxCLIIdentity("s")}, []uint32{sandboxproto.CLIHostPort, sandboxproto.PrivateHostPort, sandboxproto.BucketHostPort}, false},
		// ADR-20261231093237: the switch opens the relay to sessions and nothing else.
		"mcp session":    {Lease{sandboxCLI: newSandboxCLIIdentity("s")}, []uint32{VsockOutboundRelayHostPort, sandboxproto.CLIHostPort, sandboxproto.PrivateHostPort, sandboxproto.BucketHostPort}, true},
		"mcp app":        {Lease{}, append(slices.Clone(apps), leaseAddedLater), true},
		"docker session": {Lease{sandboxCLI: newSandboxCLIIdentity("s"), sandboxDocker: true}, []uint32{sandboxproto.CLIHostPort, sandboxproto.PrivateHostPort, sandboxproto.BucketHostPort, sandboxproto.DockerMirrorHostPort}, false},
	} {
		t.Run(name, func(t *testing.T) {
			v.WithSandboxMCPRelay(tc.mcp)
			l := tc.lease
			l.Instance, l.UID, l.GID = "vm"+name[:1]+strconv.Itoa(len(name))+name[len(name)-3:], os.Getuid(), os.Getgid()
			if _, err := v.mkChroot(l.Instance); err != nil {
				t.Fatal(err)
			}
			if err := v.prepareRegisteredGuestVsockListeners(l); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { v.closeGuestVsockListeners(l.Instance) })
			var open []uint32
			v.mu.Lock()
			for key := range v.guestVsockListeners {
				if key.instance == l.Instance {
					open = append(open, key.port)
				}
			}
			v.mu.Unlock()
			slices.Sort(open)
			slices.Sort(tc.want)
			if !slices.Equal(open, tc.want) {
				t.Errorf("open host ports %v, want %v", open, tc.want)
			}
		})
	}
}
