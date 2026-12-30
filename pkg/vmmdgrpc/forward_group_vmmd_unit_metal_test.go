//go:build linux && metal

package vmmdgrpc

import (
	"net"
	"os"
	"os/user"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/onebox-faas/faas/pkg/vmmdsandbox"
)

// TestForwardGroupSharingUnderVMMDUnit shares a bridge's socket directory and
// data socket inside a service carrying faas-vmmd.service's sandbox, where
// vmmd runs this code. There RestrictSUIDSGID refuses a chmod that carries
// setgid, even on a directory vmmd created.
func TestForwardGroupSharingUnderVMMDUnit(t *testing.T) {
	vmmdsandbox.RunTests(t, "TestForwardGroupSharingAsRoot")
}

// TestForwardGroupSharingAsRoot runs the real chowns and chmods: forwardd's
// group gets the directory and the data socket, and the control socket keeps
// the group it was bound with.
func TestForwardGroupSharingAsRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to chown")
	}
	savedLookup, savedUser, savedRoot := lookupGroup, lookupUser, bridgeRunRoot
	t.Cleanup(func() { lookupGroup, lookupUser, bridgeRunRoot = savedLookup, savedUser, savedRoot })
	const forwardGID = 4242
	lookupGroup = func(name string) (*user.Group, error) { return &user.Group{Name: name, Gid: "4242"}, nil }
	lookupUser = func(name string) (*user.User, error) { return &user.User{Username: name, Uid: "4243"}, nil }
	t.Setenv(forwardGroupEnv, "faas-forward")

	// Not t.TempDir(): a unix socket path holds about 100 bytes.
	root, err := os.MkdirTemp("", "ib")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(root) })
	bridgeRunRoot = filepath.Join(root, "r")
	id := bridgeUID(1)
	socket := id.streamBridgeSocket("a")
	if err := id.prepareSocketDir(socket); err != nil {
		t.Fatal(err)
	}
	if _, err := id.shareSocketDir(socket); err != nil {
		t.Fatal(err)
	}
	control := filepath.Join(filepath.Dir(socket), "control.sock")
	for _, path := range []string{socket, control} {
		ln, err := net.Listen("unix", path)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
	}
	if err := id.shareDataSocket(socket); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct {
		path string
		gid  uint32
	}{{filepath.Dir(socket), forwardGID}, {socket, forwardGID}, {control, 0}} {
		info, err := os.Lstat(want.path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Sys().(*syscall.Stat_t).Gid; got != want.gid {
			t.Errorf("%s group = %d, want %d", want.path, got, want.gid)
		}
	}
	info, err := os.Stat(filepath.Dir(socket))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode() & (os.ModePerm | os.ModeSetgid); got != 0o750 {
		t.Errorf("socket directory mode = %v, want 0750", got)
	}
}
