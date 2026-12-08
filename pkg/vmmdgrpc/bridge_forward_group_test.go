package vmmdgrpc

import (
	"errors"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/fcvm"
)

// FAAS_FORWARD_GROUP shares a unit bridge's socket directory with forwardd's
// group (setgid, 0750) and asks the bridge for a group-writable data socket;
// unset or unknown shares nothing (connection-survival ADR §6, slice 5c).
func TestShareSocketDirWithForwardGroup(t *testing.T) {
	savedLookup, savedChown := lookupGroup, chownBridgeDir
	t.Cleanup(func() { lookupGroup, chownBridgeDir = savedLookup, savedChown })
	lookupGroup = func(name string) (*user.Group, error) {
		if name == "faas-forward" {
			return &user.Group{Name: name, Gid: "4242"}, nil
		}
		return nil, errors.New("unknown group")
	}
	var gotGID int
	chownBridgeDir = func(_ string, _, gid int) error { gotGID = gid; return nil }
	id := bridgeIdentity{uid: fcvm.BridgeUIDBase + 1, gid: fcvm.BridgeUIDBase + 1}

	tests := []struct {
		name     string
		group    string
		wantEnv  bool
		wantMode os.FileMode
	}{
		{"unset", "", false, 0o700},
		{"unknown", "nobody-here", false, 0o700},
		{"shared", "faas-forward", true, 0o750 | os.ModeSetgid},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv(forwardGroupEnv, tt.group)
			dir := filepath.Join(t.TempDir(), "inst-a")
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
			gotGID = -1
			env, err := id.shareSocketDir(filepath.Join(dir, bridgeSocketName))
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(env, bridgeSocketGroupEnv+"=1"); got != tt.wantEnv {
				t.Fatalf("env = %v, want group socket %v", env, tt.wantEnv)
			}
			info, err := os.Stat(dir)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode() & (os.ModePerm | os.ModeSetgid); got != tt.wantMode {
				t.Fatalf("mode = %v, want %v", got, tt.wantMode)
			}
			if tt.wantEnv && gotGID != 4242 {
				t.Fatalf("directory group = %d, want 4242", gotGID)
			}
			if want := map[bool]int{true: 4242, false: -1}[tt.wantEnv]; registryGroup() != want {
				t.Fatalf("registry group = %d, want %d", registryGroup(), want)
			}
		})
	}
	// A root bridge's socket lives in a root-owned directory: nothing to share.
	t.Setenv(forwardGroupEnv, "faas-forward")
	if env, err := (bridgeIdentity{}).shareSocketDir("/run/faas/stream/x.sock"); env != nil || err != nil {
		t.Fatalf("root bridge shared: %v %v", env, err)
	}
}
