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
	savedLookup, savedUser, savedChown := lookupGroup, lookupUser, chownBridgeDir
	t.Cleanup(func() { lookupGroup, lookupUser, chownBridgeDir = savedLookup, savedUser, savedChown })
	lookupGroup = func(name string) (*user.Group, error) {
		switch name {
		case "faas-forward":
			return &user.Group{Name: name, Gid: "4242"}, nil
		case "faas-other":
			return &user.Group{Name: name, Gid: "4244"}, nil
		}
		return nil, errors.New("unknown group")
	}
	lookupUser = func(name string) (*user.User, error) {
		if name == "faas-forward" {
			return &user.User{Username: name, Uid: "4243"}, nil
		}
		return nil, errors.New("unknown user")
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
		// A group with no forwardd user of its name: the bridge could not
		// tell forwardd from other members, so nothing is shared.
		{"group without user", "faas-other", false, 0o700},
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
			if got := slices.Contains(env, bridgeDataPeerUIDEnv+"=4243"); got != tt.wantEnv {
				t.Fatalf("env = %v, want forwardd peer uid %v", env, tt.wantEnv)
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
			// The registry follows the group alone: forwardd checks each
			// bridge's uid itself.
			want := -1
			if gid, ok := map[string]int{"faas-forward": 4242, "faas-other": 4244}[tt.group]; ok {
				want = gid
			}
			if registryGroup() != want {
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
